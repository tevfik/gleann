package gleann

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"github.com/tevfik/gleann/modules/chunking"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// compoundFile writes streams, named by their path, as the compound file that
// Outlook saves a message in (MS-CFB, version 3).
func compoundFile(streams map[string][]byte) []byte {
	const sector, free, end = 512, 0xffffffff, 0xfffffffe
	type entry struct {
		name               string
		kind               byte
		next, child, start uint32
		size               int
		children           []int
	}
	entries := []*entry{{name: "Root Entry", kind: 5}}
	at := map[string]int{"": 0}
	var dir func(path string) int
	dir = func(path string) int {
		if i, ok := at[path]; ok {
			return i
		}
		parent, name := "", path
		if i := strings.LastIndex(path, "/"); i >= 0 {
			parent, name = path[:i], path[i+1:]
		}
		up := dir(parent)
		entries = append(entries, &entry{name: name, kind: 1})
		at[path] = len(entries) - 1
		entries[up].children = append(entries[up].children, len(entries)-1)
		return len(entries) - 1
	}
	var names []string
	for n := range streams {
		names = append(names, n)
	}
	slices.Sort(names)
	pad := func(b []byte, n int) []byte { return append(b, make([]byte, (n-len(b)%n)%n)...) }
	var body, small []byte
	var fat, miniFat []uint32
	chain := func(table *[]uint32, n int) uint32 {
		start := uint32(len(*table))
		for i := range n {
			next := start + uint32(i) + 1
			if i == n-1 {
				next = end
			}
			*table = append(*table, next)
		}
		if n == 0 {
			return end
		}
		return start
	}
	store := func(b []byte) uint32 {
		b = pad(slices.Clone(b), sector)
		body = append(body, b...)
		return chain(&fat, len(b)/sector)
	}
	for _, n := range names {
		e := entries[dir(n)]
		e.kind, e.size = 2, len(streams[n])
		if e.size >= 4096 {
			e.start = store(streams[n])
			continue
		}
		b := pad(slices.Clone(streams[n]), 64)
		small = append(small, b...)
		e.start = chain(&miniFat, len(b)/64)
	}
	entries[0].start, entries[0].size = store(small), len(small)
	words := func(v []uint32) []byte {
		b := []byte{}
		for _, x := range v {
			b = binary.LittleEndian.AppendUint32(b, x)
		}
		for len(b)%sector != 0 {
			b = binary.LittleEndian.AppendUint32(b, free)
		}
		return b
	}
	mini := store(words(miniFat))
	for _, e := range entries {
		e.next, e.child = free, free
	}
	var dirs bytes.Buffer
	for _, e := range entries {
		for i, c := range e.children {
			if i == 0 {
				e.child = uint32(c)
			} else {
				entries[e.children[i-1]].next = uint32(c)
			}
		}
	}
	for _, e := range entries {
		raw := make([]byte, 128)
		units := utf16.Encode([]rune(e.name))
		for i, u := range units {
			binary.LittleEndian.PutUint16(raw[2*i:], u)
		}
		binary.LittleEndian.PutUint16(raw[64:], uint16(2*len(units)+2))
		raw[66], raw[67] = e.kind, 1
		binary.LittleEndian.PutUint32(raw[68:], free)
		binary.LittleEndian.PutUint32(raw[72:], e.next)
		binary.LittleEndian.PutUint32(raw[76:], e.child)
		binary.LittleEndian.PutUint32(raw[116:], e.start)
		binary.LittleEndian.PutUint32(raw[120:], uint32(e.size))
		dirs.Write(raw)
	}
	directory := store(dirs.Bytes())
	fatSectors := 1
	for fatSectors*sector/4 < len(fat)+fatSectors {
		fatSectors++
	}
	head := make([]byte, sector)
	copy(head, compoundMagic)
	le := binary.LittleEndian
	le.PutUint16(head[24:], 0x3e)
	le.PutUint16(head[26:], 3)
	le.PutUint16(head[28:], 0xfffe)
	le.PutUint16(head[30:], 9)
	le.PutUint16(head[32:], 6)
	le.PutUint32(head[44:], uint32(fatSectors))
	le.PutUint32(head[48:], directory)
	le.PutUint32(head[56:], 4096)
	le.PutUint32(head[60:], mini)
	le.PutUint32(head[64:], uint32(len(words(miniFat))/sector))
	le.PutUint32(head[68:], end)
	for i := range 109 {
		v := uint32(free)
		if i < fatSectors {
			v = uint32(len(fat))
			fat = append(fat, 0xfffffffd)
		}
		le.PutUint32(head[76+4*i:], v)
	}
	return append(append(head, body...), words(fat)...)
}

