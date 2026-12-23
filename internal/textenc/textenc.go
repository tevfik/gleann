// Package textenc reads text files that are not UTF-8.
package textenc

import (
	"bytes"
	"log"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/net/html/charset"
)

// EnvName names the encoding of files that are not UTF-8 and have no byte order
// mark: a WHATWG label such as windows-1251 or shift_jis.
const EnvName = "GLEANN_TEXT_ENCODING"

// defaultEncoding is Windows-1252 with the Turkish letters in place of six
// Icelandic ones, so it reads Western European files as well.
const defaultEncoding = "windows-1254"

var warnUnknown sync.Once

func fallback() string {
	v := strings.TrimSpace(os.Getenv(EnvName))
	if v == "" {
		return defaultEncoding
	}
	if e, _ := charset.Lookup(v); e == nil {
		warnUnknown.Do(func() {
			log.Printf("%s=%q is not a known encoding; using %s", EnvName, v, defaultEncoding)
		})
		return defaultEncoding
	}
	return v
}

// HasUTF16BOM reports whether b starts with a UTF-16 byte order mark. Such a
// text is full of NUL bytes, which mark binary data everywhere else.
func HasUTF16BOM(b []byte) bool {
	return bytes.HasPrefix(b, []byte("\xff\xfe")) || bytes.HasPrefix(b, []byte("\xfe\xff"))
}

// Decode returns the text of a file as UTF-8. A byte order mark decides and is
// dropped; UTF-8 stays as it is, damaged bytes included when it is mostly
// intact; anything else is read in the fallback encoding.
func Decode(b []byte) string { return DecodeAs(b, "") }

// DecodeAs is Decode for a file that declares its encoding, as HTML can.
func DecodeAs(b []byte, declared string) string {
	switch {
	case bytes.HasPrefix(b, []byte("\xef\xbb\xbf")):
		return string(b[3:])
	case bytes.HasPrefix(b, []byte("\xff\xfe")):
		return decode(b[2:], "utf-16le")
	case bytes.HasPrefix(b, []byte("\xfe\xff")):
		return decode(b[2:], "utf-16be")
	case utf8.Valid(b), mostlyUTF8(b):
		return string(b)
	case declared != "":
		return decode(b, declared)
	}
	return decode(b, fallback())
}

func decode(b []byte, label string) string {
	if e, name := charset.Lookup(label); e != nil && name != "utf-8" {
		if out, err := e.NewDecoder().Bytes(b); err == nil {
			return string(out)
		}
	}
	return string(b)
}

// mostlyUTF8 reports whether b has more multi-byte UTF-8 characters than bytes
// that do not belong to one. Text in a single-byte encoding hardly ever has any.
func mostlyUTF8(b []byte) bool {
	good, bad := 0, 0
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && n == 1:
			bad++
		case n > 1:
			good++
		}
		b = b[n:]
	}
	return good > bad
}

// HTMLCharset is the encoding an HTML file declares in a meta element, or "".
func HTMLCharset(b []byte) string {
	head := b[:min(len(b), 1024)]
	if !bytes.Contains(bytes.ToLower(head), []byte("charset")) {
		return "" // DetermineEncoding would guess
	}
	_, name, _ := charset.DetermineEncoding(head, "")
	return name
}
