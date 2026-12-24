package mcp

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/memory"
)

// tenantServer serves /mcp with the indexes mine, secret (another group),
// private (not for MCP) and corrupt (metadata that cannot be read), and one
// memory block per scope with the content "fact <scope>".
func tenantServer(t *testing.T) (*Server, string) {
	t.Helper()
	t.Setenv("GLEANN_MEMORY_DIR", t.TempDir())
	t.Setenv("GLEANN_TAGS", "")
	t.Setenv("GLEANN_INDEX", "")
	srv := parityTestServer(t)
	dir := srv.config.IndexDir
	writeTestMeta(t, dir, "mine", true, []string{"team"})
	writeTestMeta(t, dir, "secret", true, []string{"other"})
	writeTestMeta(t, dir, "private", false, []string{"team"})
	if err := os.MkdirAll(filepath.Join(dir, "corrupt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "corrupt", "corrupt.meta.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr, err := srv.getBlockManager()
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"", "mine", "project:mine", "secret", "project:secret"} {
		if _, err := mgr.RememberBlock(&memory.Block{Tier: memory.TierLong, Scope: scope, Content: "fact " + scope + "."}); err != nil {
			t.Fatal(err)
		}
	}
	ts := httptest.NewServer(srv.HTTPHandler())
	t.Cleanup(ts.Close)
	return srv, ts.URL + "/mcp"
}

// rpc posts one stateless request and returns the raw answer.
func rpc(t *testing.T, url, method, name string, params map[string]any, headers map[string]string) string {
	t.Helper()
	params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": "2026-07-28", "io.modelcontextprotocol/clientCapabilities": map[string]any{}}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	h := modernHeaders(method, name)
	for k, v := range headers {
		h[k] = v
	}
	_, out := mustPostMCP(t, url, string(body), h)
	return out
}

func callHTTP(t *testing.T, url, tool string, args map[string]any, headers map[string]string) string {
	t.Helper()
	return rpc(t, url, "tools/call", tool, map[string]any{"name": tool, "arguments": args}, headers)
}

// indexTools returns every tool that takes one index, with arguments that
// satisfy its schema.
func indexTools(srv *Server) map[string]map[string]any {
	out := map[string]map[string]any{}
	for name, st := range srv.mcpServer.ListTools() {
		schema := st.Tool.InputSchema
		if schema.Properties["index"] == nil {
			continue
		}
		args := map[string]any{}
		for _, req := range schema.Required {
			p, _ := schema.Properties[req].(map[string]any)
			switch p["type"] {
			case "number", "integer":
				args[req] = 1
			case "array":
				args[req] = []any{"x"}
			case "object":
				args[req] = map[string]any{}
			case "boolean":
				args[req] = true
			default:
				args[req] = "x"
			}
		}
		out[name] = args
	}
	return out
}

func with(args map[string]any, k string, v any) map[string]any {
	out := map[string]any{k: v}
	for key, val := range args {
		if key != k {
			out[key] = val
		}
	}
	return out
}

func TestPinnedClientReachesOneIndex(t *testing.T) {
	srv, url := tenantServer(t)
	pin := map[string]string{"X-Gleann-Target": "mine"}
	tools := indexTools(srv)
	if len(tools) < 15 {
		t.Fatalf("only %d tools take an index", len(tools))
	}
	tools["gleann_index_file"]["path"] = "x.md"
	for name, args := range tools {
		if out := callHTTP(t, url, name, with(args, "index", "secret"), pin); !strings.Contains(out, "access denied") {
			t.Errorf("%s answers for another index: %s", name, out)
		}
	}
	for _, h := range []map[string]string{{"X-Gleann-Index": "mine"}, {"X-Gleann-Target": "mine", "X-Gleann-Index": "secret"}} {
		if out := callHTTP(t, url, "gleann_passages", map[string]any{"index": "secret"}, h); !strings.Contains(out, "access denied") {
			t.Errorf("%v: %s", h, out)
		}
	}
	for tool, args := range map[string]map[string]any{
		"gleann_list": {}, "gleann_storage": {}, "gleann_doc_info": {},
		"gleann_search": {"query": "x", "index": "@all"}, "gleann_search_multi": {"query": "x"},
	} {
		if out := callHTTP(t, url, tool, args, pin); strings.Contains(out, "secret") {
			t.Errorf("%s names another index: %s", tool, out)
		}
	}
	if out := callHTTP(t, url, "gleann_list", map[string]any{}, pin); !strings.Contains(out, "mine") {
		t.Errorf("gleann_list hides the client's own index: %s", out)
	}
	if out := rpc(t, url, "resources/list", "", map[string]any{}, pin); strings.Contains(out, "secret") {
		t.Errorf("resources/list: %s", out)
	}
	uri := "gleann://secret/a.txt"
	if out := rpc(t, url, "resources/read", uri, map[string]any{"uri": uri}, pin); !strings.Contains(out, "access denied") {
		t.Errorf("resources/read: %s", out)
	}
	out := rpc(t, url, "prompts/get", "gleann-deep-refactor", map[string]any{"name": "gleann-deep-refactor", "arguments": map[string]string{"component": "x", "index": "secret"}}, pin)
	if !strings.Contains(out, "access denied") {
		t.Errorf("prompts/get: %s", out)
	}
}

// Under GLEANN_TAGS every index the client may not use is refused in the same
// words, whether it exists or not.
func TestTagRefusalsLookAlike(t *testing.T) {
	srv, url := tenantServer(t)
	srv.syncRunner = nil
	t.Setenv("GLEANN_TAGS", "team")
	for name, args := range indexTools(srv) {
		if slices.Contains([]string{"gleann_sync", "gleann_index_file", "gleann_index_upload"}, name) {
			continue // these may create an index that does not exist
		}
		want := ""
		for _, index := range []string{"secret", "private", "corrupt", "missing"} {
			out := strings.ReplaceAll(callHTTP(t, url, name, with(args, "index", index), nil), index, "NAME")
			if want == "" {
				want = out
			}
			if !strings.Contains(out, "access denied") || out != want {
				t.Errorf("%s, index %s: %s\nwant %s", name, index, out, want)
			}
		}
	}
	if out := callHTTP(t, url, "gleann_storage", map[string]any{}, nil); !strings.Contains(out, `\"indexes\":1`) && !strings.Contains(out, `"indexes":1`) {
		t.Errorf("gleann_storage counts other indexes: %s", out)
	}
}

func TestMemoryToolsStayInScope(t *testing.T) {
	facts := func(out string) []string {
		var got []string
		for _, scope := range []string{"", "mine", "project:mine", "secret", "project:secret"} {
			if strings.Contains(out, "fact "+scope+".") {
				got = append(got, scope)
			}
		}
		return got
	}
	reads := map[string]map[string]any{"memory_list": {}, "memory_search": {"query": "fact"}, "memory_context": {}}

	t.Run("pin", func(t *testing.T) {
		srv, url := tenantServer(t)
		pin := map[string]string{"X-Gleann-Target": "mine"}
		for tool, args := range reads {
			if got := facts(callHTTP(t, url, tool, args, pin)); slices.Contains(got, "secret") || slices.Contains(got, "project:secret") || !slices.Contains(got, "mine") {
				t.Errorf("%s shows %q", tool, got)
			}
			for _, scope := range []string{"secret", "all", "*"} {
				if out := callHTTP(t, url, tool, with(args, "scope", scope), pin); !strings.Contains(out, "access denied") {
					t.Errorf("%s scope %s: %s", tool, scope, out)
				}
			}
		}
		for _, scope := range []string{"secret", "global"} {
			for tool, args := range map[string]map[string]any{"memory_remember": {"content": "new"}, "memory_failure_add": {"command": "c", "error": "e"}} {
				if out := callHTTP(t, url, tool, with(args, "scope", scope), pin); !strings.Contains(out, "access denied") {
					t.Errorf("%s scope %s: %s", tool, scope, out)
				}
			}
		}
		callHTTP(t, url, "memory_forget", map[string]any{"id_or_query": "fact", "all": true}, pin)
		mgr, err := srv.getBlockManager()
		if err != nil {
			t.Fatal(err)
		}
		left, err := mgr.List("")
		if err != nil {
			t.Fatal(err)
		}
		var scopes []string
		for _, b := range left {
			scopes = append(scopes, b.Scope)
		}
		slices.Sort(scopes)
		if want := []string{"", "project:secret", "secret"}; !slices.Equal(scopes, want) {
			t.Errorf("after memory_forget the scopes %q are left, want %q", scopes, want)
		}
		if out := callHTTP(t, url, "gleann_session_start", map[string]any{"name": "secret"}, pin); !strings.Contains(out, "access denied") {
			t.Errorf("gleann_session_start: %s", out)
		}
	})
	t.Run("tags", func(t *testing.T) {
		_, url := tenantServer(t)
		t.Setenv("GLEANN_TAGS", "team")
		for tool, args := range reads {
			if got, want := facts(callHTTP(t, url, tool, with(args, "scope", "all"), nil)), []string{"", "mine", "project:mine"}; !slices.Equal(got, want) {
				t.Errorf("%s shows %q, want %q", tool, got, want)
			}
		}
		if out := callHTTP(t, url, "memory_remember", map[string]any{"content": "new", "scope": "secret"}, nil); !strings.Contains(out, "access denied") {
			t.Errorf("memory_remember: %s", out)
		}
	})
	t.Run("unrestricted", func(t *testing.T) {
		_, url := tenantServer(t)
		for tool, args := range reads {
			if got := facts(callHTTP(t, url, tool, with(args, "scope", "all"), nil)); len(got) != 5 {
				t.Errorf("%s shows %q, want every scope", tool, got)
			}
		}
		if out := callHTTP(t, url, "memory_forget", map[string]any{"id_or_query": "fact", "all": true}, nil); !strings.Contains(out, "Forgot 5") {
			t.Errorf("memory_forget: %s", out)
		}
	})
}

// Without tags and pin every index can be used, and a missing one is reported
// as missing.
func TestUnrestrictedClientSeesEveryIndex(t *testing.T) {
	_, url := tenantServer(t)
	if out := callHTTP(t, url, "gleann_list", map[string]any{}, nil); !strings.Contains(out, "mine") || !strings.Contains(out, "secret") {
		t.Errorf("gleann_list: %s", out)
	}
	if out := callHTTP(t, url, "gleann_passages", map[string]any{"index": "missing"}, nil); !strings.Contains(out, "not found") {
		t.Errorf("missing index: %s", out)
	}
	if out := callHTTP(t, url, "gleann_storage", map[string]any{}, nil); !strings.Contains(out, "data_dir") || strings.Contains(out, `"indexes":1,`) {
		t.Errorf("gleann_storage: %s", out)
	}
}
