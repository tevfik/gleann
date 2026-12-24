package gleann

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/modelmarks"
	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/internal/textenc"
)

// TreeSearchConfig configures two-stage hybrid + TOC tree-search retrieval.
type TreeSearchConfig struct {
	// IndexDir and IndexNames locate stored extracted documents (PDF/DOCX/etc.)
	// and index metadata (SourceDir) for candidate sources. IndexDirs optionally
	// maps each index name to its own directory (for MultiSearcher spanning
	// multiple index directories).
	IndexDir   string
	IndexNames []string
	IndexDirs  map[string]string

	// MaxCandidateDocs is the maximum number of unique documents from Stage 1
	// hybrid search whose TOCs are sent to the LLM in Stage 2 (default: 3).
	MaxCandidateDocs int

	// MaxSelectedSections is the maximum number of sections the LLM may select
	// in Stage 2 (default: 3).
	MaxSelectedSections int

	// MaxTOCPromptChars bounds the compact TOC prompt sent to the LLM in Stage 2
	// (default: 8000 chars, ~2000 tokens).
	MaxTOCPromptChars int

	// MaxContextChars bounds the total extracted section text injected into
	// Stage 3 synthesis (default: 24000 chars, ~6000 tokens).
	MaxContextChars int

	// PreserveHybridAnchors preserves up to this many top Stage 1 hybrid
	// passages alongside LLM-selected sections (deduplicated, within
	// MaxContextChars) so a poor TOC choice cannot collapse recall. Zero keeps
	// the legacy pure-tree behavior.
	PreserveHybridAnchors int

	// LoadDocument optionally overrides how full document text is loaded for a
	// candidate source path. When nil, defaults to StoredDocumentText + disk read.
	LoadDocument func(ctx context.Context, source string) (string, bool)
}

func (cfg TreeSearchConfig) withDefaults() TreeSearchConfig {
	if cfg.MaxCandidateDocs <= 0 {
		cfg.MaxCandidateDocs = 3
	}
	if cfg.MaxSelectedSections <= 0 {
		cfg.MaxSelectedSections = 3
	}
	if cfg.MaxTOCPromptChars <= 0 {
		cfg.MaxTOCPromptChars = 8000
	}
	if cfg.MaxContextChars <= 0 {
		cfg.MaxContextChars = 24000
	}
	return cfg
}

// TreeSearchDoc holds a candidate document's full text and its parsed TOC nodes.
type TreeSearchDoc struct {
	Path  string
	Text  string
	Nodes []PluginNode
	// Index is the index the document belongs to when the search ran over
	// several, "" otherwise.
	Index string
	// label is what the outline calls the document when Path alone does not
	// tell it from another candidate.
	label string
}

// name is the document name shown to (and expected back from) the LLM.
func (d TreeSearchDoc) name() string {
	if d.label != "" {
		return d.label
	}
	return d.Path
}

// labelTreeDocs gives candidates that share a path in different indexes
// distinct names ("web:README.md", "api:README.md").
func labelTreeDocs(docs []TreeSearchDoc) {
	byPath := make(map[string]int, len(docs))
	for _, d := range docs {
		byPath[strings.ToLower(d.Path)]++
	}
	for i := range docs {
		if docs[i].Index != "" && byPath[strings.ToLower(docs[i].Path)] > 1 {
			docs[i].label = docs[i].Index + ":" + docs[i].Path
		}
	}
}

