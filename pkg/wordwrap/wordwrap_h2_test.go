package wordwrap

import (
	"strings"
	"testing"
)

func TestStreamWriter_BreaksAfterSpaceReachingWidth(t *testing.T) {
	var out strings.Builder
	w := NewStreamWriter(3, func(s string) { out.WriteString(s) })
	// "ab" fills two columns; the space reaches the width and ends the line.
	w.Write("ab cd")
	w.Flush()
	if got := out.String(); got != "ab \ncd" {
		t.Fatalf("stream output = %q", got)
	}
}
