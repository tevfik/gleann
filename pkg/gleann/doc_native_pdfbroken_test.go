package gleann

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// brokenPDF is a PDF of one page with the content and further objects from number 5 on.
func brokenPDF(kids, content string, more ...string) []byte {
	objects := append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Count 1 /Kids [" + kids + "] >>",
		"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /MediaBox [0 0 200 200] >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
	}, more...)
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	at := make([]int, len(objects))
	for i, o := range objects {
		at[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.Bytes()
}

// A damaged or malicious PDF costs its own text, not the process: the reader neither
// runs for ever, nor fills the memory, nor ends the program with a full stack.
func TestBrokenPDFsEnd(t *testing.T) {
	for name, data := range map[string][]byte{
		"a hex string without an end": brokenPDF("3 0 R", "BT <48656c6c6f"),
		"an array without an end":     brokenPDF("3 0 R", "BT [(a) 1 (b)"),
		"a dictionary without an end": brokenPDF("3 0 R", "BT << /A 1"),
		"arrays in arrays":            brokenPDF("3 0 R", strings.Repeat("[", 5_000_000)),
		"pages in a circle":           brokenPDF("2 0 R", "BT ET"),
		"a parent in a circle":        brokenPDF("5 0 R", "BT ET", "<< /Type /Page /Parent 5 0 R /Contents 4 0 R >>"),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.pdf")
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = extractPDFPureGo(path)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("reading it does not end")
			}
		})
	}
}
