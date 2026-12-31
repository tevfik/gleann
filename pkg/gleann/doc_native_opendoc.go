package gleann

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tevfik/gleann/internal/textenc"
)

// ── OpenDocument (.odt, .ods, .odp) ────────────────────────────

func (n *NativeExtractor) extractOpenDocument(filePath string) (string, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", filepath.Ext(filePath), err)
	}
	defer r.Close()
	parts := newOfficeParts(r.File)
	if parts["content.xml"] == nil {
		return "", fmt.Errorf("content.xml not found in %s", filepath.Base(filePath))
	}
	o := &openReader{officeText: &officeText{}, sheets: strings.EqualFold(filepath.Ext(filePath), ".ods")}
	if err := parts.walk("content.xml", o.start, o.end, o.chars); err != nil {
		return "", err // also a document with a password: its parts are encrypted
	}
	for i, note := range o.notes {
		o.block(fmt.Sprintf("[^%d]: %s", i+1, note))
	}
	return "# " + filepath.Base(filePath) + "\n\n" + o.b.String() + "\n\n", nil
}

// openReader turns content.xml into Markdown.
type openReader struct {
	*officeText
	outer   *officeText // the text around the open note
	notes   []string
	lists   int
	slides  int
	sheets  bool
	rowReps int
	reps    int // how often the open cell is repeated
}

func (o *openReader) start(e xml.StartElement) bool {
	switch e.Name.Local {
	case "tracked-changes", "annotation", "note-citation", "forms", "title", "desc", "event-listeners",
		"scripts", "automatic-styles", "font-face-decls", "table-of-content-source", "date-time-decl", "footer-decl", "header-decl":
		return false
	case "page":
		o.slides++
		o.block(strings.TrimSuffix(fmt.Sprintf("## Slide %d: %s", o.slides, slideName(officeAttr(e, "name"))), ": "))
	case "notes":
		o.block("Notes:")
	case "note-body":
		if o.outer == nil {
			o.outer, o.officeText = o.officeText, &officeText{}
		}
	case "list":
		o.lists++
	case "p", "h":
		p := &officePara{}
		if e.Name.Local == "h" {
			p.level = max(1, officeInt(e, "outline-level")) + 1 // the file name is the first heading
		} else if o.lists > 0 {
			p.bullet, p.indent = true, o.lists-1
		}
		o.paras = append(o.paras, p)
	case "s", "tab", "line-break":
		o.write(" ")
	case "table":
		if o.sheets && o.depth == 0 {
			o.block("## " + officeAttr(e, "name"))
		}
		o.startTable(xml.StartElement{Name: xml.Name{Local: "tbl"}})
	case "table-row":
		if o.depth == 1 {
			o.rowReps = max(1, officeInt(e, "number-rows-repeated"))
		}
		o.startTable(xml.StartElement{Name: xml.Name{Local: "tr"}})
	case "table-cell", "covered-table-cell":
		o.startTable(xml.StartElement{Name: xml.Name{Local: "tc"}})
		if o.depth == 1 {
			o.reps = max(1, officeInt(e, "number-columns-repeated"))
		}
	}
	return true
}

func (o *openReader) end(name string) {
	switch name {
	case "note-body":
		if o.outer != nil {
			o.notes = append(o.notes, strings.Join(strings.Fields(o.b.String()), " "))
			o.officeText, o.outer = o.outer, nil
			o.write(fmt.Sprintf("[^%d]", len(o.notes)))
		}
	case "list":
		o.lists--
	case "p", "h":
		o.endPara()
	case "table-cell", "covered-table-cell":
		if o.depth != 1 {
			return
		}
		text := strings.Join(o.cell, "")
		o.endTable("tc")
		if text == "" {
			o.skipCells(o.reps - 1)
			return
		}
		for i := 1; i < o.reps && o.pad < maxOfficePad; i++ {
			o.pad++
			o.row = append(o.row, o.row[len(o.row)-1])
		}
	case "table-row":
		o.endTable("tr")
		if o.depth == 1 && strings.Join(o.row, "") != "" {
			for i := 1; i < o.rowReps && o.pad < maxOfficePad; i++ {
				o.pad += len(o.row)
				o.rows = append(o.rows, o.row)
			}
		}
	case "table":
		if o.depth == 1 {
			var cells sheetCells
			for _, row := range o.rows {
				cells.add(row)
			}
			o.rows = cells.table()
		}
		o.endTable("tbl")
	}
}

