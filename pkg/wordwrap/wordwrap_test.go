package wordwrap

import (
	"strings"
	"testing"
)

func TestStreamWriter_Passthrough(t *testing.T) {
	var buf strings.Builder
	w := NewStreamWriter(0, func(s string) {
		buf.WriteString(s)
	})

	w.Write("hello ")
	w.Write("world")
	w.Flush()

	if got := buf.String(); got != "hello world" {
		t.Errorf("passthrough: got %q, want %q", got, "hello world")
	}
}

func TestStreamWriter_WrapsAtWidth(t *testing.T) {
	var buf strings.Builder
	w := NewStreamWriter(10, func(s string) {
		buf.WriteString(s)
	})

	// Write tokens that should wrap at width 10.
	w.Write("hello ")
	w.Write("world ")
	w.Write("foo")
	w.Flush()

	got := buf.String()
	// Should contain a newline when column exceeds width.
	if !strings.Contains(got, "\n") {
		t.Errorf("expected wrap newline in output: %q", got)
	}
}

func TestStreamWriter_PreservesNewlines(t *testing.T) {
	var buf strings.Builder
	w := NewStreamWriter(80, func(s string) {
		buf.WriteString(s)
	})

	w.Write("line1\nline2")
	w.Flush()

	got := buf.String()
	if !strings.Contains(got, "\n") {
		t.Errorf("expected newline preserved in output: %q", got)
	}
}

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
