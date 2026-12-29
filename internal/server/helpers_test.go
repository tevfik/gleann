package server

import (
	"net/http"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/retrieval"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

func withMiddleware(next http.Handler) http.Handler {
	return withMiddlewareFor(nil, next)
}

// timeoutMiddleware wraps next with a per-request context deadline.
// SSE streaming endpoints (/ask?stream=true) are excluded — their read
// loop is controlled by the client disconnect signal instead.
func timeoutMiddleware(next http.Handler) http.Handler {
	return timeoutMiddlewareFor(nil)(next)
}

func proxyHitsToRetrieval(hits []proxyHit) []retrieval.Hit {
	out := make([]retrieval.Hit, len(hits))
	for i, h := range hits {
		out[i] = retrieval.Hit{Index: h.index, Result: h.result}
	}
	return out
}

func retrievalHitsToProxy(hits []retrieval.Hit) []proxyHit {
	out := make([]proxyHit, len(hits))
	for i, h := range hits {
		out[i] = proxyHit{index: h.Index, result: h.Result}
	}
	return out
}

// selectProxyHits is kept for the server tests; it delegates to the shared
// retrieval selection used by both the proxy and MCP.
func selectProxyHits(ranked []proxyHit, k, maxChars int, cover *coverConfig, alpha float32) []proxyHit {
	return retrievalHitsToProxy(retrieval.SelectHits(proxyHitsToRetrieval(ranked), k, maxChars, cover, alpha))
}

// proxyHit is one search result with the index it came from (kept for
// server tests; the shared type is retrieval.Hit).
type proxyHit struct {
	index  string
	result gleann.SearchResult
}

// rankProxyHits delegates to the shared multi-index ranking.
func rankProxyHits(perIndex map[string][]gleann.SearchResult, names []string, alpha float32) []proxyHit {
	return retrievalHitsToProxy(retrieval.RankHits("", perIndex, names, alpha))
}

func (p *graphDBPool) get(name string) (graphDBHandle, error) {
	h, release, err := p.borrow(name)
	if release != nil {
		release()
	}
	return h, err
}

// ── parseTier ─────────────────────────────────────────────────

func TestParseTier(t *testing.T) {
	tests := []struct {
		in   string
		want memory.Tier
	}{
		{"short", memory.TierShort},
		{"SHORT", memory.TierShort},
		{"medium", memory.TierMedium},
		{"Medium", memory.TierMedium},
		{"long", memory.TierLong},
		{"LONG", memory.TierLong},
		{"", memory.TierShort},
		{"unknown", ""}, // an error
	}
	for _, tt := range tests {
		got, err := parseTier(tt.in)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("parseTier(%q) = %v, want %v (err %v)", tt.in, got, tt.want, err)
		}
	}
}

// ── truncate ──────────────────────────────────────────────────

func TestTruncate(t *testing.T) {
	if truncate("hello", 10) != "hello" {
		t.Fatal("short string should not be truncated")
	}
	if truncate("hello world", 5) != "hello..." {
		t.Fatalf("got %q", truncate("hello world", 5))
	}
	if truncate("", 5) != "" {
		t.Fatal("empty string")
	}
}

// ── layerSet ──────────────────────────────────────────────────

func TestLayerSet(t *testing.T) {
	// Default: all layers
	m := layerSet(nil)
	if !m["blocks"] || !m["graph"] || !m["vector"] {
		t.Fatal("expected all defaults")
	}

	// Custom
	m = layerSet([]string{"Blocks", "GRAPH"})
	if !m["blocks"] || !m["graph"] || m["vector"] {
		t.Fatal("unexpected layers")
	}
}

// ── containsAllTags ───────────────────────────────────────────

func TestContainsAllTags(t *testing.T) {
	if !containsAllTags([]string{"a", "b", "c"}, []string{"a", "c"}) {
		t.Fatal("should contain")
	}
	if containsAllTags([]string{"a", "b"}, []string{"a", "c"}) {
		t.Fatal("missing 'c'")
	}
	if !containsAllTags([]string{"A", "B"}, []string{"a", "b"}) {
		t.Fatal("case insensitive")
	}
	if !containsAllTags([]string{"x"}, nil) {
		t.Fatal("empty required = always match")
	}
}

// ── parseTimeOrDuration ───────────────────────────────────────

func TestParseTimeOrDuration(t *testing.T) {
	// RFC3339
	ts := parseTimeOrDuration("2024-01-15T10:00:00Z")
	if ts.Year() != 2024 || ts.Month() != 1 || ts.Day() != 15 {
		t.Fatalf("unexpected: %v", ts)
	}

	// Go duration
	before := time.Now()
	ts = parseTimeOrDuration("24h")
	// Should be approximately 24 hours ago
	diff := before.Sub(ts)
	if diff < 23*time.Hour || diff > 25*time.Hour {
		t.Fatalf("unexpected diff: %v", diff)
	}

	// Invalid
	ts = parseTimeOrDuration("not-a-time")
	if !ts.IsZero() {
		t.Fatal("expected zero time for invalid input")
	}
}

// ── parseDuration ─────────────────────────────────────────────

