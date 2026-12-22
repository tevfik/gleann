package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

func TestUnifiedMemoryTargetIsolation(t *testing.T) {
	s := newUnifiedTestServer(t)

	mgr, err := s.blockManager()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddScopedNote("project:repo-a", memory.TierLong, "a", "sharedtoken repo-a secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.AddScopedNote("project:repo-b", memory.TierLong, "b", "sharedtoken repo-b secret"); err != nil {
		t.Fatal(err)
	}

	// 1. recall with index=repo-a and scope=repo-b must be rejected (403).
	for _, scope := range []string{"repo-b", "project:repo-b", "all", "*"} {
		body, _ := json.Marshal(map[string]any{
			"query":  "sharedtoken",
			"index":  "repo-a",
			"scope":  scope,
			"layers": []string{"blocks"},
		})
		req := httptest.NewRequest(http.MethodPost, "/api/memory/recall", bytes.NewReader(body))
		req.Header.Set("X-Gleann-Target", "repo-a")
		w := httptest.NewRecorder()
		s.handleUnifiedRecall(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("recall scope=%q status=%d, want 403; body=%s", scope, w.Code, w.Body.String())
		}
	}

	// 2. recall with index=repo-a and empty scope must ONLY return project:repo-a blocks.
	body, _ := json.Marshal(map[string]any{
		"query":  "sharedtoken",
		"index":  "repo-a",
		"layers": []string{"blocks"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/memory/recall", bytes.NewReader(body))
	req.Header.Set("X-Gleann-Target", "repo-a")
	w := httptest.NewRecorder()
	s.handleUnifiedRecall(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("recall empty scope status=%d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp UnifiedRecallResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Blocks) != 1 || resp.Blocks[0].Scope != "project:repo-a" {
		t.Fatalf("expected only project:repo-a block, got: %+v", resp.Blocks)
	}

	// 3. ingest with relationship targeting repo-b while pinned to repo-a must be rejected (403).
	ingestBody, _ := json.Marshal(map[string]any{
		"facts": []map[string]any{{"content": "should not be written"}},
		"relationships": []map[string]any{
			{"from": "a", "to": "b", "relation": "CALLS", "index": "repo-b"},
		},
	})
	ireq := httptest.NewRequest(http.MethodPost, "/api/memory/ingest", bytes.NewReader(ingestBody))
	ireq.Header.Set("X-Gleann-Target", "repo-a")
	iw := httptest.NewRecorder()
	s.handleUnifiedIngest(iw, ireq)
	if iw.Code != http.StatusForbidden {
		t.Fatalf("ingest cross-target relationship status=%d, want 403; body=%s", iw.Code, iw.Body.String())
	}

	// Confirm the fact was not written before rejection.
	found, _ := mgr.Search("should not be written")
	if len(found) != 0 {
		t.Fatalf("expected 0 written facts after 403, got %d", len(found))
	}

	// Keep unused import check satisfied.
	_ = gleann.Config{}
}
