package main

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReadPiped(t *testing.T) {
	if got := readPiped(strings.NewReader("piped text"), time.Minute); got != "piped text" {
		t.Errorf("a closed input: %q", got)
	}
	if got := readPiped(strings.NewReader(""), time.Minute); got != "" {
		t.Errorf("an empty input: %q", got)
	}

	// Data that started in time is read to its end, however long that takes.
	r, w := io.Pipe()
	go func() {
		_, _ = io.WriteString(w, "slow ")
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(w, "writer")
		_ = w.Close()
	}()
	if got := readPiped(r, 100*time.Millisecond); got != "slow writer" {
		t.Errorf("a slow writer: %q", got)
	}

	// An input that stays open and silent does not hang the command.
	silent, keep := io.Pipe()
	defer keep.Close()
	done := make(chan string, 1)
	go func() { done <- readPiped(silent, 50*time.Millisecond) }()
	select {
	case got := <-done:
		if got != "" {
			t.Errorf("a silent input: %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hangs on an open stdin")
	}
}

func TestPipedWait(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if got := pipedWait(r, false); got != 0 {
		t.Errorf("without a question: %v", got)
	}
	if got := pipedWait(r, true); got <= 0 {
		t.Errorf("with a question: %v", got)
	}
}
