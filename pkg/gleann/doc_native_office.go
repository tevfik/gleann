package gleann

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ── DOCX and PPTX ──────────────────────────────────────────────
// Both are ZIP archives of XML parts that name each other in .rels files.

// maxOfficeXML is how large one XML part of an office file may get when it is
// unpacked. A small file can hold one that fills the memory.
const maxOfficeXML = 256 << 20

// openOfficeXML opens a part of an office file unless it is too large. The
// reader ends at the size the archive names (archive/zip checks it).
func openOfficeXML(f *zip.File) (io.ReadCloser, error) {
	if f.UncompressedSize64 > maxOfficeXML {
		return nil, fmt.Errorf("%s is too large: %d MiB unpacked (limit %d MiB)", f.Name, f.UncompressedSize64>>20, maxOfficeXML>>20)
	}
	return f.Open()
}

type officeParts map[string]*zip.File

func newOfficeParts(files []*zip.File) officeParts {
	parts := make(officeParts, len(files))
	for _, f := range files {
		parts[strings.TrimPrefix(filepath.ToSlash(f.Name), "/")] = f
	}
	return parts
}

// walk calls start, end and text for the XML of one part. When start returns
// false the element is skipped with all it holds. A missing part has nothing.
func (p officeParts) walk(name string, start func(xml.StartElement) bool, end func(string), text func([]byte)) error {
	f := p[name]
	if f == nil {
		return nil
	}
	rc, err := openOfficeXML(f)
	if err != nil {
		return err
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			if !start(e) {
				if err := dec.Skip(); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
		case xml.EndElement:
			if end != nil {
				end(e.Name.Local)
			}
		case xml.CharData:
			if text != nil {
				text(e)
			}
		}
	}
}

// officeRel is a relationship of a part: its kind ("styles", "slide") and the
// part it points to.
type officeRel struct{ kind, part string }

func (p officeParts) rels(name string) map[string]officeRel {
	out := make(map[string]officeRel)
	dir, base := path.Split(name)
	// A damaged .rels file leaves the default names, so its error says nothing.
	_ = p.walk(dir+"_rels/"+base+".rels", func(e xml.StartElement) bool {
		if target := officeAttr(e, "Target"); e.Name.Local == "Relationship" && officeAttr(e, "TargetMode") != "External" {
			if !strings.HasPrefix(target, "/") {
				target = path.Join(dir, target)
			}
			out[officeAttr(e, "Id")] = officeRel{kind: path.Base(officeAttr(e, "Type")), part: strings.TrimPrefix(target, "/")}
		}
		return true
	}, nil, nil)
	return out
}

// related returns the part of the given kind that a part with these
// relationships uses, or the usual name.
func (p officeParts) related(rels map[string]officeRel, kind, usual string) string {
	for _, id := range slices.Sorted(maps.Keys(rels)) {
		if r := rels[id]; r.kind == kind && p[r.part] != nil {
			return r.part
		}
	}
	return usual
}

func officeAttr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func officeInt(e xml.StartElement, name string) int {
	n, _ := strconv.Atoi(officeAttr(e, name))
	return n
}

// officePara is one paragraph while it is read.
type officePara struct {
	text   strings.Builder
	level  int // heading level, 0 for text
	bullet bool
	indent int
}

func (p *officePara) String() string { return strings.Join(strings.Fields(p.text.String()), " ") }

// officeText collects the Markdown of a document: paragraphs, list items and
// tables. A table inside a table becomes text of the cell it is in.
type officeText struct {
	b     strings.Builder
	list  bool          // the last block was a list item
	paras []*officePara // open paragraphs; a text box puts one inside another

	depth int // open tables
	rows  [][]string
	row   []string
	cell  []string
	span  int // columns the open cell covers
	pad   int // cells added for merged ones
}

// maxOfficePad limits the empty cells a table gets for its merged cells; a small
// file can ask for millions of them.
const maxOfficePad = 100_000

func (o *officeText) para() *officePara {
	if len(o.paras) == 0 {
		return nil
	}
	return o.paras[len(o.paras)-1]
}

func (o *officeText) write(s string) {
	if p := o.para(); p != nil {
		p.text.WriteString(s)
	}
}

func (o *officeText) block(s string) {
	if o.b.Len() > 0 {
		o.b.WriteString("\n\n")
	}
	o.b.WriteString(s)
	o.list = false
}

