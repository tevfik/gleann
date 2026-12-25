package textenc

import "strings"

// minBase64 is the length from which embedded Base64 is cut out. Shorter runs
// can be an example or a test value that someone looks for.
const minBase64 = 200

// WithoutBase64 replaces the data of long "data:" addresses, such as a picture
// or font embedded in a Markdown, CSS or HTML file, by "…". They hold nothing
// to search for and would fill an index. Lines stay where they are.
func WithoutBase64(text string) string {
	const mark = ";base64,"
	var b strings.Builder
	rest := text
	for {
		i := strings.Index(rest, mark)
		if i < 0 {
			if b.Len() == 0 {
				return text
			}
			b.WriteString(rest)
			return b.String()
		}
		i += len(mark)
		n := 0
		for i+n < len(rest) && isBase64(rest[i+n]) {
			n++
		}
		b.WriteString(rest[:i])
		if n >= minBase64 {
			b.WriteString("…")
		} else {
			b.WriteString(rest[i : i+n])
		}
		rest = rest[i+n:]
	}
}

func isBase64(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '+' || c == '/' || c == '=' || c == '-' || c == '_' || c == '%'
}