// TreeSectionChoice is a single section selected by the LLM in Stage 2.
type TreeSectionChoice struct {
	Path   string `json:"path"`
	ID     string `json:"id"`
	Title  string `json:"title,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// BuildCompactTOCPrompt renders a compact, token-budgeted outline of candidate
// documents for the Stage 2 LLM tree-selection prompt.
func BuildCompactTOCPrompt(docs []TreeSearchDoc, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 8000
	}
	var sb strings.Builder
	for _, doc := range docs {
		header := fmt.Sprintf("Document: %s\n", doc.name())
		if sb.Len()+len(header) > maxChars {
			break
		}
		sb.WriteString(header)
		for _, n := range doc.Nodes {
			if n.Type != "Section" {
				continue
			}
			id, _ := n.Data["id"].(string)
			title, _ := n.Data["heading"].(string)
			level, _ := n.Data["level"].(int)
			summary, _ := n.Data["summary"].(string)
			startChar, _ := n.Data["start_char"].(int)
			endChar, _ := n.Data["end_char"].(int)

			shortID := shortSectionID(id)
			indent := ""
			if level > 1 {
				indent = strings.Repeat("  ", level-1)
			}
			var line strings.Builder
			fmt.Fprintf(&line, "  %s- [%s] [H%d] %s", indent, shortID, level, title)
			if endChar > startChar {
				tokens := (endChar - startChar + 3) / 4
				fmt.Fprintf(&line, " (~%d tok)", tokens)
			}
			if summary != "" {
				line.WriteString(" — ")
				line.WriteString(summary)
			}
			line.WriteByte('\n')

			if sb.Len()+line.Len() > maxChars {
				sb.WriteString("  ... (TOC truncated to fit budget)\n")
				return sb.String()
			}
			sb.WriteString(line.String())
		}
		sb.WriteByte('\n')
	}
	return sb.String()
}

func shortSectionID(nodeID string) string {
	if idx := strings.LastIndex(nodeID, ":"); idx >= 0 && idx+1 < len(nodeID) {
		return nodeID[idx+1:]
	}
	return nodeID
}

// ParseTreeSelection extracts up to maxSections TreeSectionChoice entries from
// an LLM response. It tolerates markdown code fences and surrounding prose, and
// returns nil if the response cannot be parsed into valid section selections.
func ParseTreeSelection(llmOutput string, maxSections int) []TreeSectionChoice {
	if maxSections <= 0 {
		maxSections = 3
	}
	raw := strings.TrimSpace(llmOutput)
	if raw == "" {
		return nil
	}

	candidates := extractJSONCandidates(raw)
	for _, cand := range candidates {
		// Try {"sections": [...]}
		var wrapper struct {
			Sections []TreeSectionChoice `json:"sections"`
		}
		if err := json.Unmarshal([]byte(cand), &wrapper); err == nil && len(wrapper.Sections) > 0 {
			return normalizeChoices(wrapper.Sections, maxSections)
		}
		// Try bare [...]
		var arr []TreeSectionChoice
		if err := json.Unmarshal([]byte(cand), &arr); err == nil && len(arr) > 0 {
			return normalizeChoices(arr, maxSections)
		}
	}
	return nil
}

func extractJSONCandidates(s string) []string {
	var out []string
	// 1. Markdown fenced code blocks (```json ... ``` or ``` ... ```).
	rest := s
	for {
		start := strings.Index(rest, "```")
		if start < 0 {
			break
		}
		after := rest[start+3:]
		nl := strings.IndexByte(after, '\n')
		if nl < 0 {
			break
		}
		body := after[nl+1:]
		end := strings.Index(body, "```")
		if end < 0 {
			break
		}
		out = append(out, strings.TrimSpace(body[:end]))
		rest = body[end+3:]
	}
	// 2. Outermost JSON object {...}.
	if l, r := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}'); l >= 0 && r > l {
		out = append(out, strings.TrimSpace(s[l:r+1]))
	}
	// 3. Outermost JSON array [...].
	if l, r := strings.IndexByte(s, '['), strings.LastIndexByte(s, ']'); l >= 0 && r > l {
		out = append(out, strings.TrimSpace(s[l:r+1]))
	}
	return out
}

func normalizeChoices(in []TreeSectionChoice, maxSections int) []TreeSectionChoice {
	seen := make(map[string]bool, len(in))
	var out []TreeSectionChoice
	for _, c := range in {
		c.Path = strings.TrimSpace(c.Path)
		c.ID = strings.TrimSpace(c.ID)
		c.Title = strings.TrimSpace(c.Title)
		c.Reason = strings.TrimSpace(c.Reason)
		if c.ID == "" && c.Title == "" {
			continue
		}
		key := strings.ToLower(c.Path + "\x00" + c.ID + "\x00" + c.Title)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, c)
		if len(out) >= maxSections {
			break
		}
	}
	return out
}

