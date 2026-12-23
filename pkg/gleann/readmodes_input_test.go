package gleann

import (
	"strings"
	"testing"
)

// A mode or a range that cannot be served is an error, not another answer.
func TestReadModeInput(t *testing.T) {
	read := func(mode ReadMode, lines, query string) (string, error) {
		return ReadContentWithMode("a.txt", "one\ntwo\nthree", ReadModeOptions{Mode: ModeFor(mode, lines, query), LineRanges: lines, TaskQuery: query})
	}
	if got, err := read("", "2", ""); err != nil || got != "L2    two" {
		t.Errorf("lines without a mode = %q, %v", got, err)
	}
	if got, err := read(ReadModeAuto, "", "three"); err != nil || !strings.Contains(got, "three") {
		t.Errorf("query without a mode = %q, %v", got, err)
	}
	if got, err := read(ReadModeFull, "2", ""); err != nil || got != "one\ntwo\nthree" {
		t.Errorf("an explicit mode wins: %q, %v", got, err)
	}
	for lines, want := range map[string]string{"3:1": "selects nothing", "9:12": "the text has 3 lines", "x": "invalid line range"} {
		if got, err := read("", lines, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("lines %s = %q, %v", lines, got, err)
		}
	}
	if _, err := read("mpa", "", ""); err == nil || !strings.Contains(err.Error(), `unknown read mode "mpa" (use full, map`) {
		t.Errorf("unknown mode: %v", err)
	}
}
