package gleann

import (
	"archive/zip"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// checkNative reads a file with the given content and compares the text after
// the heading with the file name.
func checkNative(t *testing.T, name, content, want string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := NewNativeExtractor().Extract(path)
	got = strings.TrimSpace(strings.TrimPrefix(got, "# "+name+"\n"))
	if err != nil || got != want {
		t.Errorf("%s: %v\ngot:\n%s\nwant:\n%s", name, err, got, want)
	}
}

func zipOf(t *testing.T, files map[string]string) string {
	t.Helper()
	var b strings.Builder
	w := zip.NewWriter(&b)
	for name, text := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestMail(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

	checkNative(t, "a.eml", crlf(`Received: by mail.example.com
From: =?iso-8859-9?Q?Ay=FEe?= <a@example.com>
To: b@example.com
Subject: =?UTF-8?B?`+b64("Ödeme")+`?= =?UTF-8?B?`+b64(" günü")+`?=
Content-Type: multipart/mixed; boundary=out

--out
Content-Type: multipart/alternative; boundary=in

--in
Content-Type: text/plain; charset=utf-8

plain words
--in
Content-Type: text/html; charset=windows-1254
Content-Transfer-Encoding: quoted-printable

<style>p{}</style><p>=DE=F6f=F6r <b>=FDrma=F0a</b></p>
--in--
--out
Content-Type: text/csv; name="=?UTF-8?B?`+b64("ücret.csv")+`?="
Content-Disposition: attachment
Content-Transfer-Encoding: base64

`+b64("ad,tutar\nAli,5\n")+`
--out
Content-Type: image/png; name=signature.png
Content-Disposition: inline
Content-Transfer-Encoding: base64

iVBORw0KGgo=
--out
Content-Type: image/png; name=logo.png
Content-Disposition: attachment
Content-Transfer-Encoding: base64

iVBORw0KGgo=
--out
Content-Type: message/rfc822

Subject: Inner

inner text
--out--
`), `- Subject: Ödeme günü
- From: Ayşe <a@example.com>
- To: b@example.com

Şöför ırmağa

## Attachment: ücret.csv

| ad | tutar |
| --- | --- |
| Ali | 5 |

## Attachment: logo.png

## Attached message

- Subject: Inner

inner text`)

	checkNative(t, "cut.eml", "From x Mon Jan 1\nSubject: S\nContent-Type: multipart/mixed; boundary=b\n\n--b\n\nfirst part\n--b\nContent-Transfer-Encoding: base64\n\n"+b64("second part!")[:12],
		"- Subject: S\n\nfirst part\n\nsecond pa")
	checkNative(t, "type.eml", "Subject: S\nContent-Type: text\n\nhello", "- Subject: S\n\nhello")
	checkNative(t, "none.eml", "just a note", "just a note")
	checkNative(t, "parts.eml", "Subject: S\nContent-Type: multipart/mixed\n\nno boundary", "- Subject: S\n\nno boundary")
	checkNative(t, "page.mht", "Subject: Page\nContent-Type: multipart/related; boundary=b\n\n--b\nContent-Type: text/html\n\n<p>shown</p>\n--b\nContent-Type: text/css\n\np{}\n--b--\n",
		"- Subject: Page\n\nshown")

	// Messages inside messages end somewhere.
	deep := "Subject: end\n\ntext"
	for range 100 {
		deep = "Subject: s\nContent-Type: message/rfc822\n\n" + deep
	}
	path := filepath.Join(t.TempDir(), "deep.eml")
	if err := os.WriteFile(path, []byte(deep), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := NewNativeExtractor().Extract(path); err != nil || strings.Count(got, "Attached message") != maxMailDepth {
		t.Errorf("deep: %v\n%s", err, got)
	}
}

func TestOpenDocument(t *testing.T) {
	const head = `<office:document-content xmlns:office="o" xmlns:text="t" xmlns:table="b" xmlns:draw="d" xmlns:presentation="p"><office:body>`
	const tail = `</office:body></office:document-content>`
	checkNative(t, "a.odt", zipOf(t, map[string]string{"content.xml": head + `
<text:tracked-changes><text:p>deleted</text:p></text:tracked-changes>
<text:h text:outline-level="2">Head</text:h>
<text:p>one<text:s text:c="3"/>two<text:note><text:note-citation>1</text:note-citation><text:note-body><text:p>a note</text:p></text:note-body></text:note>
<office:annotation><text:p>comment</text:p></office:annotation></text:p>
<text:list><text:list-item><text:p>item</text:p><text:list><text:list-item><text:p>sub</text:p></text:list-item></text:list></text:list-item></text:list>
<table:table><table:table-row><table:table-cell table:number-columns-spanned="2"><text:p>wide</text:p></table:table-cell><table:covered-table-cell/><table:table-cell><text:p>c</text:p></table:table-cell></table:table-row>
<table:table-row><table:table-cell table:number-columns-repeated="3"><text:p>x</text:p></table:table-cell></table:table-row></table:table>` + tail}),
		"### Head\n\none two[^1]\n\n- item\n  - sub\n\n| wide |  | c |\n| --- | --- | --- |\n| x | x | x |\n\n[^1]: a note")

	// A sheet names millions of empty cells after the last one.
	checkNative(t, "a.ods", zipOf(t, map[string]string{"content.xml": head + `<table:table table:name="Ocak">
<table:table-row table:number-rows-repeated="2"><table:table-cell><text:p>1</text:p></table:table-cell><table:table-cell table:number-columns-repeated="16383"/></table:table-row>
<table:table-row table:number-rows-repeated="1048574"><table:table-cell table:number-columns-repeated="16384"/></table:table-row></table:table>` + tail}),
		"## Ocak\n\n| 1 |\n| --- |\n| 1 |")

	checkNative(t, "a.odp", zipOf(t, map[string]string{"content.xml": head + `<draw:page draw:name="page1"><text:p>first</text:p><presentation:notes><text:p>say it</text:p></presentation:notes></draw:page>
<draw:page draw:name="Plan"><text:p>second</text:p></draw:page>` + tail}),
		"## Slide 1\n\nfirst\n\nNotes:\n\nsay it\n\n## Slide 2: Plan\n\nsecond")
}

func TestEPUB(t *testing.T) {
	book := map[string]string{
		"META-INF/container.xml": `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`,
		"OPS/book.opf": `<package xmlns:dc="d"><metadata><dc:title>Kitap</dc:title><dc:creator>Yazar</dc:creator></metadata>
<manifest><item id="b" href="two.xhtml"/><item id="a" href="a%20b.xhtml"/><item id="n" properties="nav" href="nav.xhtml"/><item id="x" href="gone.xhtml"/></manifest>
<spine><itemref idref="n"/><itemref idref="a"/><itemref idref="b"/><itemref idref="x"/></spine></package>`,
		"OPS/a b.xhtml": `<html><head><title>file</title></head><body><script src="x"/><h1>Bir</h1><p>ilk bölüm</p></body></html>`,
		"OPS/two.xhtml": `<html><head><title/></head><body><p>ikinci</p></body></html>`,
		"OPS/nav.xhtml": `<html><body>contents</body></html>`,
	}
	checkNative(t, "a.epub", zipOf(t, book), "- Title: Kitap\n- Author: Yazar\n\n## Bir\n\nilk bölüm\n\nikinci")

	book["META-INF/encryption.xml"] = `<encryption><CipherReference URI="OPS/two.xhtml"/></encryption>`
	path := filepath.Join(t.TempDir(), "locked.epub")
	if err := os.WriteFile(path, []byte(zipOf(t, book)), 0o600); err != nil {
		t.Fatal(err)
	}
	if text, err := NewNativeExtractor().Extract(path); err == nil || !strings.Contains(err.Error(), "copy protection") {
		t.Errorf("a protected book gave %q, %v", text, err)
	}
}

func TestRTF(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"text": {`{\rtf1\ansi\ansicpg1254{\fonttbl{\f0\fcharset162 Arial;}{\f1\fcharset204 Arial;}}{\stylesheet{\s1 Style;}}{\*\generator Word;}{\info{\title T}}
{\header head}\pard\outlinelevel0 Ba\'fel\'fdk\par\pard\plain \'d6deme \u304?stanbul \u-10179?\u-8704? {\f1\'e4\'e0} \{x\}\~y{\v hidden}\par
{\field{\*\fldinst HYPERLINK "u"}{\fldrslt link}} a\line b{\super\chftn}{\footnote\pard\plain note \b text}.{\pict\bin3 }}{} end\par}`,
			"## Başlık\n\nÖdeme İstanbul 😀 да {x} y\n\nlink a b[^1]. end\n\n[^1]: note text"},
		"table": {`{\rtf1 before\par\trowd\intbl a\cell b\cell\row\trowd\intbl c\par d\cell |\cell\row\pard after\par}`,
			"before\n\n| a | b |\n| --- | --- |\n| c d | \\| |\n\nafter"},
		"list":     {`{\rtf1{\listtext 1.}\ls1\ilvl0 one\par\ls1\ilvl1 two\par\pard end}`, "- one\n  - two\n\nend"},
		"cut off":  {`{\rtf1 text {\b bold \'f`, "text bold"},
		"trailing": {"{\\rtf1 text}\x00\x01garbage", "text"},
		"utf8 ucs": {`{\rtf1{\uc2 \u305ab}c {\uc0 \u287}d}`, "ıc ğd"},
		"no group": {`{\rtf1\i0\b0\*\cs7 shown {\*\unknown not}}`, "shown"},
	} {
		t.Run(name, func(t *testing.T) { checkNative(t, "a.rtf", tc.in, tc.want) })
	}
	path := filepath.Join(t.TempDir(), "a.rtf")
	if err := os.WriteFile(path, []byte("PK not rtf"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewNativeExtractor().Extract(path); err == nil {
		t.Error("a file that is no RTF gave no error")
	}
}

func FuzzNativeRTFAndMail(f *testing.F) {
	f.Add([]byte(`{\rtf1\trowd\intbl a\cell{\footnote x\cell}\row\u300?{\*\x}\bin9 `))
	f.Add([]byte("Subject: a\nContent-Type: multipart/mixed; boundary=b\n\n--b\n\nx\n--b--"))
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, data []byte) {
		for _, name := range []string{"a.rtf", "a.eml"} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := NewNativeExtractor().Extract(path); err != nil && strings.Contains(err.Error(), "panicked") {
				t.Fatal(err)
			}
		}
	})
}
