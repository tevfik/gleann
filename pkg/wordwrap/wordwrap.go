// Package wordwrap provides terminal-aware word wrapping for streaming text output.
package wordwrap

// StreamWriter wraps streaming text output at the given column width.
// It buffers partial words and flushes complete wrapped lines.
type StreamWriter struct {
	width  int
	col    int
	output func(string)
}

// NewStreamWriter creates a streaming word wrapper.
// width=0 means no wrapping (passthrough).
func NewStreamWriter(width int, output func(string)) *StreamWriter {
	return &StreamWriter{
		width:  width,
		output: output,
	}
}

// Write processes a token from the LLM stream.
func (w *StreamWriter) Write(token string) {
	if w.width <= 0 {
		w.output(token)
		return
	}

	for _, ch := range token {
		if ch == '\n' {
			w.output("\n")
			w.col = 0
			continue
		}

		if ch == ' ' && w.col >= w.width {
			w.output("\n")
			w.col = 0
			continue
		}

		w.output(string(ch))
		w.col++

		if w.col >= w.width && ch == ' ' {
			w.output("\n")
			w.col = 0
		}
	}
}

// Flush outputs any remaining buffered content.
func (w *StreamWriter) Flush() {
	// Nothing to flush in current implementation — output is immediate.
}