type mailFields map[string]any

// outlookFile writes a message of Outlook. A key is a property in hexadecimal,
// after the storage it is in; "/" at its end marks text in a code page.
func outlookFile(fields mailFields) []byte {
	streams := map[string][]byte{}
	props := map[string][]byte{}
	for key, v := range fields {
		dir, prop := "", key
		if i := strings.LastIndex(strings.TrimSuffix(key, "/"), "/"); i >= 0 {
			dir, prop = key[:i+1], key[i+1:]
		}
		prop, ansi := strings.CutSuffix(prop, "/")
		if props[dir] == nil {
			size := 32
			if strings.HasSuffix(dir, "000D/") {
				size = 24
			} else if dir != "" {
				size = 8
			}
			props[dir] = make([]byte, size)
		}
		var id uint32
		fmt.Sscanf(prop, "%X", &id)
		switch v := v.(type) {
		case string:
			if ansi {
				streams[dir+"__substg1.0_"+prop+"001E"] = []byte(v)
				break
			}
			b := []byte{}
			for _, u := range utf16.Encode([]rune(v)) {
				b = binary.LittleEndian.AppendUint16(b, u)
			}
			streams[dir+"__substg1.0_"+prop+"001F"] = b
		case []byte:
			streams[dir+"__substg1.0_"+prop+"0102"] = v
		case int:
			p := binary.LittleEndian.AppendUint32(props[dir], id<<16|3)
			p = binary.LittleEndian.AppendUint32(p, 6)
			props[dir] = binary.LittleEndian.AppendUint64(p, uint64(v))
		case time.Time:
			p := binary.LittleEndian.AppendUint32(props[dir], id<<16|0x40)
			p = binary.LittleEndian.AppendUint32(p, 6)
			props[dir] = binary.LittleEndian.AppendUint64(p, uint64(v.UnixNano()/100+116444736000000000))
		}
	}
	for dir, p := range props {
		streams[dir+"__properties_version1.0"] = p
	}
	return compoundFile(streams)
}