func (o *officeText) endPara() {
	p := o.para()
	if p == nil {
		return
	}
	o.paras = o.paras[:len(o.paras)-1]
	text := p.String()
	switch {
	case text == "":
	case o.depth > 0:
		o.cell = append(o.cell, text)
	case p.level > 0:
		o.block(strings.Repeat("#", min(p.level, 6)) + " " + text)
	case p.bullet:
		item := strings.Repeat("  ", min(p.indent, 8)) + "- " + text
		if o.list {
			o.b.WriteString("\n" + item)
		} else {
			o.block(item)
		}
		o.list = true
	default:
		o.block(text)
	}
}

// skipCells adds the empty cells n merged columns need.
func (o *officeText) skipCells(n int) {
	n = min(max(n, 0), maxOfficePad-o.pad)
	o.pad += n
	o.row = append(o.row, make([]string, n)...)
}

func (o *officeText) startTable(e xml.StartElement) {
	switch e.Name.Local {
	case "tbl":
		if o.depth++; o.depth == 1 {
			o.rows, o.pad = nil, 0
		}
	case "tr":
		if o.depth == 1 {
			o.row = nil
		}
	case "tc":
		if o.depth == 1 {
			o.cell, o.span = nil, 1 // PowerPoint writes the merged cells as empty ones
		}
	}
}

func (o *officeText) endTable(name string) {
	switch name {
	case "tc":
		if o.depth == 1 {
			o.row = append(o.row, csvCell.Replace(strings.Join(o.cell, " ")))
			o.skipCells(o.span - 1)
			o.cell = nil
		}
	case "tr":
		if o.depth == 1 && strings.Join(o.row, "") != "" {
			o.rows = append(o.rows, o.row)
		}
	case "tbl":
		if o.depth == 0 {
			return
		}
		if o.depth--; o.depth == 0 && len(o.rows) > 0 {
			o.block(strings.TrimSuffix(renderMarkdownTable(o.rows), "\n"))
			o.rows = nil
		}
	}
}

// ── DOCX ───────────────────────────────────────────────────────

var (
	wordHeading = regexp.MustCompile(`^(?:heading|başlık)\s*([1-9])$`)
	// The ids of localized styles look like "Heading1" and, in Turkish, "Balk1".
	wordHeadingID = regexp.MustCompile(`(?i)^(?:heading|balk|başlık)\s*([1-9])$`)
)

func (n *NativeExtractor) extractDOCX(filePath string) (string, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return "", fmt.Errorf("open docx: %w", err)
	}
	defer r.Close()
	parts := newOfficeParts(r.File)
	doc := parts.related(parts.rels(""), "officeDocument", "word/document.xml")
	if parts[doc] == nil {
		return "", fmt.Errorf("word/document.xml not found in docx")
	}
	rels := parts.rels(doc)
	styles, err := parts.wordStyles(parts.related(rels, "styles", "word/styles.xml"))
	if err != nil {
		return "", err
	}
	w := &wordReader{styles: styles, notes: make(map[string]string), number: make(map[string]int)}
	for _, kind := range []string{"footnote", "endnote"} {
		if err := w.readNotes(parts, parts.related(rels, kind+"s", "word/"+kind+"s.xml"), kind); err != nil {
			return "", err
		}
	}
	if err := parts.walk(doc, w.start, w.end, w.chars); err != nil {
		return "", err
	}
	for i, key := range w.cited {
		w.block(fmt.Sprintf("[^%d]: %s", i+1, w.notes[key]))
	}
	return "# " + filepath.Base(filePath) + "\n\n" + w.b.String() + "\n\n", nil
}