// TreeSearchSelect runs Stage 1 (hybrid candidate document retrieval) and
// Stage 2 (LLM TOC tree selection + full section extraction). If Stage 2 finds
// no navigable documents, fails, or returns malformed JSON, it gracefully falls
// back to the Stage 1 hybrid SearchResults with nil choices.
func (c *LeannChat) TreeSearchSelect(ctx context.Context, question string, cfg TreeSearchConfig, opts ...SearchOption) ([]SearchResult, []TreeSectionChoice, error) {
	cfg = cfg.withDefaults()

	// Stage 1: Broad hybrid retrieval to identify top candidate documents.
	stage1Opts := append([]SearchOption{WithTopK(10)}, opts...)
	stage1Results, err := c.searchFresh(ctx, question, stage1Opts...)
	if err != nil {
		return nil, nil, fmt.Errorf("search: %w", err)
	}
	if len(stage1Results) == 0 {
		return stage1Results, nil, nil
	}

	// Collect unique candidate documents in rank order.
	var candidates []docRef
	seenDoc := make(map[docRef]bool)
	for _, r := range stage1Results {
		cand := resultDocRef(r)
		if cand.source == "" || seenDoc[cand] {
			continue
		}
		seenDoc[cand] = true
		candidates = append(candidates, cand)
		if len(candidates) >= cfg.MaxCandidateDocs {
			break
		}
	}

	// Load candidate documents' TOCs: doc_nodes first, disk / stored-text
	// parsing as fallback.
	var docs []TreeSearchDoc
	for _, cand := range candidates {
		src := cand.source
		if nodes, found := indexedTOCFromIndexes(ctx, cfg.IndexDir, cand.scope(cfg.IndexNames), cfg.IndexDirs, src); found && len(nodes) > 0 {
			docs = append(docs, TreeSearchDoc{Path: src, Nodes: nodes, Index: cand.index})
			continue
		}
		text, ok := loadTreeSearchDoc(ctx, cfg, cand)
		if !ok || strings.TrimSpace(text) == "" {
			continue
		}
		res := MarkdownToPluginResult(text, src)
		if res == nil {
			continue
		}
		hasSection := false
		for _, n := range res.Nodes {
			if n.Type == "Section" {
				hasSection = true
				break
			}
		}
		if !hasSection {
			continue
		}
		docs = append(docs, TreeSearchDoc{
			Path:  src,
			Text:  text,
			Nodes: res.Nodes,
			Index: cand.index,
		})
	}
	if len(docs) == 0 {
		return markTreeFallback(stage1Results, "no_toc_sections"), nil, nil
	}

	labelTreeDocs(docs)

	// Stage 2: Ask the LLM to pick the exact sections that answer the question.
	tocPrompt := modelmarks.Plain(BuildCompactTOCPrompt(docs, cfg.MaxTOCPromptChars))
	selectorSystem := "You are a document tree navigator. Given a user question and the table of contents of candidate documents, select up to " +
		fmt.Sprintf("%d", cfg.MaxSelectedSections) +
		" sections whose full text is most likely to contain the answer (including referenced appendices, footnotes, or tables). " +
		`Respond ONLY with valid JSON: {"sections":[{"path":"<doc path>","id":"<section id like s0.1>","reason":"<brief reason>"}]}.`
	selectorUser := fmt.Sprintf("Question: %s\n\nDocument Trees:\n%s\nSelect the best section IDs as JSON:", question, tocPrompt)

	llmResp, err := c.Complete(ctx, []ChatMessage{
		{Role: "system", Content: selectorSystem},
		{Role: "user", Content: selectorUser},
	})
	if err != nil {
		// Graceful fallback to Stage 1 hybrid results.
		return markTreeFallback(stage1Results, "llm_error"), nil, nil
	}

	choices := ParseTreeSelection(llmResp, cfg.MaxSelectedSections)
	if len(choices) == 0 {
		return markTreeFallback(stage1Results, "invalid_json"), nil, nil
	}

	// Stage 3: Extract full grounded text for each selected section.
	// When hybrid anchors are requested, reserve space so long sections cannot
	// starve Stage 1 anchor passages out of MaxContextChars.
	sectionBudget := cfg.MaxContextChars
	if cfg.PreserveHybridAnchors > 0 {
		anchorBudget := min(cfg.MaxContextChars/3, 6000)
		sectionBudget = max(cfg.MaxContextChars-anchorBudget, cfg.MaxContextChars/2)
	}
	var sectionResults []SearchResult
	var resolvedChoices []TreeSectionChoice
	usedChars := 0
	for i, ch := range choices {
		doc := matchTreeDoc(docs, ch.Path)
		if doc == nil {
			continue
		}
		ref := ch.ID
		if ref == "" {
			ref = ch.Title
		}
		dref := docRef{index: doc.Index, source: doc.Path}
		var sec *ExtractedSection
		if indexed, found := indexedSectionFromIndexes(ctx, cfg.IndexDir, dref.scope(cfg.IndexNames), cfg.IndexDirs, doc.Path, ref); found {
			sec = indexed
		} else if strings.TrimSpace(doc.Text) != "" {
			if parsed, err := ExtractMarkdownSection(doc.Text, ref); err == nil {
				sec = parsed
			}
		}
		if sec == nil || strings.TrimSpace(sec.Text) == "" {
			continue
		}
		content := sec.Text
		remaining := sectionBudget - usedChars
		if remaining <= 200 {
			break
		}
		if len(content) > remaining {
			content = textcut.Bytes(content, remaining) + "\n...[section truncated]"
		}
		usedChars += len(content)

		resolved := TreeSectionChoice{
			Path:   doc.Path,
			ID:     sec.ID,
			Title:  sec.Title,
			Reason: ch.Reason,
		}
		resolvedChoices = append(resolvedChoices, resolved)

		header := fmt.Sprintf("[Section %s: %s — %s]\n", sec.ID, doc.name(), sec.Title)
		sectionResults = append(sectionResults, SearchResult{
			Text:  header + content,
			Score: float32(1.0) - float32(i)*0.01,
			Metadata: dref.tag(map[string]any{
				"source":         doc.Path,
				"section_id":     sec.ID,
				"section_title":  sec.Title,
				"tree_reason":    ch.Reason,
				"retrieval_path": "tree",
			}),
		})
	}

	if len(sectionResults) == 0 {
		return markTreeFallback(stage1Results, "no_matching_sections"), nil, nil
	}
	if cfg.PreserveHybridAnchors > 0 {
		sectionResults = appendHybridAnchors(sectionResults, stage1Results, cfg.PreserveHybridAnchors, cfg.MaxContextChars-usedChars)
	}
	return sectionResults, resolvedChoices, nil
}

