package indexing

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadDocuments_EnrichDocContextFlow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "acme_2023_10k.md")
	content := "# Item 7\n\n## Results of Operations\n\nRevenue Summary\n(in millions)\n\n| Metric | FY2023 |\n| --- | --- |\n| Revenue | 950 |\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	// Default off: parity
	baseItems, _, err := ReadDocuments(context.Background(), dir, ReadOptions{ChunkSize: 256, ChunkOverlap: 16, NoPlugins: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(baseItems) == 0 {
		t.Fatal("expected base items")
	}
	for _, it := range baseItems {
		if strings.Contains(it.Text, "[Doc:") || strings.Contains(it.Text, "[Table:") {
			t.Errorf("default EnrichDocContext=false injected prefix: %q", it.Text)
		}
	}

	// Enabled: doc title and table units injected
	enrichedItems, _, err := ReadDocuments(context.Background(), dir, ReadOptions{ChunkSize: 256, ChunkOverlap: 16, NoPlugins: true, EnrichDocContext: true})
	if err != nil {
		t.Fatal(err)
	}
	foundDoc := false
	foundTable := false
	for _, it := range enrichedItems {
		if strings.Contains(it.Text, "[Doc: acme 2023 10k]") {
			foundDoc = true
		}
		if strings.Contains(it.Text, "[Table:") && strings.Contains(it.Text, "in millions") {
			foundTable = true
		}
	}
	if !foundDoc {
		t.Errorf("expected [Doc: acme 2023 10k] in enriched items: %+v", enrichedItems)
	}
	if !foundTable {
		t.Errorf("expected [Table: ... in millions] in enriched items: %+v", enrichedItems)
	}
}
