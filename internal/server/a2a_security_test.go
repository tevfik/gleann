package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/internal/auth"
)

func TestA2AMemory_ReadQuestionDoesNotTriggerWrite(t *testing.T) {
	s := newA2AServerWithMem(t)
	h, _, q := a2aScopeFixture(t, s)
	md := map[string]any{"skill": "memory-management"}

	resp := sendA2A(t, h, q, []a2a.Part{{Text: "what do you remember about deployments?"}}, md)
	state, msg := a2aTaskOutcome(resp)
	if state != a2a.TaskStateCompleted {
		t.Fatalf("read question containing 'remember' failed: state=%s msg=%q", state, msg)
	}
	// Verify no memory was created.
	blocks, err := s.blockMem.Search("deployments")
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 0 {
		t.Fatalf("read question wrote memory: %+v", blocks)
	}
}

func TestA2A_ClientTargetEnforced(t *testing.T) {
	s := newA2AServerWithMem(t)
	h, admin, _ := a2aScopeFixture(t, s)

	body, _ := json.Marshal(a2a.SendMessageRequest{
		Message:  a2a.Message{MessageID: "m1", Role: "ROLE_USER", Parts: []a2a.Part{{Text: "hello"}}},
		Metadata: map[string]any{"skill": "semantic-search", "index": "other-tenant"},
	})
	r := httptest.NewRequest(http.MethodPost, "/a2a/v1/message:send", bytes.NewReader(body))
	r.Host = "127.0.0.1:8081"
	r.Header.Set("Authorization", "Bearer "+admin)
	r.Header.Set("X-Gleann-Target", "tenant-a")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var resp a2a.SendMessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	state, msg := a2aTaskOutcome(resp)
	if state != a2a.TaskStateFailed || !strings.Contains(msg, "restricted to") {
		t.Fatalf("expected target restriction failure, got state=%s msg=%q", state, msg)
	}
}

func TestProxyStopWithoutID_RequiresAdminWhenAuthEnabled(t *testing.T) {
	up := &idUpstream{stopStatus: []int{http.StatusOK}, stopBody: "ok"}
	s := newIDServer(t, up)

	r := httptest.NewRequest(http.MethodPost, "/stop", nil)
	r = r.WithContext(auth.WithScope(r.Context(), auth.ScopeQuery))
	w := httptest.NewRecorder()
	s.handleProxyStop(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("query token bare /stop status = %d, want 403", w.Code)
	}
	if up.stopCalls() != 0 {
		t.Fatalf("bare /stop from query token reached upstream")
	}

	rAdmin := httptest.NewRequest(http.MethodPost, "/stop", nil)
	rAdmin = rAdmin.WithContext(auth.WithScope(rAdmin.Context(), auth.ScopeAdmin))
	wAdmin := httptest.NewRecorder()
	s.handleProxyStop(wAdmin, rAdmin)
	if wAdmin.Code != http.StatusOK {
		t.Fatalf("admin bare /stop status = %d, want 200", wAdmin.Code)
	}
}

func TestProxyPassthrough_RejectsTraversalRerankHeader(t *testing.T) {
	up := &idUpstream{}
	s := newIDServer(t, up)
	for _, bad := range []string{"../secret.gguf", "/etc/passwd", "foo*bar", "a[0]b", "x\\y", "C:/models/x.gguf", "org/../x", "org//x", "org/.hidden", "~/x"} {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gleann/any","messages":[{"role":"user","content":"hi"}]}`))
		r.Header.Set("X-Gleann-Rerank", bad)
		w := httptest.NewRecorder()
		s.handleChatCompletions(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("X-Gleann-Rerank=%q: status %d, want 400 (body=%s)", bad, w.Code, w.Body.String())
		}
	}
}

func TestValidRerankHeaderModelAcceptsServerModelIDs(t *testing.T) {
	for _, ok := range []string{"bge-reranker", "BAAI/bge-reranker-v2-m3", "qllama/bge-reranker:latest", "hf.co/org/model-GGUF:Q4_K_M", "rerank-v3.5"} {
		if !validRerankHeaderModel(ok) {
			t.Errorf("validRerankHeaderModel(%q) = false, want true", ok)
		}
	}
}

func TestA2ARememberIntent(t *testing.T) {
	for q, want := range map[string]string{
		"remember: the deploy key is stored in vault": "the deploy key is stored in vault", // docs/a2a.md
		"Remember that the API uses JWT tokens":       "the API uses JWT tokens",
		"please remember X":                           "X",
		"hatırla: anahtar kasada":                     "anahtar kasada",
		"Lütfen şunu hatırla: anahtar kasada":         "anahtar kasada",
		"save the port is 8080\nand the host is a":    "the port is 8080\nand the host is a",
		"what do you remember about X?":               "",
		"do you remember X?":                          "",
		"stored procedures":                           "",
		"remember:":                                   "",
	} {
		got := ""
		if m := a2aRememberIntent.FindStringSubmatch(q); m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("%q: stored %q, want %q", q, got, want)
		}
	}
}
