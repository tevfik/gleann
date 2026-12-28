package gleann

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// ── UDF, the documents of the Turkish courts (UYAP) ────────────

// extractUDF reads a petition or decision written with the editor of UYAP: a ZIP
// archive with content.xml, which holds all text in one block and then the
// paragraphs and tables, each with the place of its text in the block.
func (n *NativeExtractor) extractUDF(filePath string) (string, error) {
	r, err := zip.OpenReader(filePath)
	if err != nil {
		return "", fmt.Errorf("open udf: %w", err)
	}
	defer r.Close()
	const part = "content.xml"
	parts := newOfficeParts(r.File)
	if parts[part] == nil {
		return "", errors.New("content.xml not found in udf")
	}

	var o officeText
	var block strings.Builder // the text of the whole document
	var text []uint16         // the same in the units that places are counted in
	inBlock, inElements := false, false
	written := 0                                 // units of the text in paragraphs and tables
	word := func(name string) xml.StartElement { // tables are called as in Word
		return xml.StartElement{Name: xml.Name{Local: map[string]string{"table": "tbl", "row": "tr", "cell": "tc"}[name]}}
	}
	err = parts.walk(part, func(e xml.StartElement) bool {
		name := e.Name.Local
		switch {
		case !inElements:
			inBlock = name == "content"
			inElements = name == "elements"
			return inBlock || inElements || name == "template"
		case name == "paragraph":
			o.paras = append(o.paras, &officePara{bullet: officeAttr(e, "Bulleted") == "true" || officeAttr(e, "Numbered") == "true", indent: officeInt(e, "ListLevel")})
		case name == "table" || name == "row" || name == "cell":
			o.startTable(word(name))
		default:
			from := min(max(officeInt(e, "startOffset"), 0), len(text))
			to := min(from+max(officeInt(e, "length"), 0), len(text))
			if written += to - from; written > 4*len(text) {
				return false // each place is meant once: a small file must not fill the memory
			}
			o.write(strings.ReplaceAll(string(utf16.Decode(text[from:to])), "\uFFFC", " ")) // the place of a picture
		}
		return true
	}, func(name string) {
		switch {
		case inBlock && name == "content":
			inBlock = false
			text = utf16.Encode([]rune(block.String()))
		case name == "paragraph":
			o.endPara()
		case name == "table" || name == "row" || name == "cell":
			o.endTable(word(name).Name.Local)
		}
	}, func(b []byte) {
		if inBlock {
			block.Write(b)
		}
	})
	if err != nil {
		return "", err
	}
	if written > 4*len(text) {
		return "", errors.New("damaged udf: its text is used many times")
	}
	if o.b.Len() == 0 { // without paragraphs: the text as it is
		for line := range strings.Lines(strings.ReplaceAll(block.String(), "\uFFFC", " ")) {
			if line = strings.TrimSpace(line); line != "" {
				o.block(line)
			}
		}
	}
	return "# " + filepath.Base(filePath) + "\n\n" + o.b.String() + "\n\n", nil
}