// appendHybridAnchors appends up to maxAnchors top Stage 1 hybrid results that
// are not already covered by the selected tree sections, staying within
// remainingChars. Each appended result carries retrieval_path="tree_hybrid_anchor".
func appendHybridAnchors(sectionResults, stage1Results []SearchResult, maxAnchors, remainingChars int) []SearchResult {
	if maxAnchors <= 0 || remainingChars <= 0 || len(stage1Results) == 0 {
		return sectionResults
	}
	coveredSection := make(map[string]bool, len(sectionResults))
	type sectionText struct {
		source string
		text   string
	}
	var coveredTexts []sectionText
	for _, r := range sectionResults {
		src := resultDocRef(r).key()
		sid, _ := r.Metadata["section_id"].(string)
		if src != "" && sid != "" {
			coveredSection[src+"\x00"+sid] = true
		}
		coveredTexts = append(coveredTexts, sectionText{source: src, text: r.Text})
	}

	out := sectionResults
	added := 0
	for _, r := range stage1Results {
		if added >= maxAnchors || remainingChars <= 0 {
			break
		}
		src := resultDocRef(r).key()
		sid, _ := r.Metadata["section_id"].(string)
		if src != "" && sid != "" && coveredSection[src+"\x00"+sid] {
			continue
		}
		trimmed := strings.TrimSpace(r.Text)
		if trimmed != "" {
			dup := false
			for _, ct := range coveredTexts {
				if ct.source == src && strings.Contains(ct.text, trimmed) {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		if len(r.Text) > remainingChars {
			continue
		}
		metaCopy := make(map[string]any, len(r.Metadata)+1)
		for k, v := range r.Metadata {
			metaCopy[k] = v
		}
		metaCopy["retrieval_path"] = "tree_hybrid_anchor"
		anchor := r
		anchor.Metadata = metaCopy
		out = append(out, anchor)
		coveredTexts = append(coveredTexts, sectionText{source: src, text: anchor.Text})
		remainingChars -= len(anchor.Text)
		added++
	}
	return out
}

// markTreeFallback clones each result's Metadata and annotates it with
// retrieval_path="fallback_hybrid" and tree_fallback_reason so callers and
// benchmarks can distinguish tree-navigated answers from Stage 1 fallbacks.
func markTreeFallback(results []SearchResult, reason string) []SearchResult {
	if len(results) == 0 {
		return results
	}
	out := make([]SearchResult, len(results))
	for i, r := range results {
		metaCopy := make(map[string]any, len(r.Metadata)+2)
		for k, v := range r.Metadata {
			metaCopy[k] = v
		}
		metaCopy["retrieval_path"] = "fallback_hybrid"
		metaCopy["tree_fallback_reason"] = reason
		r.Metadata = metaCopy
		out[i] = r
	}
	return out
}

// AskWithTreeSearch performs two-stage hybrid + tree-search RAG and returns
// the answer, the grounded passages used, and the LLM's tree section choices.
func (c *LeannChat) AskWithTreeSearch(ctx context.Context, question string, cfg TreeSearchConfig, opts ...SearchOption) (string, []SearchResult, []TreeSectionChoice, error) {
	results, choices, err := c.TreeSearchSelect(ctx, question, cfg, opts...)
	if err != nil {
		return "", nil, nil, err
	}
	c.notifyResults(results)

	messages := c.buildRAGMessages(question, results)
	answer, err := c.chat(ctx, messages)
	if err != nil {
		return "", nil, choices, fmt.Errorf("chat: %w", err)
	}

	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: answer},
	)
	return answer, results, choices, nil
}

// AskStreamWithTreeSearch performs two-stage hybrid + tree-search RAG and
// streams the final grounded answer token-by-token through callback.
func (c *LeannChat) AskStreamWithTreeSearch(ctx context.Context, question string, cfg TreeSearchConfig, callback StreamCallback, opts ...SearchOption) ([]SearchResult, []TreeSectionChoice, error) {
	results, choices, err := c.TreeSearchSelect(ctx, question, cfg, opts...)
	if err != nil {
		return nil, nil, err
	}
	c.notifyResults(results)

	messages := c.buildRAGMessages(question, results)
	var fullAnswer strings.Builder
	wrappedCB := func(token string) {
		fullAnswer.WriteString(token)
		callback(token)
	}
	if err := c.chatStream(ctx, messages, wrappedCB); err != nil {
		return nil, choices, fmt.Errorf("chat stream: %w", err)
	}

	c.history = append(c.history,
		ChatMessage{Role: "user", Content: question},
		ChatMessage{Role: "assistant", Content: fullAnswer.String()},
	)
	return results, choices, nil
}

func (c *LeannChat) buildRAGMessages(question string, results []SearchResult) []ChatMessage {
	var contextParts []string
	for i, r := range results {
		contextParts = append(contextParts, c.formatResult(r, i+1))
	}
	contextText := strings.Join(contextParts, "\n\n")
	userPrompt := fmt.Sprintf("Context:\n%s\n\nQuestion: %s\n\nAnswer based on the context above:", contextText, question)

	messages := []ChatMessage{
		{Role: "system", Content: c.config.SystemPrompt},
	}
	if c.memoryContext != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: c.memoryContext,
		})
	}
	if c.sessionSummary != "" {
		messages = append(messages, ChatMessage{
			Role:    "system",
			Content: "Summary of earlier conversation: " + c.sessionSummary,
		})
	}
	messages = append(messages, c.trimmedHistory()...)
	messages = append(messages, ChatMessage{Role: "user", Content: userPrompt})
	return messages
}