func (o *openReader) chars(text []byte) { o.write(string(text)) }

// slideName leaves out the names that programs give ("page3", "Slide 3").
func slideName(name string) string {
	if strings.TrimLeft(name, "0123456789") == "" || defaultSlideName.MatchString(name) {
		return ""
	}
	return name
}

var defaultSlideName = regexp.MustCompile(`(?i)^(?:page|slide|slayt|sayfa|folie|seite)[ _-]?\d+$`)

// ── EPUB ───────────────────────────────────────────────────────

// emptyRawElement matches elements that XHTML may write as empty and that HTML
// would read as open until the end of the page.
var emptyRawElement = regexp.MustCompile(`(?i)<(title|script|style|iframe|textarea|noscript)\b([^<>]*)/>`)

// epubHead is the head of a page. Its title is often the name of the file.
var epubHead = regexp.MustCompile(`(?is)<head\b.*?</head\s*>`)

func (n *NativeExtractor) extractEPUB(filePath string) (string, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return "", fmt.Errorf("open epub: %w", err)
	}
	defer r.Close()
	parts := newOfficeParts(r.File)

	opf := ""
	err = parts.walk("META-INF/container.xml", func(e xml.StartElement) bool {
		if e.Name.Local == "rootfile" && opf == "" {
			opf = officeAttr(e, "full-path")
		}
		return true
	}, nil, nil)
	if err != nil {
		return "", err
	}
	if parts[opf] == nil {
		return "", fmt.Errorf("no package document in %s", filepath.Base(filePath))
	}
	locked := make(map[string]bool)
	err = parts.walk("META-INF/encryption.xml", func(e xml.StartElement) bool {
		if e.Name.Local == "CipherReference" {
			locked[epubPath("", officeAttr(e, "URI"))] = true
		}
		return true
	}, nil, nil)
	if err != nil {
		return "", err
	}

	files := make(map[string]string)
	var order, head []string
	field := ""
	err = parts.walk(opf, func(e xml.StartElement) bool {
		field = ""
		switch e.Name.Local {
		case "item":
			// The table of contents repeats the headings.
			if !slices.Contains(strings.Fields(officeAttr(e, "properties")), "nav") {
				files[officeAttr(e, "id")] = epubPath(path.Dir(opf), officeAttr(e, "href"))
			}
		case "itemref":
			order = append(order, officeAttr(e, "idref"))
		case "title", "creator":
			field = map[string]string{"title": "Title", "creator": "Author"}[e.Name.Local]
		}
		return true
	}, func(string) { field = "" }, func(text []byte) {
		if t := strings.Join(strings.Fields(string(text)), " "); field != "" && t != "" {
			head = append(head, "- "+field+": "+t)
		}
	})
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	if len(head) > 0 {
		b.WriteString(strings.Join(head, "\n") + "\n\n")
	}
	total := 0
	for _, id := range order {
		name := files[id]
		f := parts[name]
		if f == nil {
			continue
		}
		if locked[name] {
			return "", fmt.Errorf("%s has copy protection", filepath.Base(filePath))
		}
		page, err := readOfficePart(f)
		if err != nil {
			return "", fmt.Errorf("%s: %w", name, err)
		}
		if total += len(page); total > maxOfficeXML {
			return "", fmt.Errorf("%s is too large (limit %d MiB unpacked)", filepath.Base(filePath), maxOfficeXML>>20)
		}
		text := emptyRawElement.ReplaceAllString(textenc.DecodeAs(page, textenc.HTMLCharset(page)), "<$1$2></$1>")
		if text = htmlBody(epubHead.ReplaceAllString(text, "")); text != "" {
			b.WriteString(text + "\n\n")
		}
	}
	return b.String(), nil
}

// epubPath is the part that a reference in directory dir means.
func epubPath(dir, ref string) string {
	ref, _, _ = strings.Cut(ref, "#")
	if p, err := url.PathUnescape(ref); err == nil {
		ref = p
	}
	return strings.TrimPrefix(path.Join("/", dir, ref), "/")
}

func readOfficePart(f *zip.File) ([]byte, error) {
	rc, err := openOfficeXML(f)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
