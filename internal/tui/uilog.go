package tui

import (
	"io"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
)

// uiLog holds what the program logs while a full-screen UI is shown. Written to
// the terminal, such a line lands in the middle of the screen and stays there.
type uiLog struct {
	mu    sync.Mutex
	lines []string
}

// maxUILogLines bounds the lines kept until the UI ends or shows them.
const maxUILogLines = 100

// Write takes one log message, as package log hands it over.
func (l *uiLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	line := strings.TrimSpace(string(p))
	if line != "" && len(l.lines) < maxUILogLines && !slices.Contains(l.lines, line) {
		l.lines = append(l.lines, line)
	}
	return len(p), nil
}

// take returns the lines held and forgets them.
func (l *uiLog) take() []string {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	lines := l.lines
	l.lines = nil
	return lines
}

// holdLog sends the log to the returned uiLog until release is called, which
// prints what nobody took. A log that goes elsewhere than the terminal stays.
func holdLog() (held *uiLog, release func()) {
	old, flags := log.Writer(), log.Flags()
	if old != io.Writer(os.Stderr) {
		return nil, func() {}
	}
	held = &uiLog{}
	log.SetOutput(held)
	log.SetFlags(0) // the time would make every line different
	return held, func() {
		log.SetOutput(old)
		log.SetFlags(flags)
		for _, line := range held.take() {
			log.Print(line)
		}
	}
}
