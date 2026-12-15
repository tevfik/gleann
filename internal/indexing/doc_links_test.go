package indexing

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestDocCodeBidirectionalGraphLinking(t *testing.T) {
	isolateGraphBuildEnv(t)
	env := newEnv(t)
	docs := t.TempDir()

	writeFile(t, filepath.Join(docs, "go.mod"), "module example.com/proj\n\ngo 1.22\n")
	writeFile(t, filepath.Join(docs, "pkg", "auth", "token.go"), `package auth

type TokenVerifier struct{}

// VerifySignature checks HMAC token validity.
func (v *TokenVerifier) VerifySignature(tok string) bool {
	return tok != ""
}

func ParseBearerHeader(raw string) string {
	return raw
}

// Generic short method that should NOT match ordinary prose "close".
func (v *TokenVerifier) Close() error { return nil }
`)
	writeFile(t, filepath.Join(docs, "pkg", "alpha", "helper.go"), `package alpha

func ComputeChecksum(b []byte) uint32 { return uint32(len(b)) }
`)
	writeFile(t, filepath.Join(docs, "pkg", "beta", "helper.go"), `package beta

func ComputeChecksum(b []byte) uint32 { return uint32(len(b)) }
`)

	archMD := filepath.Join(docs, "docs", "architecture.md")
	writeFile(t, archMD, `# Authentication & Storage Architecture

## Token Validation
Incoming requests pass through `+"`ParseBearerHeader`"+` and then call
`+"`TokenVerifier.VerifySignature`"+` to validate signatures. We close idle sockets cleanly.

## Integrity Checks
Ambiguous `+"`ComputeChecksum`"+` without a path is skipped here, whereas in the next
section we name the file explicitly.

## Alpha Checksum
The alpha pipeline (`+"`pkg/alpha/helper.go`"+`) invokes `+"`ComputeChecksum`"+` on payloads.
`)

	// Build vector + graph index.
	buildFormat2(t, env, docs)

	// Also simulate a PDF PluginDoc (no Markdown backticks — pure OCR/PDF prose)
	// applied incrementally via buildGraphIndexSQLite.
	pdfRes := gleann.MarkdownToPluginResult(
		"# Security Specification\n\nAll gateway endpoints rely on auth.ParseBearerHeader and TokenVerifier.VerifySignature before dispatching.",
		"specs/security_spec.pdf",
	)
	if err := BuildGraphIndexErr(GraphOptions{
		Name:         "g",
		DocsDir:      docs,
		IndexDir:     env.cfg.IndexDir,
		ChangedFiles: []string{filepath.Join(docs, "pkg", "auth", "token.go")},
		PluginDocs:   []*PluginDoc{{SourcePath: "specs/security_spec.pdf", Result: pdfRes}},
	}); err != nil {
		t.Fatalf("apply PDF PluginDoc: %v", err)
	}

	st, err := store.Open(filepath.Join(env.cfg.IndexDir, "g", "g.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g := graphstore.New(st)

	// 1. Forward lookup: DocumentSymbols on Markdown doc (verifies precision:
	// Close and undisambiguated beta.ComputeChecksum must NOT appear).
	mdSyms, err := g.DocumentSymbols("docs/architecture.md")
	if err != nil {
		t.Fatalf("DocumentSymbols(architecture.md): %v", err)
	}
	var gotMD []string
	for _, s := range mdSyms {
		gotMD = append(gotMD, s.FQN)
	}
	wantMD := []string{
		"example.com/proj/pkg/alpha.ComputeChecksum",
		"example.com/proj/pkg/auth.ParseBearerHeader",
		"example.com/proj/pkg/auth.TokenVerifier.VerifySignature",
	}
	if !reflect.DeepEqual(gotMD, wantMD) {
		t.Fatalf("Markdown DocumentSymbols =\n  got:  %v\n  want: %v", gotMD, wantMD)
	}

	// 2. Forward lookup: DocumentSymbols on simulated PDF doc (no backticks).
	pdfSyms, err := g.DocumentSymbols("specs/security_spec.pdf")
	if err != nil {
		t.Fatalf("DocumentSymbols(security_spec.pdf): %v", err)
	}
	var gotPDF []string
	for _, s := range pdfSyms {
		gotPDF = append(gotPDF, s.FQN)
	}
	wantPDF := []string{
		"example.com/proj/pkg/auth.ParseBearerHeader",
		"example.com/proj/pkg/auth.TokenVerifier.VerifySignature",
	}
	if !reflect.DeepEqual(gotPDF, wantPDF) {
		t.Fatalf("PDF DocumentSymbols =\n  got:  %v\n  want: %v", gotPDF, wantPDF)
	}

	// 3. Reverse lookup: SymbolDocuments finds both the Markdown doc and PDF spec!
	refs, err := g.SymbolDocuments("example.com/proj/pkg/auth.TokenVerifier.VerifySignature")
	if err != nil {
		t.Fatalf("SymbolDocuments: %v", err)
	}
	var gotDocs []string
	for _, r := range refs {
		gotDocs = append(gotDocs, r.RPath)
	}
	wantDocs := []string{"docs/architecture.md", "specs/security_spec.pdf"}
	if !reflect.DeepEqual(gotDocs, wantDocs) {
		t.Fatalf("SymbolDocuments(VerifySignature) = %v, want %v", gotDocs, wantDocs)
	}

	// 4. Incremental Markdown edit retracts old EXPLAINS and links new ones.
	writeFile(t, archMD, "# Updated Architecture\n\nOnly `beta.ComputeChecksum` is documented here now.\n")
	if err := BuildGraphIndexErr(GraphOptions{
		Name:         "g",
		DocsDir:      docs,
		IndexDir:     env.cfg.IndexDir,
		ChangedFiles: []string{archMD},
	}); err != nil {
		t.Fatalf("incremental Markdown update: %v", err)
	}
	refsAfterEdit, err := g.SymbolDocuments("example.com/proj/pkg/auth.TokenVerifier.VerifySignature")
	if err != nil {
		t.Fatal(err)
	}
	if len(refsAfterEdit) != 1 || refsAfterEdit[0].RPath != "specs/security_spec.pdf" {
		t.Fatalf("after Markdown edit, VerifySignature docs = %+v, want only security_spec.pdf", refsAfterEdit)
	}
	betaRefs, err := g.SymbolDocuments("example.com/proj/pkg/beta.ComputeChecksum")
	if err != nil || len(betaRefs) != 1 || betaRefs[0].RPath != "docs/architecture.md" {
		t.Fatalf("after Markdown edit, beta.ComputeChecksum docs = %+v, %v", betaRefs, err)
	}

	// 5. Incremental Markdown deletion removes its EXPLAINS edges cleanly.
	if err := os.Remove(archMD); err != nil {
		t.Fatal(err)
	}
	if err := BuildGraphIndexErr(GraphOptions{
		Name:         "g",
		DocsDir:      docs,
		IndexDir:     env.cfg.IndexDir,
		ChangedFiles: []string{archMD},
	}); err != nil {
		t.Fatalf("incremental Markdown delete: %v", err)
	}
	betaRefsAfterDel, err := g.SymbolDocuments("example.com/proj/pkg/beta.ComputeChecksum")
	if err != nil || len(betaRefsAfterDel) != 0 {
		t.Fatalf("after Markdown delete, beta.ComputeChecksum docs = %+v, %v; want empty", betaRefsAfterDel, err)
	}
}

func TestSymbolLinkerThroughput(t *testing.T) {
	syms := make([]graphstore.Symbol, 2000)
	for i := range syms {
		pkg := fmt.Sprintf("pkg%02d", i%40)
		name := fmt.Sprintf("Service%03d.HandleOperation%04d", i%100, i)
		syms[i] = graphstore.Symbol{
			FQN:  fmt.Sprintf("example.com/large/%s.%s", pkg, name),
			Name: name,
			Kind: "method",
			File: fmt.Sprintf("%s/service_%02d.go", pkg, i%20),
		}
	}
	linker := newSymbolLinker(syms)

	chunks := make([]string, 100)
	for i := range chunks {
		k := i + 1
		chunks[i] = fmt.Sprintf(
			"Section %d describes how `Service%03d.HandleOperation%04d` coordinates with pkg%02d.Service%03d.HandleOperation%04d and `HandleOperation%04d` during request processing.",
			i, (k*7)%100, (k*7)%2000, ((k*11)%2000)%40, ((k*11)%2000)%100, (k*11)%2000, (k*13)%2000,
		)
	}

	start := time.Now()
	totalLinks := 0
	for _, ch := range chunks {
		totalLinks += len(linker.LinkChunk(ch))
	}
	elapsed := time.Since(start)
	if totalLinks != 300 {
		t.Fatalf("totalLinks = %d, want 300 (3 distinct symbols per chunk)", totalLinks)
	}
	t.Logf("symbolLinker throughput: 2000 symbols, 100 chunks -> %d links in %s", totalLinks, elapsed.Round(time.Microsecond))
	if elapsed > 200*time.Millisecond {
		t.Errorf("linking 100 chunks took %s, expected < 200ms even under -race", elapsed)
	}
}

func BenchmarkSymbolLinker100Chunks(b *testing.B) {
	syms := make([]graphstore.Symbol, 2000)
	for i := range syms {
		pkg := fmt.Sprintf("pkg%02d", i%40)
		name := fmt.Sprintf("Service%03d.HandleOperation%04d", i%100, i)
		syms[i] = graphstore.Symbol{
			FQN:  fmt.Sprintf("example.com/large/%s.%s", pkg, name),
			Name: name,
			Kind: "method",
			File: fmt.Sprintf("%s/service_%02d.go", pkg, i%20),
		}
	}
	linker := newSymbolLinker(syms)
	chunks := make([]string, 100)
	for i := range chunks {
		chunks[i] = fmt.Sprintf(
			"Section %d describes `Service%03d.HandleOperation%04d` and `HandleOperation%04d` in production.",
			i, (i*7)%100, i*7, (i*13)%2000,
		)
	}
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for _, ch := range chunks {
			_ = linker.LinkChunk(ch)
		}
	}
}
