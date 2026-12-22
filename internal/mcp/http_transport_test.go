package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/mark3labs/mcp-go/mcp"
)

// Tests of the Streamable HTTP handler as a host mounts it, for both protocol
// eras: with sessions (up to 2025-11-25) and without (2026-07-28).

const modernMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

func httpTransportServer(t *testing.T) (*Server, string) {
	t.Helper()
	srv := parityTestServer(t)
	ts := httptest.NewServer(srv.HTTPHandler())
	t.Cleanup(ts.Close)
	return srv, ts.URL + "/mcp"
}

func postMCP(t *testing.T, ctx context.Context, url, body string, headers map[string]string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	return http.DefaultClient.Do(req)
}

func mustPostMCP(t *testing.T, url, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	resp, err := postMCP(t, context.Background(), url, body, headers)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

func modernHeaders(method, name string) map[string]string {
	h := map[string]string{"Mcp-Protocol-Version": "2026-07-28", "Mcp-Method": method}
	if name != "" {
		h["Mcp-Name"] = name
	}
	return h
}

func legacySession(t *testing.T, url, version string) map[string]string {
	t.Helper()
	resp, body := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+version+
		`","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, nil)
	sid := resp.Header.Get("Mcp-Session-Id")
	if resp.StatusCode != http.StatusOK || sid == "" || !strings.Contains(body, `"protocolVersion":"`+version+`"`) {
		t.Fatalf("initialize %s: status %d, session %q: %s", version, resp.StatusCode, sid, body)
	}
	return map[string]string{"Mcp-Session-Id": sid, "Mcp-Protocol-Version": version}
}

func TestHTTPHandler_ProtocolVersions(t *testing.T) {
	_, url := httpTransportServer(t)
	for _, v := range []string{"2025-03-26", "2025-06-18", "2025-11-25"} {
		h := legacySession(t, url, v)
		if resp, body := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"gleann_health","arguments":{}}}`, h); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"structuredContent"`) {
			t.Errorf("%s: health = %d %s", v, resp.StatusCode, body)
		}
	}
	// initialize cannot negotiate the version without a handshake.
	if _, body := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2026-07-28","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`, nil); !strings.Contains(body, `"protocolVersion":"2025-11-25"`) {
		t.Errorf("initialize with 2026-07-28: %s", body)
	}
	resp, body := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+modernMeta+`}}`, modernHeaders("server/discover", ""))
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Mcp-Session-Id") != "" ||
		!strings.Contains(body, `"2026-07-28"`) || !strings.Contains(body, `"instructions"`) {
		t.Errorf("discover = %d %s", resp.StatusCode, body)
	}
	if resp, body := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gleann_health","arguments":{},`+modernMeta+`}}`, modernHeaders("tools/call", "gleann_health")); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"structuredContent"`) {
		t.Errorf("modern health = %d %s", resp.StatusCode, body)
	}
}

// The host's middleware owns the body limit and the Host allow-list, so the
// handler must not add mcp-go's 4 MiB limit and loopback Host check to them.
func TestHTTPHandler_LeavesLimitsToHost(t *testing.T) {
	_, url := httpTransportServer(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"gleann_health","arguments":{"junk":"` +
		strings.Repeat("a", 5<<20) + `"}}}`
	if resp, got := mustPostMCP(t, url, body, legacySession(t, url, "2025-11-25")); resp.StatusCode != http.StatusOK || !strings.Contains(got, `"structuredContent"`) {
		t.Errorf("5 MiB request = %d %.200s", resp.StatusCode, got)
	}
	h := legacySession(t, url, "2025-11-25")
	h["Host"] = "gleann.example"
	if resp, got := mustPostMCP(t, url, `{"jsonrpc":"2.0","id":2,"method":"ping"}`, h); resp.StatusCode != http.StatusOK {
		t.Errorf("request with a proxied Host = %d %s", resp.StatusCode, got)
	}
}

func TestHTTPHandler_CancellationStaysWithItsClient(t *testing.T) {
	srv, url := httpTransportServer(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	ended := make(chan error, 1)
	srv.mcpServer.AddTool(mcpsdk.NewTool("block"), func(ctx context.Context, _ mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
		case <-release:
		}
		ended <- ctx.Err()
		return mcpsdk.NewToolResultText("done"), nil
	})
	call := func(ctx context.Context, params string, h map[string]string) {
		go func() {
			resp, err := postMCP(t, ctx, url, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"block","arguments":{}`+params+`}}`, h)
			if err == nil {
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("the tool call did not start")
		}
	}
	waitEnd := func(what string, wantCancelled bool) {
		t.Helper()
		select {
		case err := <-ended:
			if (err != nil) != wantCancelled {
				t.Errorf("%s: context error = %v, want cancelled = %v", what, err, wantCancelled)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the call did not end", what)
		}
	}
	const cancel = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":3%s}}`

	// In a session, the client that owns it cancels its request.
	h := legacySession(t, url, "2025-11-25")
	call(context.Background(), "", h)
	mustPostMCP(t, url, fmt.Sprintf(cancel, ""), legacySession(t, url, "2025-11-25"))
	select {
	case <-ended:
		t.Fatal("a notification of another session cancelled the call")
	case <-time.After(200 * time.Millisecond):
	}
	mustPostMCP(t, url, fmt.Sprintf(cancel, ""), h)
	waitEnd("session", true)

	// Without sessions, no notification reaches a call of another client;
	// closing the response cancels it.
	ctx, disconnect := context.WithCancel(context.Background())
	defer disconnect()
	call(ctx, ","+modernMeta, modernHeaders("tools/call", "block"))
	for _, method := range []string{"notifications/cancelled", "subscriptions/listen"} {
		mustPostMCP(t, url, fmt.Sprintf(cancel, ","+modernMeta), modernHeaders(method, ""))
	}
	select {
	case <-ended:
		t.Fatal("a sessionless notification cancelled the call of another client")
	case <-time.After(200 * time.Millisecond):
	}
	disconnect()
	waitEnd("disconnect", true)

	call(context.Background(), ","+modernMeta, modernHeaders("tools/call", "block"))
	close(release)
	waitEnd("completed", false)
}

func TestHTTPHandler_SubscriptionStream(t *testing.T) {
	srv, url := httpTransportServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	resp, err := postMCP(t, ctx, url, `{"jsonrpc":"2.0","id":7,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},`+modernMeta+`}}`, modernHeaders("subscriptions/listen", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	next := func() string {
		for sc.Scan() {
			if data, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var m struct {
					Method string `json:"method"`
				}
				if err := json.Unmarshal([]byte(data), &m); err != nil {
					t.Fatalf("event %q: %v", data, err)
				}
				return m.Method
			}
		}
		t.Fatalf("the stream ended: %v", sc.Err())
		return ""
	}
	if got := next(); got != "notifications/subscriptions/acknowledged" {
		t.Fatalf("first event = %s", got)
	}
	srv.mcpServer.DeleteTools("gleann_health")
	if got := next(); got != "notifications/tools/list_changed" {
		t.Errorf("event after a tool change = %s", got)
	}
}
