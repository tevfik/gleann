package gleann

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/analysis"
	"github.com/tevfik/gleann/internal/store"

	"golang.org/x/text/unicode/norm"
)

// LexicalQueryOptions returns the query options of the FTS5 lexical leg:
// AND-first query construction (RFC 003 step 2) and a document-frequency cut
// of 0.2 (step 3) in indexes of at least DocFreqCutMinRows passages. They are
// fixed since v1.20 (RFC 004 B1); the former GLEANN_LEXICAL_OPTS switch is
// gone.
func LexicalQueryOptions() store.LexQueryOptions {
	return store.LexQueryOptions{ANDFirst: true, DocFreqCut: 0.2, DocFreqCutMinRows: DocFreqCutMinRows}
}

// DocFreqCutMinRows is the index size from which the document-frequency cut
// applies. Below it the cut cost more than it gained: in an index of one
// document it dropped the document's own subject words, which questions name
// (18 PDFs, one index each, 34 questions: the cut lost 1 to 3 answers that
// reached the LLM without it), while a query without the cut stays fast (synthetic
// corpus, p95: 20 ms at 10K passages, 40 ms at 20K; 200 ms at 100K, where
// the cut brings it to 22 ms).
const DocFreqCutMinRows = 10_000

// NoticeRemovedEnv writes one line to w when an environment variable that
// v1.20 no longer reads is still set (RFC 004 B1: format 2 and the FTS5
// lexical leg with AND-first and a document-frequency cut are fixed); the
// values are ignored. It writes nothing otherwise.
func NoticeRemovedEnv(w io.Writer) {
	var set []string
	for _, k := range []string{"GLEANN_STORE_FORMAT", "GLEANN_LEXICAL", "GLEANN_LEXICAL_OPTS"} {
		if _, ok := os.LookupEnv(k); ok {
			set = append(set, k)
		}
	}
	if len(set) == 0 {
		return
	}
	fmt.Fprintf(w, "notice: %s ignored: removed in gleann v1.20 (every index is format 2 with FTS5 lexical search)\n", strings.Join(set, ", "))
}

// passageKind selects the analyzer kind from the source file type: prose for
// documents (including spreadsheets and the transcripts of recordings), code
// for everything else (RFC 003 section 4.1 item 3).
func passageKind(source string) string {
	if IsConvertibleDocument(source) {
		return "prose"
	}
	switch strings.ToLower(filepath.Ext(source)) {
	case ".md", ".mdx", ".txt", ".rst", ".adoc", ".org",
		".html", ".htm", ".csv", ".tsv":
		return "prose"
	default:
		return "code"
	}
}

// itemKind is passageKind for a passage with its metadata: text that a reader
// took out of a document is prose whatever the name of the file says, as that of
// an invoice in an .xml file.
func itemKind(source string, meta map[string]any) string {
	if meta["extractor"] == "native" {
		return "prose"
	}
	return passageKind(source)
}

// isProse reports whether a result is text of a document and not source code.
func isProse(r SearchResult) bool {
	return itemKind(resultFile(r), r.Metadata) == "prose"
}

// turkishShare is the part of the prose passages, one in turkishShare, that
// must contain Turkish letters for an index to get the Turkish rules. It is
// small because the rules cost the other languages of an index nothing, while
// Turkish documents need them however few they are.
const turkishShare = 20

// hasTurkishLetters reports whether text contains letters that only Turkish
// uses (ı, İ, ş, ğ).
func hasTurkishLetters(text string) bool {
	return strings.ContainsAny(norm.NFC.String(text), "ıİşğŞĞ")
}

// proseLanguage is the analyzer language of an index with prose prose passages,
// tr of them with Turkish letters.
func proseLanguage(prose, tr int) string {
	if tr > 0 && tr*turkishShare >= prose {
		return "tr"
	}
	return ""
}

// guessLanguage infers the analyzer language of an index from its corpus: when
// enough of the prose passages contain Turkish letters (turkishShare), the
// index is Turkish ("tr") and its prose gets the Turkish rules (dotted and
// dotless I, ASCII-folded variants); otherwise the default rules apply (RFC 003
// section 6.4 step 2). n passages are read through at, which returns a
// passage's kind and text. Every full build decides it again; updates,
// among them the later batches of a streamed build, only ever turn the Turkish
// rules on (updateAnalyzer).
func guessLanguage(n int, at func(i int) (kind, text string)) string {
	return proseLanguage(countProse(n, at))
}

// countProse counts the prose passages and those of them with Turkish letters.
func countProse(n int, at func(i int) (kind, text string)) (prose, tr int) {
	for i := 0; i < n; i++ {
		kind, text := at(i)
		if kind != "prose" {
			continue
		}
		prose++
		if hasTurkishLetters(text) {
			tr++
		}
	}
	return prose, tr
}

// updateAnalyzer returns the analyzer for an update that adds items to the
// index in st. An index keeps the language of its first build, but that may
// have seen no Turkish: a streamed build decides with its first batch, and
// Turkish documents can come into a folder later. When the new items make the
// index Turkish, its lexical rows are rewritten from the stored text first.
func updateAnalyzer(ctx context.Context, st *store.Store, items []Item) (analysis.Analyzer, error) {
	lang, err := st.Meta(ctx, "language")
	if err != nil || lang != "" {
		return analysis.New(lang), nil
	}
	prose, tr := countProse(len(items), func(i int) (string, string) {
		return itemKind(itemSource(items[i].Metadata), items[i].Metadata), items[i].Text
	})
	// The share of the whole can only get there through items that have it.
	if proseLanguage(prose, tr) == "" {
		return analysis.New(""), nil
	}
	oldProse, oldTr, err := st.CountKind(ctx, "prose", hasTurkishLetters)
	if err != nil {
		return analysis.Analyzer{}, err
	}
	an := analysis.New(proseLanguage(prose+oldProse, tr+oldTr))
	if an.Language != "" {
		if err := st.Rebuild(ctx, an); err != nil {
			return analysis.Analyzer{}, err
		}
	}
	return an, nil
}

// refreshLexical writes the lexical rows of an index again when many of them were
// replaced (store.Worn). The update before it is complete, so a failure is only
// reported.
func refreshLexical(ctx context.Context, name, basePath string) {
	st, err := openFormat2Store(basePath)
	if err != nil {
		return
	}
	defer st.Close()
	worn, err := st.Worn(ctx)
	if err == nil && worn {
		var lang string
		if lang, err = st.Meta(ctx, "language"); err == nil {
			err = st.Rebuild(ctx, analysis.New(lang))
		}
	}
	if err != nil {
		log.Printf("⚠  The word statistics of index %q could not be renewed: %v", name, err)
	}
}

// itemsLanguage is guessLanguage over the items of a build.
func itemsLanguage(items []Item) string {
	return guessLanguage(len(items), func(i int) (string, string) {
		return itemKind(itemSource(items[i].Metadata), items[i].Metadata), items[i].Text
	})
}

// removeDBFiles removes a SQLite database and its WAL companions and reports
// the first failure other than a missing file. A caller that recreates the
// database must use it: on Windows deleting a database another process holds
// open fails, and opening the path afterwards would silently reuse the old
// database instead of starting from a clean schema.
func removeDBFiles(path string) error {
	var first error
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}
