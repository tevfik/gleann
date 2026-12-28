package gleann

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/textlang"
)

// QueryExpander rewrites a natural-language query into extra retrieval text.
type QueryExpander interface {
	// Expand returns text to search together with the query ("" = none).
	Expand(ctx context.Context, query, language string) (string, error)
}

// QueryTranslator is a QueryExpander that can also translate a query.
type QueryTranslator interface {
	// Translate returns the query in language, an English language name.
	Translate(ctx context.Context, query, language string) (string, error)
}

const (
	// translateMaxTokens is room for the translation of translateMaxQuery bytes.
	// A longer query is most likely a pasted text and stays as it is.
	translateMaxTokens = 400
	translateMaxQuery  = 1200
	// translateTimeout bounds the wait for a translation: the search works
	// without it.
	translateTimeout = 30 * time.Second
)

// LLMQueryExpander implements HyDE (hypothetical document embeddings) for
// code search: an LLM writes the code that would answer the question, and
// the question plus that code is embedded and matched lexically. The code
// carries the identifiers and vocabulary of an implementation, which a
// natural-language question lacks.
//
// On the gleann benchmark (121 natural-language questions, `gleann bench`)
// this raised MRR from 0.485 to 0.629 and R@10 from 0.71 to 0.81 with
// qwen3.5:9b (~1.5-3 s per query on a GPU); llama3.2:3b gained only 0.03.
// Queries phrased like doc comments lose a little (-0.05), which the
// reranker recovers. Results are cached per query.
type LLMQueryExpander struct {
	Chat *LeannChat

	translate *LeannChat // the same model, with room for a longer answer

	mu    sync.Mutex
	cache map[string]string
}

// NewLLMQueryExpander creates a HyDE expander using cfg (an LLM chat
// configuration; MaxTokens defaults to 200, temperature to 0).
func NewLLMQueryExpander(searcher Searcher, cfg ChatConfig) *LLMQueryExpander {
	if cfg.MaxTokens <= 0 || cfg.MaxTokens > 400 {
		cfg.MaxTokens = 200
	}
	cfg.Temperature = 0
	off := false
	if cfg.Think == nil {
		cfg.Think = &off
	}
	e := &LLMQueryExpander{Chat: NewChat(searcher, cfg), cache: map[string]string{}}
	cfg.MaxTokens = translateMaxTokens
	e.translate = NewChat(NullSearcher{}, cfg)
	return e
}

// HyDEPrompt builds the instruction for a hypothetical code snippet.
func HyDEPrompt(query, language string) string {
	if language != "" {
		language += " "
	}
	return "Write a short " + language + "code snippet (function signatures, key identifiers and comments, " +
		"max 15 lines, no explanation) that would implement: " + query
}

// Expand returns a hypothetical code snippet for query.
func (e *LLMQueryExpander) Expand(ctx context.Context, query, language string) (string, error) {
	return e.complete(ctx, e.Chat, language+"\x00"+query, HyDEPrompt(query, language))
}

// Translate returns query in language, for an index whose text is in it.
func (e *LLMQueryExpander) Translate(ctx context.Context, query, language string) (string, error) {
	return e.complete(ctx, e.translate, "translate\x00"+language+"\x00"+query, "Translate this search query into "+language+
		". Keep names and identifiers as they are. Answer with the translation only.\n\n"+query)
}

// complete asks the LLM once per key.
func (e *LLMQueryExpander) complete(ctx context.Context, chat *LeannChat, key, prompt string) (string, error) {
	e.mu.Lock()
	if v, ok := e.cache[key]; ok {
		e.mu.Unlock()
		return v, nil
	}
	e.mu.Unlock()
	out, err := chat.Complete(ctx, []ChatMessage{{Role: "user", Content: prompt}})
	if err != nil {
		return "", fmt.Errorf("query expansion: %w", err)
	}
	out = strings.TrimSpace(stripCodeFences(out))
	e.mu.Lock()
	if len(e.cache) > 1024 {
		e.cache = map[string]string{}
	}
	e.cache[key] = out
	e.mu.Unlock()
	return out, nil
}

