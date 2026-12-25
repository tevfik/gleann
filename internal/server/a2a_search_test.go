package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
)

// Without an index the passages of all indexes count: "idx" comes first by
// name and has more than enough hits of its own. A damaged index is no reason
// to answer nothing.
func TestA2A_NoIndexUsesAllOfThem(t *testing.T) {
	s, h, rec := newAskServer(t)
	w := postObj(h, "/api/indexes/zoo/build", map[string]any{"texts": []string{"the quetzal eats alpha avocados"}})
	if w.Code != http.StatusOK {
		t.Fatalf("build: %d %s", w.Code, w.Body.String())
	}
	broken := filepath.Join(s.config.IndexDir, "broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "broken.meta.json"), []byte(`{"name":"broken","backend":"hnsw"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := s.a2aSearchHandler(a2a.SkillContext{Query: "what does the quetzal eat"})
	if err != nil || !strings.HasPrefix(out, "[zoo] ") {
		t.Errorf("search: err=%v %q", err, out)
	}
	if _, err = s.a2aAskHandler(a2a.SkillContext{Query: "what does the quetzal eat"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(rec.last(t)); !strings.Contains(string(b), "avocados") {
		t.Errorf("the passage did not reach the model: %.600s", b)
	}
}
