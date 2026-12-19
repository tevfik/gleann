package e2e

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type cliSearchHit struct {
	Text     string         `json:"text"`
	Score    float32        `json:"score"`
	Metadata map[string]any `json:"metadata"`
}

func TestE2ECLI_RetrievalQualityFlagsAndBinaryDocs(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping E2E tests in short mode")
	}

	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("determine repo root: %v", err)
	}
	binaryPath := resolveBinary(t, repoRoot)

	root := t.TempDir()
	isolated := isolatedEnv(root)
	for k, v := range isolated {
		t.Setenv(k, v)
	}
	for _, dir := range []string{isolated["GLEANN_CONFIG_DIR"], filepath.Join(isolated["HOME"], ".gleann")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(mockConfig), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Build a mixed corpus: colliding 10-K headings, multi-chunk same-section
	// markdown with table units & cross-reference ("see Note 16"), plus Go code.
	corpus := filepath.Join(root, "corpus")
	if err := os.MkdirAll(corpus, 0o755); err != nil {
		t.Fatal(err)
	}

	acmeMD := `# Item 7

## Results of Operations
` + strings.Repeat("Acme consolidated revenue expanded steadily across all regional segments during fiscal year 2023. ", 18) + `
Center needle capital expenditure reached 418 million dollars in FY2023. For debt maturity details, see Note 16.
` + strings.Repeat("Trailing operations commentary confirms disciplined margin management and cash generation. ", 18) + `

Consolidated Revenue Breakdown
(in millions)

| Segment | FY2023 | FY2022 |
| --- | --- | --- |
| Cloud | 320 | 260 |
| Core | 130 | 125 |

## Note 16 Debt Covenants
Senior notes mature in 2027 with a maximum leverage ratio of 3.5x EBITDA.
`
	betaMD := `# Item 7

## Results of Operations
Beta corporation operating expenses totaled 120 million in FY2022 with flat revenue growth.
`
	goFile := `package billing

// RevenueSummary computes consolidated capital expenditure totals for FY2023.
func RevenueSummary(a, b int) int {
	return a + b
}
`
	for name, body := range map[string]string{
		"acme_2023_10k.md": acmeMD,
		"beta_2022_10k.md": betaMD,
		"billing.go":       goFile,
	} {
		if err := os.WriteFile(filepath.Join(corpus, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	runOK := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binaryPath, args...)
		cmd.Env = childEnv(isolated)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("gleann %s failed: %v\nstdout: %s\nstderr: %s", strings.Join(args, " "), err, stdout.String(), stderr.String())
		}
		return stdout.String()
	}
	runFail := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(binaryPath, args...)
		cmd.Env = childEnv(isolated)
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected failure for gleann %s, got success:\n%s", strings.Join(args, " "), out)
		}
		return string(out)
	}
	parseHits := func(raw string) []cliSearchHit {
		t.Helper()
		var hits []cliSearchHit
		if err := json.Unmarshal([]byte(raw), &hits); err != nil {
			t.Fatalf("parse search JSON: %v\nraw: %s", err, raw)
		}
		return hits
	}

	const idx = "e2e-rq"
	runOK("index", "build", idx, "--docs", corpus, "--chunk-size", "120", "--chunk-overlap", "10", "--enrich-doc-context")

	t.Run("KindDocsAndCodeSplit", func(t *testing.T) {
		docs := parseHits(runOK("search", idx, "capital expenditure FY2023", "--kind", "docs", "--top-k", "10", "--json"))
		if len(docs) == 0 {
			t.Fatal("expected docs hits")
		}
		for _, h := range docs {
			if src, _ := h.Metadata["source"].(string); strings.HasSuffix(src, ".go") {
				t.Errorf("--kind docs leaked code file %q", src)
			}
		}
		code := parseHits(runOK("search", idx, "capital expenditure FY2023", "--kind", "code", "--top-k", "10", "--json"))
		if len(code) == 0 {
			t.Fatal("expected code hits")
		}
		for _, h := range code {
			if src, _ := h.Metadata["source"].(string); strings.HasSuffix(src, ".md") {
				t.Errorf("--kind code leaked doc file %q", src)
			}
		}
	})

	t.Run("EnrichDocContextPrefix", func(t *testing.T) {
		hits := parseHits(runOK("search", idx, "Consolidated Revenue Breakdown Cloud", "--kind", "docs", "--top-k", "5", "--json"))
		foundDoc := false
		foundTable := false
		for _, h := range hits {
			if strings.Contains(h.Text, "[Doc: acme 2023 10k]") {
				foundDoc = true
			}
			if strings.Contains(h.Text, "[Table:") && strings.Contains(h.Text, "in millions") {
				foundTable = true
			}
		}
		if !foundDoc {
			t.Errorf("expected [Doc: acme 2023 10k] prefix in enriched search results")
		}
		if !foundTable {
			t.Errorf("expected [Table: ... in millions] prefix in enriched search results")
		}
	})

	t.Run("DocPriorConvexAdaptiveBM25F", func(t *testing.T) {
		dp := parseHits(runOK("search", idx, "Acme FY2023 capital expenditure", "--kind", "docs", "--doc-prior", "--doc-prior-weight", "0.15", "--json"))
		if len(dp) == 0 || !strings.Contains(dp[0].Metadata["source"].(string), "acme_2023_10k.md") {
			t.Fatalf("--doc-prior unexpected top hit: %+v", dp)
		}

		cc := parseHits(runOK("search", idx, "Acme FY2023 418 million", "--kind", "docs", "--fusion", "convex", "--adaptive-alpha", "--json"))
		if len(cc) == 0 {
			t.Fatal("--fusion convex --adaptive-alpha returned no results")
		}
		foundAcme := false
		for _, h := range cc {
			if h.Score < 0 || h.Score > 1.0001 {
				t.Errorf("--fusion convex score out of [0,1]: %v", h.Score)
			}
			if src, _ := h.Metadata["source"].(string); strings.Contains(src, "acme_2023_10k.md") {
				foundAcme = true
			}
		}
		if !foundAcme {
			t.Fatalf("--fusion convex --adaptive-alpha missing acme_2023_10k.md: %+v", cc)
		}
		// Combined #1+#3 under real binary flags must strictly lift acme_2023_10k.md
		// via doc-title/year boost (mock embedder hashes vectors independently of text).
		scoreOf := func(hits []cliSearchHit, wantSrc string) (float32, bool) {
			var best float32
			found := false
			for _, h := range hits {
				if src, _ := h.Metadata["source"].(string); strings.Contains(src, wantSrc) {
					if !found || h.Score > best {
						best = h.Score
						found = true
					}
				}
			}
			return best, found
		}
		ccAcme, okCC := scoreOf(cc, "acme_2023_10k.md")
		both := parseHits(runOK("search", idx, "Acme FY2023 418 million", "--kind", "docs", "--doc-prior", "--fusion", "convex", "--adaptive-alpha", "--json"))
		bothAcme, okBoth := scoreOf(both, "acme_2023_10k.md")
		if !okCC || !okBoth || bothAcme <= ccAcme {
			t.Fatalf("expected --doc-prior to boost acme_2023_10k.md score (%v -> %v)", ccAcme, bothAcme)
		}

		bf := parseHits(runOK("search", idx, "acme", "--kind", "docs", "--hybrid-alpha", "0", "--bm25f", "--json"))
		if len(bf) == 0 || !strings.Contains(bf[0].Metadata["source"].(string), "acme_2023_10k.md") {
			t.Fatalf("--bm25f unexpected top hit: %+v", bf)
		}
	})

	t.Run("NeighborWindow", func(t *testing.T) {
		hits := parseHits(runOK("search", idx, "Center needle capital expenditure 418", "--kind", "docs", "--hybrid-alpha", "0", "--neighbor-window", "1", "--top-k", "1", "--json"))
		if len(hits) != 1 {
			t.Fatalf("len = %d, want 1", len(hits))
		}
		if applied, _ := hits[0].Metadata["neighbor_window_applied"].(bool); !applied {
			t.Errorf("expected neighbor_window_applied=true, got metadata=%v", hits[0].Metadata)
		}
	})

	t.Run("DeterministicTreeSearch", func(t *testing.T) {
		out := runOK("ask", idx, "What are the Note 16 debt covenants for 2027?", "--tree-search", "--tree-search-mode", "deterministic")
		if strings.TrimSpace(out) == "" {
			t.Fatal("expected non-empty deterministic tree-search answer from mock LLM")
		}
	})

	t.Run("InvalidFlagsRejected", func(t *testing.T) {
		if out := runFail("search", idx, "q", "--fusion", "bogus"); !strings.Contains(out, "--fusion") {
			t.Errorf("expected --fusion validation error, got: %s", out)
		}
		if out := runFail("search", idx, "q", "--neighbor-window", "9"); !strings.Contains(out, "--neighbor-window") {
			t.Errorf("expected --neighbor-window validation error, got: %s", out)
		}
		if out := runFail("search", idx, "q", "--doc-prior-weight", "0.9"); !strings.Contains(out, "--doc-prior-weight") {
			t.Errorf("expected --doc-prior-weight validation error, got: %s", out)
		}
		if out := runFail("ask", idx, "q", "--tree-search", "--tree-search-mode", "bogus"); !strings.Contains(out, "--tree-search-mode") {
			t.Errorf("expected --tree-search-mode validation error, got: %s", out)
		}
	})
}
