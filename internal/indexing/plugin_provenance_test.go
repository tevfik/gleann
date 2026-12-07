package indexing

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The chunks of a plugin-converted file record which plugin produced them, so
// gleann_doc_info can say how the text was obtained.
func TestReadDocuments_PluginChunksRecordProvenance(t *testing.T) {
	fakeDocPlugin(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("%PDF-1.4\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	items, _, err := ReadDocuments(context.Background(), dir, ReadOptions{Mode: ModeDocs})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no chunks")
	}
	for _, it := range items {
		if it.Metadata["extractor"] != "plugin" || it.Metadata["plugin"] != "fake-docs" || it.Metadata["source"] != "a.pdf" {
			t.Errorf("chunk metadata lacks plugin provenance: %v", it.Metadata)
		}
	}
}

// The incremental-sync reader (explicit file list) records the same keys.
func TestReadDocumentsForFiles_PluginChunksRecordProvenance(t *testing.T) {
	fakeDocPlugin(t)
	dir := t.TempDir()
	pdf := filepath.Join(dir, "a.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4\n%%EOF\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	items, _, _, err := readDocumentsForFiles(context.Background(), dir, []string{pdf}, ReadOptions{Mode: ModeAll}, newPrinter(nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("no chunks")
	}
	for _, it := range items {
		if it.Metadata["extractor"] != "plugin" || it.Metadata["plugin"] != "fake-docs" {
			t.Errorf("chunk metadata lacks plugin provenance: %v", it.Metadata)
		}
	}
}