// wordStyles returns the heading level of each paragraph style (1 is "Heading
// 1" and the title, 0 is known not to be a heading). A template's own style is
// a heading when it is based on one or has an outline level; the level 9 means
// body text (Word's "TOC Heading").
func (p officeParts) wordStyles(name string) (map[string]int, error) {
	type style struct {
		base           string
		level, outline int
	}
	styles := make(map[string]*style)
	var cur *style
	err := p.walk(name, func(e xml.StartElement) bool {
		switch e.Name.Local {
		case "style":
			cur = &style{outline: -1}
			styles[officeAttr(e, "styleId")] = cur
		case "name":
			if cur != nil {
				cur.level = wordHeadingLevel(wordHeading, strings.ToLower(officeAttr(e, "val")))
			}
		case "basedOn":
			if cur != nil {
				cur.base = officeAttr(e, "val")
			}
		case "outlineLvl":
			if cur != nil {
				cur.outline = officeInt(e, "val")
			}
		}
		return true
	}, func(el string) {
		if el == "style" {
			cur = nil
		}
	}, nil)
	levels := make(map[string]int, len(styles))
	for id, st := range styles {
		// The steps are limited: a damaged file can have styles based on each other.
		for steps := 0; st != nil && steps < 20; steps++ {
			if st.level == 0 && st.outline >= 0 && st.outline < 9 {
				st.level = st.outline + 1
			}
			if st.level > 0 || st.outline >= 9 {
				levels[id] = st.level
				break
			}
			st = styles[st.base]
		}
	}
	return levels, err
}

func wordHeadingLevel(re *regexp.Regexp, name string) int {
	if strings.EqualFold(name, "title") {
		return 1
	}
	if m := re.FindStringSubmatch(name); m != nil {
		return int(m[1][0] - '0')
	}
	return 0
}

// wordReader turns word/document.xml into Markdown.
type wordReader struct {
	officeText
	styles map[string]int
	notes  map[string]string // text of the footnotes and endnotes by kind and id
	number map[string]int    // number of a cited note in the text
	cited  []string
	inText bool
}

// wordHidden reports an element without visible text of its own: what tracked
// changes replaced (deleted text is not in w:t), the reading aid above East
// Asian text, and the older copy of a text box next to the current one.
func wordHidden(name string) bool {
	return name == "moveFrom" || name == "rt" || name == "Fallback" || strings.HasSuffix(name, "PrChange")
}

func (w *wordReader) start(e xml.StartElement) bool {
	name := e.Name.Local
	if wordHidden(name) {
		return false
	}
	p := w.para()
	switch name {
	case "p":
		w.paras = append(w.paras, &officePara{})
	case "tbl", "tr", "tc":
		w.startTable(e)
	case "gridSpan":
		if w.depth == 1 {
			w.span = max(1, officeInt(e, "val"))
		}
	case "gridBefore":
		if w.depth == 1 {
			w.skipCells(officeInt(e, "val"))
		}
	case "t":
		w.inText = true
	case "tab", "br", "cr":
		w.write(" ")
	case "noBreakHyphen":
		w.write("-")
	case "footnoteReference", "endnoteReference":
		key := strings.TrimSuffix(name, "Reference") + officeAttr(e, "id")
		if p == nil || w.notes[key] == "" {
			break
		}
		if w.number[key] == 0 {
			w.cited = append(w.cited, key)
			w.number[key] = len(w.cited)
		}
		w.write(fmt.Sprintf("[^%d]", w.number[key]))
	}
	if p == nil {
		return true
	}
	switch name {
	case "pStyle":
		id := officeAttr(e, "val")
		level, known := w.styles[id]
		if !known {
			level = wordHeadingLevel(wordHeadingID, id)
		}
		if level > 0 {
			p.level = level + 1 // the file name is the first heading
		}
		p.bullet = p.bullet || strings.Contains(id, "ListParagraph")
	case "outlineLvl":
		if n := officeInt(e, "val"); p.level == 0 && n >= 0 && n < 9 {
			p.level = n + 2
		}
	case "numPr":
		p.bullet = true
	case "numId":
		p.bullet = officeAttr(e, "val") != "0" // 0 takes the numbering of the style off
	case "ilvl":
		p.indent = max(0, officeInt(e, "val"))
	}
	return true
}

func (w *wordReader) end(name string) {
	switch name {
	case "t":
		w.inText = false
	case "p":
		w.endPara()
	case "tbl", "tr", "tc":
		w.endTable(name)
	}
}

func (w *wordReader) chars(text []byte) {
	if w.inText {
		w.write(string(text))
	}
}

