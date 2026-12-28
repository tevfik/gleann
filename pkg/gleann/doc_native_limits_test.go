package gleann

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

// allocated is how many MB f allocates.
func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return (after.TotalAlloc - before.TotalAlloc) >> 20
}

// TestSmallFilesNeedLittleMemory: a document of a few KB can ask for its text many
// times over.
func TestSmallFilesNeedLittleMemory(t *testing.T) {
	name := func(s string) (b []byte) {
		for _, u := range utf16.Encode([]rune(s)) {
			b = binary.LittleEndian.AppendUint16(b, u)
		}
		return b
	}
	extract := func(file string, data []byte) (err error) {
		path := filepath.Join(t.TempDir(), file)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if mb := allocated(func() { _, err = NewNativeExtractor().Extract(path) }); mb > 200 {
			t.Errorf("%s of %d KB needs %d MB", file, len(data)>>10, mb)
		}
		return err
	}

	const text = 1 << 20
	var udf bytes.Buffer
	z := zip.NewWriter(&udf)
	w, err := z.Create("content.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(w, "<template><content><![CDATA["+strings.Repeat("abcd efg", text/8)+"]]></content><elements>")
	for range 1000 {
		fmt.Fprintf(w, `<paragraph><content startOffset="0" length="%d"/></paragraph>`, text)
	}
	fmt.Fprint(w, "</elements></template>")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extract("repeated.udf", udf.Bytes()); err == nil {
		t.Error("repeated.udf is read")
	}

	// A thousand streams in the place of one.
	const body = "__substg1.0_1000001F"
	streams := map[string][]byte{body: bytes.Repeat([]byte("x"), 2<<20)}
	for i := range 1000 {
		streams[fmt.Sprintf("s%05d", i)] = []byte("a")
	}
	data := compoundFile(streams)
	at := bytes.Index(data, name(body))
	place := bytes.Clone(data[at+116 : at+128])
	for i := range 1000 {
		copy(data[bytes.Index(data, name(fmt.Sprintf("s%05d", i)))+116:], place)
	}
	_ = extract("shared.msg", data) // what is read before the limit may do for a message

	// Storages in one another.
	streams = map[string][]byte{body: []byte("a")}
	const depth = 6000
	for i := range depth {
		streams[fmt.Sprintf("d%05d", i)] = []byte("a")
	}
	data = compoundFile(streams)
	for i := range depth {
		e := data[bytes.Index(data, name(fmt.Sprintf("d%05d", i))):]
		e[66] = 1
		copy(e[76:80], e[72:76])
		binary.LittleEndian.PutUint32(e[72:], 0xffffffff)
	}
	if err := extract("nested.msg", data); err == nil {
		t.Error("nested.msg is read")
	}
}

// TestXMLThatNamesInvoices: a schema or a mapping with the name space of invoices is
// no invoice; one in an envelope is.
func TestXMLThatNamesInvoices(t *testing.T) {
	const ns = `"urn:oasis:names:specification:ubl:schema:xsd:Invoice-2"`
	for content, want := range map[string]bool{
		`<?xml version="1.0"?><map xmlns:inv=` + ns + `><m from="inv:ID"/></map>`:                              false,
		`<sch:schema xmlns:sch="s"><sch:ns prefix="inv" uri=` + ns + `/></sch:schema>`:                         false,
		`<Invoice xmlns="other"><x a=` + ns + `/></Invoice>`:                                                   false,
		`<?xml version="1.0" encoding="ISO-8859-9"?><Invoice xmlns=` + ns + `><ID>1</ID>`:                      true,
		`<e:Envelope xmlns:e="e" xmlns:i=` + ns + `><e:Header/><i:Invoice><ID>1</ID></i:Invoice></e:Envelope>`: true,
	} {
		path := filepath.Join(t.TempDir(), "a.xml")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := NewNativeExtractor().CanRead(path); got != want {
			t.Errorf("CanRead = %v for %s", got, content)
		}
	}
}
