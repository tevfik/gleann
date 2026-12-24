package server

import (
	"net/http"
	"sync"
)

type LogBuffer struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func NewLogBuffer(max int) *LogBuffer {
	return &LogBuffer{max: max, lines: make([]string, 0, max)}
}

func (b *LogBuffer) Write(p []byte) (n int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, string(p))
	if len(b.lines) > b.max {
		b.lines = b.lines[len(b.lines)-b.max:]
	}
	return len(p), nil
}

func (b *LogBuffer) GetLogs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	res := make([]string, len(b.lines))
	copy(res, b.lines)
	return res
}

func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	if clientRestricted(r) {
		// The lines name the indexes and paths of every client.
		writeError(w, http.StatusForbidden, "access denied: the server log is not available to a client that is restricted to some indexes")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.logBuffer.GetLogs()})
}