func (w *wordReader) readNotes(parts officeParts, name, kind string) error {
	var note *officePara
	inText := false
	key := ""
	return parts.walk(name, func(e xml.StartElement) bool {
		switch e.Name.Local {
		case kind:
			key, note = kind+officeAttr(e, "id"), &officePara{}
		case "t":
			inText = note != nil
		case "p", "tab", "br", "cr":
			if note != nil {
				note.text.WriteString(" ")
			}
		}
		return !wordHidden(e.Name.Local)
	}, func(el string) {
		switch el {
		case "t":
			inText = false
		case kind:
			w.notes[key], note = note.String(), nil
		}
	}, func(text []byte) {
		if inText {
			note.text.Write(text)
		}
	})
}

// ── PPTX ───────────────────────────────────────────────────────

func (n *NativeExtractor) extractPPTX(filePath string) (string, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return "", fmt.Errorf("open pptx: %w", err)
	}
	defer r.Close()
	parts := newOfficeParts(r.File)

	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	for i, name := range parts.slides() {
		slide := &slideReader{}
		// What was read before an error in a slide is kept, and so are the other slides.
		_ = parts.walk(name, slide.start, slide.end, slide.chars)
		text := strings.TrimSpace(slide.b.String())
		if notes := parts.related(parts.rels(name), "notesSlide", ""); notes != "" {
			nr := &slideReader{}
			_ = parts.walk(notes, nr.start, nr.end, nr.chars)
			if nt := strings.TrimSpace(nr.b.String()); nt != "" {
				text = strings.TrimSpace(text + "\n\nNotes: " + nt)
			}
		}
		if title := slide.title.String(); title != "" || text != "" {
			b.WriteString(strings.TrimSuffix(fmt.Sprintf("## Slide %d: %s", i+1, title), ": "))
			b.WriteString("\n\n" + text + "\n\n")
		}
	}
	return b.String(), nil
}

// slides returns the slides in the order of the presentation, or of their file
// numbers when the presentation does not name them.
func (p officeParts) slides() []string {
	var out []string
	const pres = "ppt/presentation.xml"
	rels := p.rels(pres)
	_ = p.walk(pres, func(e xml.StartElement) bool {
		if e.Name.Local == "sldId" {
			for _, a := range e.Attr { // r:id; the plain id is a number of its own
				name := rels[a.Value].part
				if a.Name.Local == "id" && a.Name.Space != "" && p[name] != nil && !slices.Contains(out, name) {
					out = append(out, name)
				}
			}
		}
		return true
	}, nil, nil)
	if len(out) > 0 {
		return out
	}
	number := func(name string) int {
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "ppt/slides/slide"), ".xml"))
		return n
	}
	for name := range p {
		if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
			out = append(out, name)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		return max(-1, min(1, number(a)-number(b)))
	})
	return out
}

// slideReader turns a slide, or its notes page, into Markdown.
type slideReader struct {
	officeText
	title  officePara
	shape  string // placeholder type of the open shape
	inText bool
}

func (s *slideReader) start(e xml.StartElement) bool {
	switch e.Name.Local {
	case "Fallback":
		return false
	case "sp":
		s.shape = ""
	case "ph":
		s.shape = officeAttr(e, "type")
	case "p":
		s.paras = append(s.paras, &officePara{})
	case "pPr":
		if p := s.para(); p != nil {
			p.indent = max(0, officeInt(e, "lvl"))
		}
	case "buChar", "buAutoNum":
		if p := s.para(); p != nil {
			p.bullet = true
		}
	case "tbl", "tr", "tc":
		s.startTable(e)
	case "br", "tab":
		s.write(" ")
	case "t":
		if s.para() == nil { // text without a paragraph
			s.paras = append(s.paras, &officePara{})
			s.shape = "text"
		}
		s.inText = true
	}
	return true
}

func (s *slideReader) end(name string) {
	switch name {
	case "t":
		if s.inText = false; s.shape == "text" {
			s.endPara()
			s.shape = ""
		}
	case "p":
		p := s.para()
		if p == nil {
			return
		}
		switch s.shape {
		case "title", "ctrTitle":
			s.title.text.WriteString(p.String() + " ")
			s.paras = s.paras[:len(s.paras)-1]
		case "sldNum", "dt", "ftr", "hdr": // the same on every slide
			s.paras = s.paras[:len(s.paras)-1]
		default:
			s.endPara()
		}
	case "sp":
		s.shape = ""
	case "tbl", "tr", "tc":
		s.endTable(name)
	}
}

func (s *slideReader) chars(text []byte) {
	if s.inText {
		s.write(string(text))
	}
}
