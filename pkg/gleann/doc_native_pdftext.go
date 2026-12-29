package gleann

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	gopdf "github.com/ledongthuc/pdf"
)

// wordGap is the empty space, in parts of the font size, from which on two
// letters belong to two words. Kerning stays below it, a space is about 0.25.
const wordGap = 0.13

// Fonts of old Macs often do not say what their codes mean. Every PDF reader
// then takes the codes of Mac Roman for those of Windows, and "classification"
// comes out as "classiÞcation".
var (
	macFi     = regexp.MustCompile(`\p{Ll}Þ\p{Ll}`)
	macRoman  = strings.NewReplacer("Þ", "fi", "ß", "fl", "Ð", "–", "Ñ", "—", "Ò", "“", "Ó", "”", "Ô", "‘", "Õ", "’")
	ligatures = strings.NewReplacer("ﬀ", "ff", "ﬁ", "fi", "ﬂ", "fl", "ﬃ", "ffi", "ﬄ", "ffl")
)

// plainLetters writes the joined letters of a PDF text as the letters they are.
// A capital Þ inside lower-case words gives away the codes of a Mac: Icelandic has
// it only at the start of a word, and formulas in which it is a bracket have ð too.
func plainLetters(text string) string {
	if !strings.ContainsAny(text, "ðþ") && len(macFi.FindAllString(text, 3)) == 3 {
		text = macRoman.Replace(text)
	}
	return ligatures.Replace(text)
}

// pdfPageText returns the text of a page in the order it is drawn. Many PDFs,
// all those of LaTeX among them, have no spaces: they only move the pen. So a
// move along the line is a space when it is wider than wordGap, and a move to
// another line is a line break. A page that cannot be read gives an error and
// the text up to there.
func pdfPageText(page gopdf.Page) (text string, err error) {
	var out strings.Builder
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("reading the page: %v", r)
		}
		text = out.String()
	}()
	contents := page.V.Key("Contents")
	if contents.Kind() == gopdf.Null {
		return "", nil
	}

	type pdfFont struct {
		gopdf.Font
		width [256]float64
		known bool // the widths of its characters are known
	}
	fonts := map[string]*pdfFont{} // the names are those of this page only
	var (
		font             = &pdfFont{}
		size, char, lead float64
		tm               = [6]float64{1, 0, 0, 1, 0, 0}
		pen              float64 // from the start of the line to the end of the last text
		known            = true  // pen is exact
		last             byte
		write            = func(s string) { out.WriteString(s); last = s[len(s)-1] }
		space            = func() {
			if out.Len() > 0 && last != ' ' && last != '\n' {
				write(" ")
			}
		}
		newline = func() {
			if out.Len() > 0 && last != '\n' {
				write("\n")
			}
			pen, known = 0, true
		}
		// moved ends the text at the pen; the next one starts dx, dy from the start of the last.
		moved = func(dx, dy float64) {
			tm[4], tm[5] = tm[4]+dx*tm[0]+dy*tm[2], tm[5]+dx*tm[1]+dy*tm[3]
			switch {
			case math.Abs(dy) > size/2 || dx-pen < -2*size:
				newline()
			case !known || dx-pen > wordGap*size:
				space()
			}
			pen, known = 0, true
		}
		show = func(raw string) {
			if font.V.Kind() == gopdf.Null {
				return
			}
			if s := font.Encoder().Decode(raw); s != "" {
				write(s)
			}
			known = known && font.known
			for i := range len(raw) {
				pen += font.width[raw[i]]*size + char
			}
		}
	)

	gopdf.Interpret(contents, func(stk *gopdf.Stack, op string) {
		args := make([]gopdf.Value, stk.Len())
		for i := len(args) - 1; i >= 0; i-- {
			args[i] = stk.Pop()
		}
		num := func(i int) float64 {
			if i < len(args) {
				return args[i].Float64()
			}
			return 0
		}
		switch op {
		case "BT":
			newline()
			tm = [6]float64{1, 0, 0, 1, 0, 0}
		case "Tf":
			if len(args) != 2 {
				return
			}
			name := args[0].Name()
			if fonts[name] == nil {
				f := &pdfFont{Font: page.Font(name)}
				widths, first, unit := f.Widths(), f.FirstChar(), 0.001
				if m := f.V.Key("FontMatrix"); m.Len() == 6 { // Type 3
					unit = m.Index(0).Float64()
				}
				for i, w := range widths {
					if c := first + i; c >= 0 && c < len(f.width) {
						f.width[c] = w * unit
					}
				}
				f.known = len(widths) > 0
				fonts[name] = f
			}
			font, size = fonts[name], num(1)
		case "Tc":
			char = num(0)
		case "TL":
			lead = num(0)
		case "Td", "TD":
			if op == "TD" {
				lead = -num(1)
			}
			moved(num(0), num(1))
		case "Tm":
			if len(args) != 6 {
				return
			}
			next := [6]float64{num(0), num(1), num(2), num(3), num(4), num(5)}
			// The move in the units of the text; a turned or mirrored line is a new one.
			if tm[0] == 0 || next[0]*tm[0] <= 0 || next[1] != tm[1] || next[3] == 0 {
				newline()
			} else {
				moved((next[4]-tm[4])/tm[0], (next[5]-tm[5])/next[3])
			}
			tm = next
		case "T*":
			moved(0, -lead)
			newline()
		case "'", "\"":
			moved(0, -lead)
			newline()
			if len(args) > 0 {
				show(args[len(args)-1].RawString())
			}
		case "Tj":
			if len(args) > 0 {
				show(args[0].RawString())
			}
		case "TJ":
			if len(args) == 0 {
				return
			}
			gap := 0.0
			for i := range args[0].Len() {
				x := args[0].Index(i)
				if x.Kind() != gopdf.String {
					gap -= x.Float64() / 1000
					continue
				}
				if gap > wordGap {
					space()
				}
				pen += gap * size
				gap = 0
				show(x.RawString())
			}
			pen += gap * size
		}
	})
	return out.String(), nil
}
