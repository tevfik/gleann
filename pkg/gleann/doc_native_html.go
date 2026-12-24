package gleann

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/tevfik/gleann/internal/textenc"
)

// ── HTML ───────────────────────────────────────────────────────

func (n *NativeExtractor) extractHTML(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return htmlToMarkdown(textenc.DecodeAs(data, textenc.HTMLCharset(data)), filePath), nil
}

// htmlToMarkdown turns the visible text of a page into Markdown with its
// headings, lists and tables.
func htmlToMarkdown(page, fileName string) string {
	r := &htmlReader{}
	r.paras = []*officePara{{}}
	// Parse accepts any input; it fails only when elements are nested absurdly
	// deep, and what was read until then is in the document.
	if doc, _ := html.Parse(strings.NewReader(page)); doc != nil {
		r.node(doc)
	}
	r.endBlock()
	return "# " + filepath.Base(fileName) + "\n\n" + r.b.String() + "\n\n"
}

type htmlReader struct {
	officeText
	lists int // open lists
}

// htmlHidden are elements whose text a browser does not show, or that are no text.
var htmlHidden = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Iframe: true,
	atom.Object: true, atom.Svg: true, atom.Datalist: true, atom.Rt: true, atom.Rp: true,
}

// htmlInline are elements that do not start a new line. All others do, also
// unknown ones, so that no words run together.
var htmlInline = map[atom.Atom]bool{
	atom.A: true, atom.Abbr: true, atom.Acronym: true, atom.B: true, atom.Bdi: true, atom.Bdo: true, atom.Big: true,
	atom.Cite: true, atom.Code: true, atom.Data: true, atom.Del: true, atom.Dfn: true, atom.Em: true, atom.Font: true,
	atom.I: true, atom.Ins: true, atom.Kbd: true, atom.Label: true, atom.Mark: true, atom.Nobr: true, atom.Q: true,
	atom.Ruby: true, atom.S: true, atom.Samp: true, atom.Small: true, atom.Span: true, atom.Strike: true,
	atom.Strong: true, atom.Sub: true, atom.Sup: true, atom.Time: true, atom.Tt: true, atom.U: true, atom.Var: true,
	atom.Wbr: true, atom.Img: true,
}

// endBlock ends the open paragraph and starts a plain one.
func (r *htmlReader) endBlock() {
	r.endPara()
	r.paras = append(r.paras, &officePara{})
}

// breakLine ends the open paragraph if it has text. An empty one stays, so
// that <li><p>text</p></li> is a list item.
func (r *htmlReader) breakLine() {
	if r.para().String() != "" {
		r.endBlock()
	}
}

func (r *htmlReader) children(n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		r.node(c)
	}
}

func (r *htmlReader) node(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		r.write(strings.ReplaceAll(n.Data, "\u00ad", "")) // soft hyphens split words for a search
		return
	case html.ElementNode:
	case html.DocumentNode:
		r.children(n)
		return
	default:
		return
	}
	switch {
	case htmlHidden[n.DataAtom]:
	case n.DataAtom == atom.Img:
		if alt := strings.TrimSpace(htmlAttr(n, "alt")); alt != "" {
			r.write(" " + alt + " ")
		}
	case n.DataAtom == atom.Pre && r.depth == 0:
		r.breakLine()
		if text := strings.Trim(htmlText(n), "\r\n"); strings.TrimSpace(text) != "" {
			fence := "```"
			for strings.Contains(text, fence) {
				fence += "`"
			}
			r.block(fence + "\n" + strings.TrimRight(text, " \t\r\n") + "\n" + fence)
		}
	case n.DataAtom == atom.Table && r.depth == 0 && htmlDataTable(n):
		r.breakLine()
		r.table(n)
	case htmlInline[n.DataAtom]:
		r.children(n)
	default:
		r.breakLine()
		switch n.DataAtom {
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			r.endBlock()
			r.para().level = int(n.Data[1]-'0') + 1 // the file name is the first heading
			r.children(n)
			r.endBlock()
		case atom.Li:
			r.endBlock()
			r.para().bullet, r.para().indent = true, max(0, r.lists-1)
			r.children(n)
			r.endBlock()
		case atom.Ul, atom.Ol, atom.Menu:
			r.lists++
			r.children(n)
			r.lists--
		default:
			r.children(n)
		}
		r.breakLine()
	}
}

// table writes a data table. Cells that reach into later rows leave an empty
// cell there, so the others stay in their column.
func (r *htmlReader) table(table *html.Node) {
	var rows []*html.Node
	for n := range table.Descendants() {
		switch n.DataAtom {
		case atom.Tr:
			rows = append(rows, n)
		case atom.Caption:
			r.children(n)
			r.breakLine()
		}
	}
	r.depth, r.rows, r.pad = 1, nil, 0
	var reach []int // rows each column is still covered for
	covered := func() bool { return len(r.row) < len(reach) && reach[len(r.row)] > 0 }
	for _, tr := range rows {
		r.row = nil
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.DataAtom != atom.Td && c.DataAtom != atom.Th {
				continue
			}
			for covered() {
				reach[len(r.row)]--
				r.row = append(r.row, "")
			}
			r.cell, r.span = nil, max(1, htmlInt(c, "colspan"))
			r.children(c)
			r.endBlock()
			first := len(r.row)
			r.endTable("tc")
			for i := first; i < len(r.row); i++ {
				for len(reach) <= i {
					reach = append(reach, 0)
				}
				reach[i] = max(0, htmlInt(c, "rowspan")-1)
			}
		}
		for i := len(r.row); i < len(reach); i++ {
			reach[i] = max(0, reach[i]-1)
		}
		r.endTable("tr")
	}
	r.endTable("tbl")
}

// htmlDataTable tells a table of data from one that only places parts of the
// page: that one holds another table or headings, or has a single column.
func htmlDataTable(table *html.Node) bool {
	columns := false
	for n := range table.Descendants() {
		switch n.DataAtom {
		case atom.Table, atom.H1, atom.H2, atom.H3, atom.Pre:
			return false
		case atom.Td, atom.Th:
			for s := n.PrevSibling; s != nil && !columns; s = s.PrevSibling {
				columns = s.DataAtom == atom.Td || s.DataAtom == atom.Th
			}
		}
	}
	return columns
}

func htmlText(n *html.Node) string {
	var b strings.Builder
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			b.WriteString(d.Data)
		} else if d.DataAtom == atom.Br {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func htmlAttr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func htmlInt(n *html.Node, name string) int {
	v, _ := strconv.Atoi(strings.TrimSpace(htmlAttr(n, name)))
	return min(v, 1000) // the limit browsers have
}
