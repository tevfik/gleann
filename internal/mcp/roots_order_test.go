package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/server"
)

// Antigravity's CLI sends notifications/roots/list_changed before initialize.
// gleann asked for the roots inside the notification handler and waited, on
// the loop that reads the client: the answer was never read, nor the
// initialize after it, and every `agy -p` run hung until it was killed.
func TestRootsChangedBeforeInitializeDoesNotBlock(t *testing.T) {
	srv := testServer(t)
	cin, sin := io.Pipe()   // client -> server
	sout, cout := io.Pipe() // server -> client
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go server.NewStdioServer(srv.mcpServer).Listen(ctx, cin, cout)

	// Pipes have no buffer, unlike a process's stdin and stdout: a write
	// waits for the reader, so writes must not hold up the reading below.
	var mu sync.Mutex
	send := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		sin.Write([]byte(s + "\n"))
	}
	got := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(sout)
		for sc.Scan() {
			line := sc.Text()
			got <- line
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal([]byte(line), &m) == nil && m.Method == "roots/list" {
				go send(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":{"roots":[]}}`)
			}
		}
	}()
	// The same order as agy: the notification first, then initialize.
	send(`{"jsonrpc":"2.0","method":"notifications/roots/list_changed","params":{}}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"roots":{"listChanged":true}},"clientInfo":{"name":"t","version":"1"}}}`)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case line := <-got:
			if strings.Contains(line, `"id":2`) && strings.Contains(line, `"result"`) {
				return
			}
		case <-deadline:
			t.Fatal("no answer to initialize after roots/list_changed: the server's read loop is blocked")
		}
	}
}