func TestParseDuration(t *testing.T) {
	// Standard Go duration
	d, err := parseDuration("2h")
	if err != nil || d != 2*time.Hour {
		t.Fatalf("expected 2h, got %v err=%v", d, err)
	}

	// Day shorthand
	d, err = parseDuration("7d")
	if err != nil || d != 7*24*time.Hour {
		t.Fatalf("expected 7 days, got %v err=%v", d, err)
	}

	// Week shorthand
	d, err = parseDuration("2w")
	if err != nil || d != 2*7*24*time.Hour {
		t.Fatalf("expected 2 weeks, got %v err=%v", d, err)
	}

	// Invalid
	_, err = parseDuration("xyz")
	if err == nil {
		t.Fatal("expected error")
	}
}

// ── parseIndexFromModel ───────────────────────────────────────

// ── buildRecallContext ────────────────────────────────────────

func TestBuildRecallContext_Empty(t *testing.T) {
	resp := UnifiedRecallResponse{}
	ctx := buildRecallContext(resp)
	if ctx != "<memory_context>\n</memory_context>" {
		t.Fatalf("unexpected: %q", ctx)
	}
}

func TestBuildRecallContext_WithBlocks(t *testing.T) {
	resp := UnifiedRecallResponse{
		Blocks: []RecallBlock{
			{Tier: "long", Content: "test fact", CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)},
		},
	}
	ctx := buildRecallContext(resp)
	if len(ctx) < 30 {
		t.Fatal("expected longer context")
	}
}

func TestBuildRecallContext_WithGraph(t *testing.T) {
	resp := UnifiedRecallResponse{
		Graph: &RecallGraph{
			Nodes: []RecallGraphNode{{ID: "1", Content: "A"}},
			Edges: []RecallGraphEdge{{From: "A", Relation: "CALLS", To: "B"}},
		},
	}
	ctx := buildRecallContext(resp)
	if len(ctx) < 30 {
		t.Fatal("expected longer context")
	}
}

func TestBuildRecallContext_WithVector(t *testing.T) {
	resp := UnifiedRecallResponse{
		Vector: []RecallHit{
			{Content: "doc text", Score: 0.95, Source: "test.md"},
		},
	}
	ctx := buildRecallContext(resp)
	if len(ctx) < 30 {
		t.Fatal("expected longer context")
	}
}

// ── clientIP, sanitizeIP, isPrivate ───────────────────────────

func TestClientIP_Direct(t *testing.T) {
	r := &http.Request{
		RemoteAddr: "203.0.113.50:12345",
	}
	ip := clientIP(r, nil)
	if ip != "203.0.113.50" {
		t.Fatalf("expected 203.0.113.50, got %q", ip)
	}
}

func TestClientIP_Loopback_XFF(t *testing.T) {
	r := &http.Request{
		RemoteAddr: "127.0.0.1:12345",
		Header:     http.Header{"X-Forwarded-For": {"1.2.3.4, 5.6.7.8"}},
	}
	ip := clientIP(r, nil)
	if ip != "5.6.7.8" {
		t.Fatalf("expected 5.6.7.8 (rightmost non-private), got %q", ip)
	}
}

func TestClientIP_Loopback_XRealIP(t *testing.T) {
	r := &http.Request{
		RemoteAddr: "127.0.0.1:12345",
		Header:     make(http.Header),
	}
	r.Header.Set("X-Real-IP", "9.8.7.6")
	ip := clientIP(r, nil)
	if ip != "9.8.7.6" {
		t.Fatalf("expected 9.8.7.6, got %q", ip)
	}
}

func TestClientIP_BadRemoteAddr(t *testing.T) {
	r := &http.Request{
		RemoteAddr: "not-valid",
	}
	ip := clientIP(r, nil)
	if ip != "not-valid" {
		t.Fatalf("expected raw RemoteAddr, got %q", ip)
	}
}

// ── envSeconds ────────────────────────────────────────────────

func TestEnvSeconds(t *testing.T) {
	// Not set
	if envSeconds("GLEANN_TEST_NONEXISTENT_ENV_VAR") != 0 {
		t.Fatal("expected 0 for unset env")
	}

	// Set
	t.Setenv("GLEANN_TEST_TIMEOUT_COV", "45")
	if envSeconds("GLEANN_TEST_TIMEOUT_COV") != 45 {
		t.Fatal("expected 45")
	}

	// Invalid
	t.Setenv("GLEANN_TEST_TIMEOUT_COV", "notanumber")
	if envSeconds("GLEANN_TEST_TIMEOUT_COV") != 0 {
		t.Fatal("expected 0 for invalid")
	}

	// Negative
	t.Setenv("GLEANN_TEST_TIMEOUT_COV", "-5")
	if envSeconds("GLEANN_TEST_TIMEOUT_COV") != 0 {
		t.Fatal("expected 0 for negative")
	}
}

// ── pickTimeout ───────────────────────────────────────────────

// ── openapi helpers ───────────────────────────────────────────

func TestParamName(t *testing.T) {
	m := paramName()
	if m["name"] != "name" {
		t.Fatal("expected name field")
	}
	if m["in"] != "path" {
		t.Fatal("expected path")
	}
	schema, ok := m["schema"].(map[string]any)
	if !ok || schema["type"] != "string" {
		t.Fatal("expected string type in schema")
	}
}
