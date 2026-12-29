package gleann

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPlainLetters(t *testing.T) {
	for in, want := range map[string]string{
		"classiÞcation, coefÞcient, deÞned: ÒoverßowÓ 3Ð5": "classification, coefficient, defined: “overflow” 3–5",
		"Það er Þórður, Þingvellir":                        "Það er Þórður, Þingvellir",
		"fðxÞdx, gðyÞdy, hðzÞdz":                           "fðxÞdx, gðyÞdy, hðzÞdz",
		"BAÞARI ÇALIÞMASI KARÞILIK":                        "BAÞARI ÇALIÞMASI KARÞILIK",
		"Straße aÞb":                                       "Straße aÞb",
		"ﬁnd eﬀort eﬃcient ﬂow":                            "find effort efficient flow",
	} {
		if got := plainLetters(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// The built-in reader decodes the fonts of each page and finds the gaps between
// words that are only moves of the pen.
func TestNativePDFWithoutPdftotext(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	widths := strings.Repeat("500 ", 224)
	turkish := "<< /Type /Font /Subtype /TrueType /BaseFont /Arial /FirstChar 32 /LastChar 255 /Widths [" + widths + "] " +
		"/Encoding << /BaseEncoding /WinAnsiEncoding /Differences [221 /Idotaccent /Scedilla 240 /gbreve 253 /dotlessi /scedilla] >> >>"
	plain := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /FirstChar 32 /LastChar 255 /Widths [" + widths + "] /Encoding /WinAnsiEncoding >>"
	for _, tc := range []struct{ name, font, content, want string }{
		{"Turkish letters", turkish, "BT /F1 12 Tf 72 700 Td (\\335zmir y\\375ll\\375k a\\360\\375r) Tj ET", "İzmir yıllık ağır"},
		{"gaps in an array", plain, "BT /F1 10 Tf 72 700 Td [(T)80(wo)-250(w)20(ords)] TJ ET", "Two words"},
		{"a move after a word", plain, "BT /F1 10 Tf 72 700 Td (two) Tj 17.5 0 Td (words) Tj ET", "two words"},
		{"a move inside a word", plain, "BT /F1 10 Tf 72 700 Td (wo) Tj 10 0 Td (rds) Tj ET", "words"},
		{"a scaled matrix", plain, "BT /F1 1 Tf 10 0 0 10 72 700 Tm (wo) Tj 10 0 0 10 82 700 Tm (rds) Tj 10 0 0 10 100 700 Tm (go) Tj ET", "words go"},
		{"lines", plain, "BT /F1 10 Tf 12 TL 72 700 Td (one) Tj T* (two) Tj (three) ' 0 -12 Td (four) Tj ET", "one\ntwo\nthree\nfour"},
		{"text before an error", plain, "BT /F1 10 Tf 72 700 Td (kept) Tj ET end", "kept"},
	} {
		pdf := filepath.Join(t.TempDir(), "a.pdf")
		if err := os.WriteFile(pdf, pdfOf(tc.font, tc.content, "BT /F1 10 Tf 72 700 Td (Next page) Tj ET"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := NewNativeExtractor().Extract(pdf)
		if want := "# a.pdf\n\n## Page 1\n\n" + tc.want + "\n\n## Page 2\n\nNext page\n\n"; err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, want)
		}
	}
}

// pdftotext goes first, and an empty page keeps its number.
func TestNativePDFPrefersPdftotext(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake pdftotext is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte("#!/bin/sh\nprintf 'The first page, read by poppler.\\f\\fThe third page of the file.\\f'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	pdf := filepath.Join(dir, "a.pdf")
	if err := os.WriteFile(pdf, minimalPDF("text of the built-in reader"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := NewNativeExtractor().Extract(pdf)
	if want := "# a.pdf\n\n## Page 1\n\nThe first page, read by poppler.\n\n## Page 3\n\nThe third page of the file.\n\n"; err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
}
