package gleann

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/tevfik/gleann/internal/textenc"
)

// ── RTF ────────────────────────────────────────────────────────

func (n *NativeExtractor) extractRTF(filePath string) (string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	if !bytes.HasPrefix(bytes.TrimLeft(data, "\xef\xbb\xbf \r\n"), []byte(`{\rtf`)) {
		return "", fmt.Errorf("%s is not an RTF file", filepath.Base(filePath))
	}
	r := &rtfReader{page: "windows-1252", fonts: make(map[int]string)}
	r.paras = []*officePara{{}}
	r.uc = 1
	r.read(data)
	r.endLine()
	r.word("row", 0, false) // of a table that has no end
	r.closeTable()
	for i, note := range r.notes {
		r.block(fmt.Sprintf("[^%d]: %s", i+1, note))
	}
	return "# " + filepath.Base(filePath) + "\n\n" + r.b.String() + "\n\n", nil
}

// rtfHidden are the groups that hold no text of the document.
var rtfHidden = map[string]bool{
	"colortbl": true, "stylesheet": true, "info": true, "pict": true, "objdata": true, "fldinst": true,
	"header": true, "headerl": true, "headerr": true, "headerf": true,
	"footer": true, "footerl": true, "footerr": true, "footerf": true,
	"listtext": true, "pntext": true, "nonshppict": true, "xe": true, "tc": true, "sn": true, "sv": true,
}

// rtfShown are groups that programs may skip but that hold text.
var rtfShown = map[string]bool{"shptxt": true, "shpinst": true, "shprslt": true, "fldrslt": true, "footnote": true}

// rtfCharset gives the encoding of the character set of a font.
var rtfCharset = map[int]string{
	77: "macintosh", 128: "shift_jis", 129: "euc-kr", 134: "gbk", 136: "big5", 161: "windows-1253",
	162: "windows-1254", 163: "windows-1258", 177: "windows-1255", 178: "windows-1256", 186: "windows-1257",
	204: "windows-1251", 222: "windows-874", 238: "windows-1250", 0: "windows-1252",
}

// rtfGroup is what a group restores at its end.
type rtfGroup struct {
	skip  bool // its text is not part of the document
	table bool // it is the font table
	note  bool // it is a footnote
	font  int
	uc    int // characters that repeat a \u for old programs
}

type rtfReader struct {
	officeText
	rtfGroup
	stack   []rtfGroup
	page    string         // encoding of the document
	fonts   map[int]string // and of the fonts that have their own
	raw     []byte         // text not decoded yet
	units   []uint16       // UTF-16 not decoded yet
	drop    int            // characters left to skip after a \u
	inTable bool           // the paragraph is in a table cell
	notes   []string
}

// flush writes the text that waits to be decoded.
func (r *rtfReader) flush() {
	if len(r.raw) > 0 {
		label := r.fonts[r.font]
		if label == "" {
			label = r.page
		}
		r.write(textenc.DecodeAs(r.raw, label))
		r.raw = r.raw[:0]
	}
	if len(r.units) > 0 {
		r.write(string(utf16.Decode(r.units)))
		r.units = r.units[:0]
	}
}

func (r *rtfReader) char(c byte) {
	if r.drop > 0 {
		r.drop--
		return
	}
	if r.skip || r.table {
		return
	}
	if len(r.units) > 0 {
		r.flush()
	}
	r.raw = append(r.raw, c)
}

func (r *rtfReader) space(s string) {
	if !r.skip && !r.table {
		r.flush()
		r.write(s)
	}
}

// endLine ends the open paragraph; the next one starts with its properties.
func (r *rtfReader) endLine() {
	r.flush()
	p := r.para()
	if !r.inTable && !r.note {
		if p.String() != "" {
			r.closeTable()
		}
		r.endPara()
		r.paras = append(r.paras, &officePara{level: p.level, bullet: p.bullet, indent: p.indent})
		return
	}
	r.write(" ")
}

// endNote puts the text of a footnote aside and a mark in its place.
func (r *rtfReader) endNote() {
	text := r.para().String()
	r.paras = r.paras[:len(r.paras)-1]
	if text != "" {
		r.notes = append(r.notes, text)
		r.write(fmt.Sprintf("[^%d]", len(r.notes)))
	}
}

func (r *rtfReader) closeTable() {
	if len(r.rows) > 0 {
		r.block(strings.TrimSuffix(renderMarkdownTable(r.rows), "\n"))
		r.rows = nil
	}
}