func stripCodeFences(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// languageByExt names the programming language of common source extensions.
var languageByExt = map[string]string{
	".go": "Go", ".py": "Python", ".ts": "TypeScript", ".tsx": "TypeScript", ".js": "JavaScript",
	".jsx": "JavaScript", ".mjs": "JavaScript", ".cjs": "JavaScript", ".mts": "TypeScript", ".cts": "TypeScript", ".java": "Java", ".kt": "Kotlin", ".rs": "Rust", ".c": "C", ".h": "C",
	".cc": "C++", ".cpp": "C++", ".hpp": "C++", ".cs": "C#", ".rb": "Ruby", ".php": "PHP",
	".swift": "Swift", ".scala": "Scala", ".m": "Objective-C", ".lua": "Lua", ".sh": "shell",
}

// vendorDirs mark third-party code that should not decide the language.
var vendorDirs = []string{"vendor/", "deps/", "third_party/", "node_modules/", "external/", "_deps/"}

// DominantLanguage returns the most common programming language among the
// first-party passages of the loaded index ("" when there is no source
// code). All passages are counted: indexes often store vendored code first,
// so a prefix sample can pick the wrong language. maxPassages > 0 caps the
// scan for very large indexes.
func (s *LeannSearcher) DominantLanguage(maxPassages int) string {
	if s.passages == nil {
		return s.language // not loaded yet: do not consume the once
	}
	s.langOnce.Do(func() {
		count := map[string]int{}
		n := 0
		_ = s.passages.ForEachPassage(func(p Passage) error {
			if maxPassages > 0 && n >= maxPassages {
				return errStopIteration
			}
			n++
			src, _ := p.Metadata["source"].(string)
			if src == "" {
				src, _ = p.Metadata["file"].(string)
			}
			src = filepath.ToSlash(src)
			for _, v := range vendorDirs {
				if strings.Contains(src, v) {
					return nil
				}
			}
			if lang, ok := languageByExt[strings.ToLower(filepath.Ext(src))]; ok {
				count[lang]++
			}
			return nil
		})
		langs := make([]string, 0, len(count))
		for l := range count {
			langs = append(langs, l)
		}
		sort.Slice(langs, func(i, j int) bool {
			if count[langs[i]] != count[langs[j]] {
				return count[langs[i]] > count[langs[j]]
			}
			return langs[i] < langs[j]
		})
		if len(langs) > 0 {
			s.language = langs[0]
		}
	})
	return s.language
}

var errStopIteration = fmt.Errorf("stop iteration")

// SetQueryExpander sets the expander used when a search asks for expansion.
func (s *LeannSearcher) SetQueryExpander(e QueryExpander) {
	s.expander = e
}

// WithQueryExpansion enables HyDE-style expansion for natural-language
// queries (identifier-like queries are never expanded). Needs an expander
// set with SetQueryExpander or passed in SearchConfig.Expander.
func WithQueryExpansion(enabled bool) SearchOption {
	return func(c *SearchConfig) {
		c.Expand = enabled
	}
}

// WithQueryExpander sets a per-request expander and enables expansion.
func WithQueryExpander(e QueryExpander) SearchOption {
	return func(c *SearchConfig) {
		c.Expander = e
		c.Expand = e != nil
	}
}

// expanderFor is the expander for a query: nil when expansion is off or does
// not apply to it.
func (s *LeannSearcher) expanderFor(query string, opts SearchConfig) QueryExpander {
	if !opts.Expand || IsIdentifierQuery(query) {
		return nil
	}
	if opts.Expander != nil {
		return opts.Expander
	}
	return s.expander
}

// translatorFor returns the translator of a search and the lexical index that
// knows the words, or nil when the query is not to be translated.
func (s *LeannSearcher) translatorFor(query string, opts SearchConfig) (QueryTranslator, *FTSScorer) {
	t, ok := s.expanderFor(query, opts).(QueryTranslator)
	if !ok {
		t = opts.Translator
	}
	f, fts := s.scorer.(*FTSScorer)
	if t == nil || !fts || len(query) > translateMaxQuery || IsIdentifierQuery(query) {
		return nil, nil
	}
	return t, f
}

// translateQuery returns the query in language, or "" when that did not work.
func translateQuery(ctx context.Context, t QueryTranslator, query, language string) string {
	ctx, cancel := context.WithTimeout(ctx, translateTimeout)
	defer cancel()
	out, err := t.Translate(ctx, query, language)
	if err != nil {
		fmt.Fprintf(os.Stderr, "query translation warning: %v (searching the query as it is)\n", err)
		return ""
	}
	out = strings.Trim(strings.Join(strings.Fields(out), " "), `"`)
	if len(out) > 4*len(query)+100 { // an explanation, not a translation
		return ""
	}
	return out
}

// translateForeign returns the query in the language of the index when expansion
// is on or a translator is set, and the index does not know the language of the query (foreignQuery). A
// translation finds much more than a code sketch made from the foreign question,
// and a sketch on top of it adds nothing (docs/retrieval-experiments.md). ok is
// false, and the query stays, when there is nothing to translate or the index
// knows the translation no better.
func (s *LeannSearcher) translateForeign(ctx context.Context, query string, opts SearchConfig) (translated string, ok bool) {
	t, f := s.translatorFor(query, opts)
	if t == nil {
		return query, false
	}
	was, err := f.queryWords(query)
	if err != nil || !foreignQuery(was) {
		return query, false
	}
	language, code := "English", textlang.English
	if f.analyzer.Language == "tr" {
		language, code = "Turkish", textlang.Turkish
	}
	if textlang.Detect(query) == code { // a small index just does not have the words
		return query, false
	}
	out := translateQuery(ctx, t, query, language)
	if out == "" {
		return query, false
	}
	is, err := f.queryWords(out)
	if err != nil || is.Found*was.Words <= was.Found*is.Words {
		return query, false
	}
	return out, true
}

// WithQueryTranslator has t translate a query when the index does not know its
// language, without expanding other queries.
func WithQueryTranslator(t QueryTranslator) SearchOption {
	return func(c *SearchConfig) {
		c.Translator = t
	}
}

// translator is the chat's own model as the translator of its questions; nil
// when that is switched off or there is no index to search.
func (c *LeannChat) translator() QueryTranslator {
	if _, none := c.searcher.(NullSearcher); none || c.config.NoTranslate {
		return nil
	}
	if t := c.translate; t == nil || t.Chat.config.Model != c.config.Model || t.Chat.config.Provider != c.config.Provider || t.Chat.config.BaseURL != c.config.BaseURL {
		cc := c.config // new, or the chat has another model now
		cc.Think, cc.Format = nil, nil
		c.translate = NewLLMQueryExpander(NullSearcher{}, cc)
	}
	return c.translate
}

// retrievalQuery returns the text used for embedding and BM25: the query
// plus its expansion when expansion is enabled and applicable.
func (s *LeannSearcher) retrievalQuery(ctx context.Context, query string, opts SearchConfig) string {
	e := s.expanderFor(query, opts)
	if e == nil {
		return query
	}
	extra, err := e.Expand(ctx, query, s.DominantLanguage(200000))
	if err != nil || strings.TrimSpace(extra) == "" {
		if err != nil {
			fmt.Fprintf(os.Stderr, "query expansion warning: %v (searching the query only)\n", err)
		}
		return query
	}
	return query + "\n" + extra
}