func TestNativeOutlookMail(t *testing.T) {
	may := time.Date(2023, 5, 14, 9, 30, 0, 0, time.UTC)
	const to, cc = "__recip_version1.0_#00000000/", "__recip_version1.0_#00000001/"
	const first, second = "__attach_version1.0_#00000000/", "__attach_version1.0_#00000001/"
	inner := first + "__substg1.0_3701000D/"
	long := strings.Repeat("Uzun bir satır. ", 400)

	for name, c := range map[string]struct {
		fields mailFields
		want   string
	}{
		"plain": {mailFields{
			"0037": "Ödeme planı", "0C1A": "Ayşe Kaya", "0C1F": "/O=ORG/CN=AYSE", "5D01": "ayse@example.com", "0039": may, "0E04": "unused",
			to + "0C15": 1, to + "3001": "'veli@example.com'", to + "39FE": "veli@example.com",
			cc + "0C15": 2, cc + "3001": "Muhasebe", cc + "3003": "muhasebe@example.com",
			"1000": "Merhaba,\r\nödeme salı günü.",
		}, "- Subject: Ödeme planı\n- From: Ayşe Kaya <ayse@example.com>\n- To: veli@example.com\n- Cc: Muhasebe <muhasebe@example.com>\n- Date: 2023-05-14 09:30 UTC\n\nMerhaba,\nödeme salı günü."},
		"old code page": {mailFields{
			"0037/": "G\xfcndem", "0C1F/": "ay\xfee@example.com", "0E04/": "Kurul \xdcyeleri", "0E03/": "B\xfcro", "0E06": may, "3FFD": 1254, "1000/": "Toplant\xfd yar\xfdn.",
		}, "- Subject: Gündem\n- From: ayşe@example.com\n- To: Kurul Üyeleri\n- Cc: Büro\n- Date: 2023-05-14 09:30 UTC\n\nToplantı yarın."},
		"HTML": {mailFields{
			"0037": "Fiyat", "1000": "not this", "3FDE": 1254,
			"1013": []byte("<html><body><p>Ka\xe7 lira?</p></body></html>"),
		}, "- Subject: Fiyat\n\nKaç lira?"},
		"HTML that names its charset": {mailFields{
			"1013": []byte(`<html><head><meta charset="windows-1254"></head><body>Ka` + "\xe7" + ` lira?</body></html>`),
		}, "Kaç lira?"},
		"HTML without text": {mailFields{"1013": []byte("<html></html>"), "1000": "Metin"}, "Metin"},
		"attachments": {mailFields{
			"1000":         long,
			first + "3707": "liste.csv", first + "3701": []byte("ad;tel\nAyşe;0531\n"),
			second + "3704/": "eski.msg", second + "3701": outlookFile(mailFields{"1000": "Eski ileti"}),
			"__attach_version1.0_#00000002/3707": "logo.png",
			"__attach_version1.0_#00000002/370E": "image/png",
			"__attach_version1.0_#00000002/3712": "logo@1",
			"__attach_version1.0_#00000003/3707": "bozuk.msg",
			"__attach_version1.0_#00000003/3701": []byte("düz metin"),
			"__attach_version1.0_#00000004/3707": "posta.eml",
			"__attach_version1.0_#00000004/3701": []byte("Subject: Ek\r\n\r\nEkteki ileti"),
		}, strings.TrimSpace(long) + "\n\n## Attachment: liste.csv\n\n| ad | tel |\n| --- | --- |\n| Ayşe | 0531 |\n\n## Attachment: eski.msg\n\nEski ileti\n\n## Attachment: bozuk.msg\n\ndüz metin\n\n## Attachment: posta.eml\n\n- Subject: Ek\n\nEkteki ileti"},
		"forwarded message": {mailFields{
			"0037": "İlt: Teklif", "1000": "Bkz. ek", inner + "0037": "Teklif", inner + "0039": may, inner + "1000": "Teklifimiz ektedir.",
		}, "- Subject: İlt: Teklif\n\nBkz. ek\n\n## Attached message\n\n- Subject: Teklif\n- Date: 2023-05-14 09:30 UTC\n\nTeklifimiz ektedir."},
		"signed": {mailFields{
			"0037": "İmzalı", "1000": "Sözleşme ektedir", first + "3707": "smime.p7m",
			first + "3701": []byte("Content-Type: multipart/signed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nSözleşme ektedir\r\n--b\r\nContent-Type: text/csv; name=ek.csv\r\nContent-Disposition: attachment\r\n\r\na;b\r\n--b--\r\n"),
		}, "- Subject: İmzalı\n\nSözleşme ektedir\n\n## Attachment: ek.csv\n\n| a | b |\n| --- | --- |"},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "m.MSG")
			if err := os.WriteFile(file, outlookFile(c.fields), 0o600); err != nil {
				t.Fatal(err)
			}
			n := NewNativeExtractor()
			got, err := n.Extract(file)
			got = chunking.WithoutDateMarks(got) // TestReadersStateDates has the marks
			if want := "# m.MSG\n\n" + c.want; err != nil || strings.TrimSpace(got) != want {
				t.Errorf("%v\n got %q\nwant %q", err, got, want)
			}
			if !n.CanRead(file) {
				t.Error("not readable")
			}
			if read, err := ReadableText(file); err != nil || read != got {
				t.Errorf("ReadableText: %q, %v", read, err)
			}
		})
	}
}

// Other files are named .msg too, and a damaged message is no reason to stop.
func TestNativeOutlookOtherFiles(t *testing.T) {
	dir, n := t.TempDir(), NewNativeExtractor()
	whole := outlookFile(mailFields{"0037": "Konu", "1000": strings.Repeat("metin ", 2000)})
	for name, c := range map[string]struct {
		data     string
		readable bool
	}{
		"Pose.msg":  {"# position\nfloat64 x\n", false},
		"empty.msg": {"", false},
		"cut.msg":   {string(whole[:600]), true},
		"none.msg":  {string(compoundFile(nil)), true},
	} {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(c.data), 0o600); err != nil {
			t.Fatal(err)
		}
		if n.CanRead(file) != c.readable {
			t.Errorf("%s: readable %v", name, !c.readable)
		}
		if text, err := n.Extract(file); err == nil {
			t.Errorf("%s: %q", name, text)
		}
	}
	if text, err := ReadableText(filepath.Join(dir, "Pose.msg")); err != nil || !strings.HasPrefix(text, "# position") {
		t.Errorf("a text file: %q, %v", text, err)
	}
	if n.CanRead(filepath.Join(dir, "missing.msg")) || !n.CanRead(filepath.Join(dir, "missing.docx")) {
		t.Error("missing files")
	}
	if _, err := n.Extract(filepath.Join(dir, "missing.msg")); err == nil {
		t.Error("a missing file was read")
	}
	for cut := 512; cut < len(whole); cut += 512 { // must return
		_ = newMailReader().outlook(whole[:cut], 0)
	}
}