func (r *rtfReader) read(data []byte) {
	for i := 0; i < len(data); {
		c := data[i]
		i++
		switch c {
		case '{':
			r.flush()
			r.drop = 0
			r.stack = append(r.stack, r.rtfGroup)
		case '}':
			r.flush()
			r.drop = 0
			if len(r.stack) > 0 {
				outer := r.stack[len(r.stack)-1]
				if r.note && !outer.note {
					r.endNote()
				}
				r.rtfGroup = outer
				r.stack = r.stack[:len(r.stack)-1]
			}
			if len(r.stack) == 0 { // the end; some files have garbage behind it
				return
			}
		case '\r', '\n', 0:
		case '\\':
			i = r.control(data, i)
		default:
			r.char(c)
		}
	}
}

// control reads what follows a backslash at i and returns where it ends.
func (r *rtfReader) control(data []byte, i int) int {
	if i >= len(data) {
		return i
	}
	c := data[i]
	if c < 'A' || c > 'z' || c > 'Z' && c < 'a' {
		i++
		switch c {
		case '\'':
			end := min(i+2, len(data))
			if v, err := strconv.ParseUint(string(data[i:end]), 16, 8); err == nil && end == i+2 {
				r.char(byte(v))
			}
			i = end
		case '~':
			r.char(' ')
		case '_':
			r.char('-')
		case '\\', '{', '}':
			r.char(c)
		case '\r', '\n':
			r.word("par", 0, false)
		case '*':
			// The group is for programs that know its name.
			if j := i + 1; bytes.HasSuffix(bytes.TrimRight(data[:i-2], "\r\n"), []byte("{")) && i < len(data) && data[i] == '\\' {
				for j < len(data) && data[j] >= 'a' && data[j] <= 'z' {
					j++
				}
				if !rtfShown[string(data[i+1:j])] {
					r.flush()
					r.skip = true
				}
			}
		}
		return i
	}
	start := i
	for i < len(data) && (data[i] >= 'a' && data[i] <= 'z' || data[i] >= 'A' && data[i] <= 'Z') {
		i++
	}
	name := string(data[start:i])
	start = i
	if i < len(data) && data[i] == '-' {
		i++
	}
	for i < len(data) && data[i] >= '0' && data[i] <= '9' {
		i++
	}
	value, err := strconv.Atoi(string(data[start:i]))
	if i < len(data) && data[i] == ' ' {
		i++
	}
	if name == "bin" { // that many bytes of a picture
		return min(len(data), i+max(0, value))
	}
	r.word(name, value, err == nil)
	return i
}

func (r *rtfReader) word(name string, value int, given bool) {
	on := !given || value != 0
	if rtfHidden[name] {
		r.flush()
		r.skip = true
		return
	}
	switch name {
	case "fonttbl":
		r.flush()
		r.table = true
		return
	case "uc":
		r.uc = max(0, value)
		return
	case "f":
		r.flush()
		r.font = value
		return
	case "fcharset":
		if r.table {
			r.fonts[r.font] = rtfCharset[value]
		}
		return
	case "ansicpg":
		if value > 0 {
			r.page = "windows-" + strconv.Itoa(value)
			if value == 65001 {
				r.page = "utf-8"
			}
		}
		return
	case "mac":
		r.page = "macintosh"
		return
	}
	if r.skip || r.table {
		return
	}
	switch name {
	case "u":
		if len(r.raw) > 0 {
			r.flush()
		}
		r.units = append(r.units, uint16(value)) // negative above 32767
		r.drop = r.uc
	case "v", "deleted":
		r.flush()
		r.skip = on // to the end of the group
	case "par", "sect", "page":
		r.endLine()
	case "pard":
		r.flush()
		if !r.note {
			p := r.para()
			p.level, p.bullet, p.indent, r.inTable = 0, false, 0, false
		}
	case "plain":
		r.flush()
	case "intbl":
		r.inTable = true
	case "outlinelevel":
		if value >= 0 && value < 9 {
			r.para().level = value + 2 // the file name is the first heading
		}
	case "ls":
		r.para().bullet = value > 0
	case "ilvl":
		r.para().indent = max(0, value)
	case "cell":
		if r.note {
			return
		}
		r.flush()
		r.row = append(r.row, csvCell.Replace(r.para().String()))
		r.paras = []*officePara{{}}
	case "row":
		r.flush()
		if strings.Join(r.row, "") != "" {
			r.rows = append(r.rows, r.row)
		}
		r.row = nil
	case "tab", "line", "nestcell", "nestrow", "emspace", "enspace", "qmspace", "column":
		r.space(" ")
	case "emdash":
		r.space("—")
	case "endash":
		r.space("–")
	case "bullet":
		r.space("•")
	case "lquote":
		r.space("‘")
	case "rquote":
		r.space("’")
	case "ldblquote":
		r.space("“")
	case "rdblquote":
		r.space("”")
	case "footnote":
		if r.flush(); !r.note {
			r.note = true
			r.paras = append(r.paras, &officePara{})
		}
	}
}
