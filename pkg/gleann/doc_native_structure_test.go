package gleann

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func officeFile(t *testing.T, name string, parts map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for part, xml := range parts {
		w, err := zw.Create(part)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(xml)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func officeRels(items ...string) string {
	var b strings.Builder
	b.WriteString(`<Relationships>`)
	for i := 0; i+2 < len(items); i += 3 {
		b.WriteString(`<Relationship Id="` + items[i] + `" Type="http://x/relationships/` + items[i+1] + `" Target="` + items[i+2] + `"/>`)
	}
	return b.String() + `</Relationships>`
}

func wordPara(style, runs string) string {
	if style != "" {
		style = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	return `<w:p>` + style + runs + `</w:p>`
}

func run(text string) string { return `<w:r><w:t xml:space="preserve">` + text + `</w:t></w:r>` }

// TestDOCXStructure: what a Word file shows is read once and in place, and what
// it does not show stays out.
func TestDOCXStructure(t *testing.T) {
	const ns = ` xmlns:w="w" xmlns:mc="mc" xmlns:v="v"`
	box := `<w:txbxContent>` + wordPara("", run("in the box")) + `</w:txbxContent>`
	cell := func(props, content string) string { return `<w:tc>` + props + content + `</w:tc>` }
	body := wordPara("Kapak", run("Annual Report")) +
		wordPara("Balk1", run("Giriş")) +
		wordPara("Kurumsal", run("Company Chapter")) +
		wordPara("Icindekiler", run("Contents")) +
		wordPara("", run("Name:")+`<w:r><w:tab/></w:r>`+run("Ada")+`<w:r><w:br/></w:r>`+run("City: Bern")) +
		wordPara("", run("A bro")+run("ken word")+`<w:del><w:r><w:delText>deleted</w:delText></w:r></w:del><w:moveFrom>`+run("moved away")+`</w:moveFrom>`) +
		wordPara("", `<w:r><w:instrText>HYPERLINK "field code"</w:instrText></w:r>`+run("link text")) +
		wordPara("", run("Cited")+`<w:r><w:footnoteReference w:id="2"/></w:r>`+run(".")) +
		wordPara("", `<w:r><mc:AlternateContent><mc:Choice>`+box+`</mc:Choice><mc:Fallback>`+box+`</mc:Fallback></mc:AlternateContent></w:r>`+run("around the box")) +
		`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr>` + run("first") + `</w:p>` +
		`<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr></w:pPr>` + run("nested") + `</w:p>` +
		`<w:tbl><w:tr>` + cell(`<w:tcPr><w:gridSpan w:val="2"/></w:tcPr>`, wordPara("", run("Item"))) + cell("", wordPara("", run("Price"))) + `</w:tr><w:tr>` +
		cell("", wordPara("", run("a | b"))+wordPara("", run("second line"))) + cell("", `<w:tbl><w:tr>`+cell("", wordPara("", run("inner")))+`</w:tr></w:tbl>`+wordPara("", run("12"))) + cell("", wordPara("", run("30"))) +
		`</w:tr></w:tbl>` + wordPara("", run("The end."))
	path := officeFile(t, "hard.docx", map[string]string{
		"_rels/.rels":                   officeRels("r1", "officeDocument", "word/document2.xml"),
		"word/document2.xml":            `<w:document` + ns + `><w:body>` + body + `</w:body></w:document>`,
		"word/_rels/document2.xml.rels": officeRels("r1", "styles", "styles2.xml", "r2", "footnotes", "/word/footnotes.xml"),
		"word/styles2.xml": `<w:styles` + ns + `>` +
			`<w:style w:styleId="Kapak"><w:name w:val="Title"/></w:style>` +
			`<w:style w:styleId="Balk1"><w:name w:val="heading 1"/></w:style>` +
			`<w:style w:styleId="Kurumsal"><w:name w:val="Company"/><w:basedOn w:val="Balk1"/><w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>` +
			`<w:style w:styleId="Icindekiler"><w:name w:val="TOC Heading"/><w:basedOn w:val="Balk1"/><w:pPr><w:outlineLvl w:val="9"/></w:pPr></w:style>` +
			`<w:style w:styleId="A"><w:basedOn w:val="B"/></w:style><w:style w:styleId="B"><w:basedOn w:val="A"/></w:style></w:styles>`,
		"word/footnotes.xml": `<w:footnotes` + ns + `><w:footnote w:id="1">` + wordPara("", run("never cited")) + `</w:footnote><w:footnote w:id="2">` + wordPara("", run("the source")) + `</w:footnote></w:footnotes>`,
	})
	got, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `# hard.docx

## Annual Report

## Giriş

### Company Chapter

Contents

Name: Ada City: Bern

A broken word

link text

Cited[^1].

in the box

around the box

- first
  - nested

| Item |  | Price |
| --- | --- | --- |
| a \| b second line | inner 12 | 30 |

The end.

[^1]: the source

`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestDOCXDamaged: a file cut off in the middle is an error, not half a document.
func TestDOCXDamaged(t *testing.T) {
	path := officeFile(t, "cut.docx", map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:p>` + run("half")})
	if out, err := NewNativeExtractor().Extract(path); err == nil {
		t.Errorf("Extract = %q, want an error", out)
	}
}

// TestDOCXManyMergedCells: merged cells cannot ask for any amount of memory.
func TestDOCXManyMergedCells(t *testing.T) {
	c := `<w:tc><w:tcPr><w:gridSpan w:val="2000000000"/></w:tcPr>` + wordPara("", run("x")) + `</w:tc>`
	path := officeFile(t, "wide.docx", map[string]string{"word/document.xml": `<w:document xmlns:w="w"><w:tbl><w:tr>` + strings.Repeat(c, 50) + `</w:tr></w:tbl></w:document>`})
	out, err := NewNativeExtractor().Extract(path)
	if err != nil || len(out) > 2<<20 || strings.Count(out, "x") < 50 {
		t.Errorf("Extract gave %d bytes, %v", len(out), err)
	}
}

// TestPPTXStructure: slides come in the order of the presentation with title,
// lists, tables and notes, and without what repeats on every slide.
func TestPPTXStructure(t *testing.T) {
	const ns = ` xmlns:a="a" xmlns:p="p" xmlns:r="r"`
	r := func(s string) string { return `<a:r><a:t>` + s + `</a:t></a:r>` }
	shape := func(kind, paras string) string {
		return `<p:sp><p:nvPr><p:ph type="` + kind + `"/></p:nvPr><p:txBody>` + paras + `</p:txBody></p:sp>`
	}
	slide := func(s string) string { return `<p:sld` + ns + `>` + s + `</p:sld>` }
	path := officeFile(t, "talk.pptx", map[string]string{
		"ppt/presentation.xml":            `<p:presentation` + ns + `><p:sldIdLst><p:sldId id="256" r:id="b"/><p:sldId id="257" r:id="a"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": officeRels("a", "slide", "slides/slide1.xml", "b", "slide", "slides/slide7.xml"),
		"ppt/slides/slide7.xml": slide(shape("title", `<a:p>`+r("Open")+r("ing")+`</a:p>`) +
			shape("body", `<a:p>`+r("Hel")+r("lo there")+`</a:p><a:p><a:pPr><a:buChar/></a:pPr>`+r("one")+`</a:p><a:p><a:pPr lvl="1"><a:buChar/></a:pPr>`+r("two")+`</a:p>`) +
			shape("sldNum", `<a:p><a:fld><a:t>1</a:t></a:fld></a:p>`) + shape("ftr", `<a:p>`+r("Confidential")+`</a:p>`)),
		"ppt/slides/_rels/slide7.xml.rels": officeRels("n", "notesSlide", "../notesSlides/notesSlide1.xml"),
		"ppt/notesSlides/notesSlide1.xml":  slide(shape("body", `<a:p>`+r("Say welcome.")+`</a:p>`) + shape("sldNum", `<a:p>`+r("1")+`</a:p>`)),
		"ppt/slides/slide1.xml":            slide(`<a:tbl><a:tr><a:tc><a:p>` + r("Year") + `</a:p></a:tc><a:tc><a:p>` + r("Sales") + `</a:p></a:tc></a:tr><a:tr><a:tc><a:p>` + r("2025") + `</a:p></a:tc><a:tc><a:p>` + r("7") + `</a:p></a:tc></a:tr></a:tbl>`),
	})
	got, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `# talk.pptx

## Slide 1: Opening

Hello there

- one
  - two

Notes: Say welcome.

## Slide 2

| Year | Sales |
| --- | --- |
| 2025 | 7 |

`
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// TestHTMLStructure: the page is read as a browser shows it.
func TestHTMLStructure(t *testing.T) {
	const page = `<!DOCTYPE html><html><head><title>The Title</title><style>.css{color:red}</style><script>var js = "<p>fake</p>";</script></head><body>
<ul><li><a href="/a">Home</a></li><li><p>Contact</p></li></ul><div>first block</div><div>second block</div>
<h1 class="x">Main <em>Part</em></h1><h5>Deep</h5>
<p>AT&amp;T &lt;tag&gt;&nbsp;&ccedil;ay a &lt; b, <b>bo</b>ld, hy&shy;phen <code>if (a < b)</code></p><!-- a note -->
<table><caption>Prices</caption><tr><th>Fruit</th><th>Kind</th><th>Price</th></tr><tr><td rowspan="2">Apple | green</td><td>sweet</td><td>12</td></tr><tr><td>sour</td><td>13</td></tr><tr><td colspan="2">Sum</td><td>25</td></tr></table>
<ol><li>one<ul><li>inner</li></ul></li><li>two</li></ol>
<table><tr><td><h2>Placed</h2>by a table</td><td><table><tr><td>k</td><td>v</td></tr></table></td></tr></table>
<pre>line 1
  line 2</pre><img src="a.png" alt="A diagram"><noscript>no script</noscript></body></html>`
	want := "# page.html\n\nThe Title\n\n- Home\n- Contact\n\nfirst block\n\nsecond block\n\n## Main Part\n\n###### Deep\n\n" +
		"AT&T <tag> çay a < b, bold, hyphen if (a < b)\n\nPrices\n\n" +
		"| Fruit | Kind | Price |\n| --- | --- | --- |\n| Apple \\| green | sweet | 12 |\n|  | sour | 13 |\n| Sum |  | 25 |\n\n" +
		"- one\n  - inner\n- two\n\n### Placed\n\nby a table\n\n| k | v |\n| --- | --- |\n\n```\nline 1\n  line 2\n```\n\nA diagram\n\n"
	if got := htmlToMarkdown(page, "page.html"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got := htmlToMarkdown(strings.Repeat("<div>", 100_000)+"x", "deep.html"); !strings.HasPrefix(got, "# deep.html") {
		t.Errorf("deeply nested page = %.80q", got)
	}
}
