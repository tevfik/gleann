package gleann

import "testing"

func TestRAGConfigEnrichDocContextApply(t *testing.T) {
	cfg := DefaultRAGConfig()
	if cfg.Ingestion.EnrichDocContext {
		t.Fatal("default EnrichDocContext must be false")
	}
	cfg.Ingestion.EnrichDocContext = true
	var rt Config
	cfg.ApplyTo(&rt)
	if !rt.ChunkConfig.EnrichDocContext {
		t.Fatal("ApplyTo did not project EnrichDocContext=true onto ChunkConfig")
	}
}