func resultSourcePath(r SearchResult) string {
	if r.Metadata == nil {
		return ""
	}
	for _, k := range []string{"source", "file", "path"} {
		if v, ok := r.Metadata[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func matchTreeDoc(docs []TreeSearchDoc, path string) *TreeSearchDoc {
	if len(docs) == 1 && path == "" {
		return &docs[0]
	}
	pLower := strings.ToLower(strings.TrimSpace(path))
	for i := range docs {
		if strings.EqualFold(docs[i].name(), strings.TrimSpace(path)) {
			return &docs[i]
		}
	}
	for i := range docs {
		if strings.EqualFold(docs[i].Path, path) {
			return &docs[i]
		}
	}
	if pLower != "" {
		for i := range docs {
			if strings.HasSuffix(strings.ToLower(docs[i].Path), pLower) ||
				strings.HasSuffix(pLower, strings.ToLower(docs[i].Path)) {
				return &docs[i]
			}
		}
	}
	if len(docs) == 1 {
		return &docs[0]
	}
	return nil
}

// cachedDocLoader returns loadTreeSearchDoc with every document read once.
func cachedDocLoader(ctx context.Context, cfg TreeSearchConfig) func(docRef) (string, bool) {
	loaded := make(map[docRef]string)
	return func(doc docRef) (string, bool) {
		t, seen := loaded[doc]
		if !seen {
			t, _ = loadTreeSearchDoc(ctx, cfg, doc)
			loaded[doc] = t
		}
		return t, t != ""
	}
}

// loadTreeSearchDoc returns the full text of doc: the text stored in its
// index, else the file under the source directory of that index.
func loadTreeSearchDoc(ctx context.Context, cfg TreeSearchConfig, doc docRef) (string, bool) {
	source := doc.source
	names := doc.scope(cfg.IndexNames)
	if cfg.LoadDocument != nil {
		return cfg.LoadDocument(ctx, source)
	}
	dirFor := func(idx string) string {
		if cfg.IndexDirs != nil {
			if d := cfg.IndexDirs[idx]; d != "" {
				return d
			}
		}
		return cfg.IndexDir
	}
	// 1. Check stored extracted document text (PDF/DOCX/Office) across active indexes.
	for _, idx := range names {
		idx = strings.TrimSpace(idx)
		if idx == "" {
			continue
		}
		dir := dirFor(idx)
		if dir == "" {
			continue
		}
		if text, _, found, err := StoredDocumentText(ctx, dir, idx, source); err == nil && found && text != "" {
			return text, true
		}
	}
	// 2. An absolute source names its file.
	if filepath.IsAbs(source) {
		if data, err := os.ReadFile(source); err == nil && len(data) > 0 {
			return textenc.Decode(data), true
		}
		return "", false
	}
	// 3. A relative one is relative to the index's recorded SourceDir.
	sourceDirKnown := false
	for _, idx := range names {
		idx = strings.TrimSpace(idx)
		if idx == "" {
			continue
		}
		dir := dirFor(idx)
		if dir == "" {
			continue
		}
		for _, metaPath := range []string{
			filepath.Join(dir, idx, idx+".meta.json"),
			filepath.Join(dir, idx+".meta.json"),
		} {
			raw, err := os.ReadFile(metaPath)
			if err != nil {
				continue
			}
			var meta IndexMeta
			if json.Unmarshal(raw, &meta) == nil && meta.SourceDir != "" {
				sourceDirKnown = true
				candidate := filepath.Join(meta.SourceDir, source)
				if data, err := os.ReadFile(candidate); err == nil && len(data) > 0 {
					return textenc.Decode(data), true
				}
			}
		}
	}
	// 4. Relative to the working directory only when no index says where its
	// files are: otherwise the README.md of whatever directory the command
	// runs in would stand in for the indexed one.
	if !sourceDirKnown {
		if data, err := os.ReadFile(source); err == nil && len(data) > 0 {
			return textenc.Decode(data), true
		}
	}
	return "", false
}
