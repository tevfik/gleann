package mcp

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Stdout carries the protocol and nothing else while the stdio server runs:
// what other code prints there meanwhile goes to stderr.
func TestRunKeepsStdoutForTheProtocol(t *testing.T) {
	s := NewServer(Config{IndexDir: t.TempDir()})
	t.Cleanup(s.Close)
	pipe := func() (*os.File, *os.File) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { r.Close(); w.Close() })
		return r, w
	}
	inR, inW := pipe()
	outR, outW := pipe()
	errR, errW := pipe()
	stdin, stdout, stderr := os.Stdin, os.Stdout, os.Stderr
	restore := func() { os.Stdin, os.Stdout, os.Stderr = stdin, stdout, stderr }
	t.Cleanup(restore)
	os.Stdin, os.Stdout, os.Stderr = inR, outW, errW

	s.syncRunner = func(context.Context, SyncOptions) (string, error) {
		fmt.Println("a stray line")
		return "done", nil
	}
	fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gleann_sync","arguments":{"index":"stray"}}}
`)
	inW.Close()
	s.Run()
	restored := os.Stdout == outW
	restore()
	outW.Close()
	errW.Close()
	out, _ := io.ReadAll(outR)
	logged, _ := io.ReadAll(errR)
	if !restored {
		t.Error("Run did not give stdout back")
	}
	if !strings.Contains(string(out), `"id":2`) {
		t.Errorf("no answer to the call: %q", out)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !strings.HasPrefix(line, "{") {
			t.Errorf("stdout has a line outside the protocol: %q", line)
		}
	}
	if !strings.Contains(string(logged), "a stray line") {
		t.Errorf("the stray line is not on stderr: %q", logged)
	}
}

func TestIndexBusyError_NamesAreNotReasons(t *testing.T) {
	s := NewServer(Config{IndexDir: t.TempDir() + "/blocks"})
	t.Cleanup(s.Close)
	missing := textOf(s.indexBusyError("clock", fmt.Errorf("index %q not found: %w", "clock", gleann.ErrIndexNotFound)))
	if !strings.HasPrefix(missing, `index "clock" not found (`) || strings.Contains(missing, "being built") {
		t.Errorf("missing index = %q", missing)
	}
	broken := textOf(s.indexBusyError("clock", fmt.Errorf("%s/clock/db: bad header of index %q", s.config.IndexDir, "clock")))
	if !strings.HasPrefix(broken, `Error loading index "clock"`) {
		t.Errorf("damaged index = %q", broken)
	}
}

// Desktop clients start the server in the home directory; a sync without
// docs_dir must not index all of it.
func TestSyncAsksAboutAMistypedIndexName(t *testing.T) {
	t.Setenv("GLEANN_INDEX", "")
	t.Setenv("GLEANN_ALLOWED_ROOTS", os.TempDir())
	s, src := serverWithSource(t)
	runs := 0
	s.syncRunner = func(context.Context, SyncOptions) (string, error) { runs++; return "", nil }
	call := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		req := mcp.CallToolRequest{}
		req.Params.Arguments = args
		res, err := s.handleSync(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	s.workspaceRoot = t.TempDir()
	if res := call(map[string]any{"index": "scr"}); !res.IsError || !strings.Contains(textOf(res), `did you mean "src"`) || runs != 0 {
		t.Errorf("nearly the name of an index: %q, %d runs", textOf(res), runs)
	}
	if res := call(map[string]any{"index": "scr", "docs_dir": s.workspaceRoot}); res.IsError || runs != 1 {
		t.Errorf("with docs_dir the index is built: %q, %d runs", textOf(res), runs)
	}
	if res := call(map[string]any{"index": "something-else"}); res.IsError || runs != 2 {
		t.Errorf("a new name in a new workspace: %q, %d runs", textOf(res), runs)
	}
	s.workspaceRoot = src
	if res := call(map[string]any{"index": "something-else"}); !res.IsError || !strings.Contains(textOf(res), `did you mean "src"`) || runs != 2 {
		t.Errorf("another name in an indexed workspace: %q, %d runs", textOf(res), runs)
	}
}

func TestSyncDoesNotIndexTheHomeDirectoryByItself(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	s := NewServer(Config{IndexDir: t.TempDir()})
	t.Cleanup(s.Close)
	runs := 0
	s.syncRunner = func(context.Context, SyncOptions) (string, error) { runs++; return "", nil }
	s.workspaceRoot = home
	call := func(args map[string]any) *mcp.CallToolResult {
		t.Helper()
		req := mcp.CallToolRequest{}
		req.Params.Arguments = args
		res, err := s.handleSync(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := call(map[string]any{"index": "all"}); !res.IsError || !strings.Contains(textOf(res), "docs_dir") || runs != 0 {
		t.Errorf("sync in the home directory: %q, %d runs", textOf(res), runs)
	}
	if res := call(map[string]any{"index": "all", "docs_dir": home}); res.IsError || runs != 1 {
		t.Errorf("sync of the home directory on request: %q, %d runs", textOf(res), runs)
	}
}
