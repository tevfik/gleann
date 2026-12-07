package mcp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Reading documents (PDF, scans, office files, recordings) through the index.
//
// The raw bytes of such a file are useless to an agent, and a one-page scan is
// over a hundred thousand tokens of binary. What the agent needs is the text
// the index extracted from it. gleann_read and gleann_read_full_document
// therefore serve that text for a binary file, and never the bytes.

const (
	// docReadBudgetTokens caps one read of an extracted document; the reply
	// says how to continue.
	docReadBudgetTokens = 6000
	// maxIngestFileBytes is the largest file gleann_sync accepts when an agent
	// asks it to convert one document.
	maxIngestFileBytes = 512 << 20
)

// docRef is a path as an index sees it: the index that holds the file's source
// directory, the slash-form source name the index stores, and the resolved
// absolute path on disk.
type docRef struct {
	Index  string
	Source string
	Full   string
}

// docIndexAllowed applies the access rules of acquireSearcher to an index: it
// must be exposed to MCP and match GLEANN_TAGS when that is set.
func docIndexAllowed(meta *gleann.IndexMeta) error {
	if !meta.IsMCPExposed() {
		return fmt.Errorf("access denied: index %q is private and not exposed to MCP", meta.Name)
	}
	if tagEnv := os.Getenv("GLEANN_TAGS"); tagEnv != "" {
		for _, t := range strings.Split(tagEnv, ",") {
			if meta.HasTag(t) {
				return nil
			}
		}
		return fmt.Errorf("access denied: index %q does not match required tags (%s)", meta.Name, tagEnv)
	}
	return nil
}

// docIndexes returns the indexes a document tool may look at: the named one
// (refused when private, unknown or filtered out), or the resolved index
// followed by every other index exposed to MCP.
func (s *Server) docIndexes(explicit string) ([]gleann.IndexMeta, error) {
	if explicit != "" {
		if err := gleann.ValidateName(explicit); err != nil {
			return nil, err
		}
		meta, err := gleann.GetIndexMeta(s.config.IndexDir, explicit)
		if err != nil {
			return nil, fmt.Errorf("index %q not found (use gleann_list to see available indexes)", explicit)
		}
		if err := docIndexAllowed(meta); err != nil {
			return nil, err
		}
		return []gleann.IndexMeta{*meta}, nil
	}
	var out []gleann.IndexMeta
	seen := map[string]bool{}
	add := func(m *gleann.IndexMeta) {
		if m != nil && !seen[m.Name] && docIndexAllowed(m) == nil {
			seen[m.Name] = true
			out = append(out, *m)
		}
	}
	if name := s.resolveIndexName(); name != "" {
		if m, err := gleann.GetIndexMeta(s.config.IndexDir, name); err == nil {
			add(m)
		}
	}
	if all, err := gleann.ListIndexes(s.config.IndexDir); err == nil {
		for i := range all {
			add(&all[i])
		}
	}
	return out, nil
}

// locateDocs maps a client path to the (index, source) pairs whose source
// directory contains it. The path is checked with containedSourcePath and the
// source name is derived from the resolved path and the resolved source
// directory, so symlinks and short names cannot make a lookup escape or miss.
func locateDocs(path string, metas []gleann.IndexMeta) []docRef {
	var refs []docRef
	for _, m := range metas {
		full, ok := containedSourcePath(m.SourceDir, path)
		if !ok {
			continue
		}
		root, err := pathpolicy.Resolve(m.SourceDir)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(root, full)
		if err != nil || rel == "." || !filepath.IsLocal(rel) {
			continue
		}
		refs = append(refs, docRef{Index: m.Name, Source: filepath.ToSlash(rel), Full: full})
	}
	return refs
}

// isBinaryOnDisk reports whether the file behind ref is binary. A file that is
// gone from disk counts as binary when its type is a converted one, so an
// indexed recording that was moved away still reads from the index.
func isBinaryOnDisk(full string) bool {
	if _, err := os.Stat(full); err != nil {
		return gleann.IsConvertibleDocument(full)
	}
	bin, err := gleann.IsBinaryFile(full)
	return err == nil && bin
}

// notIndexedMessage explains, in plain words, why a binary file cannot be
// read and how to get its text.
func (s *Server) notIndexedMessage(ref docRef, indexed bool) string {
	kind := "binary"
	if c := gleann.DocumentCategory(ref.Full); c != "" {
		kind = c
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s is a %s file and gleann has no extracted text for it, so it cannot be read as text (the raw bytes are never returned). ", ref.Source, kind)
	switch {
	case indexed:
		b.WriteString("It is in the index, but its conversion produced no text (an unreadable scan, a silent recording, or a missing converter plugin). ")
	case s.docIngestEnabled() && gleann.IsConvertibleDocument(ref.Full):
		fmt.Fprintf(&b, "It is not indexed yet: call gleann_sync with index=%q and files=[%q] to convert and index it, then read it again. ", ref.Index, ref.Source)
	default:
		b.WriteString("It is not indexed. ")
	}
	b.WriteString("Use gleann_search to look for content that is already indexed.")
	return b.String()
}

// indexedDocument looks the located refs up in their indexes. For the first
// binary file with stored text it returns that text; when a binary file has no
// text it returns blocked (the message for the agent). Neither is set for text
// files and for paths no index holds, which the caller reads from disk.
func (s *Server) indexedDocument(ctx context.Context, refs []docRef) (text string, info gleann.DocumentInfo, ref docRef, blocked string, ok bool) {
	for _, r := range refs {
		if !isBinaryOnDisk(r.Full) {
			continue
		}
		t, inf, found, err := gleann.StoredDocumentText(ctx, s.config.IndexDir, r.Index, r.Source)
		if err != nil {
			// An index in the old store format or a damaged one has no document
			// text; the file is still binary, so it must not be read raw.
			if blocked == "" {
				blocked = s.notIndexedMessage(r, false)
			}
			continue
		}
		if found {
			return t, inf, r, "", true
		}
		if blocked == "" {
			blocked = s.notIndexedMessage(r, inf.Indexed)
		}
	}
	return "", gleann.DocumentInfo{}, docRef{}, blocked, false
}

// renderDocument applies a read mode to extracted text and wraps it with a
// header. Modes that need a source file (signatures, reference) show the
// outline instead; the reply is capped at docReadBudgetTokens.
func (s *Server) renderDocument(source string, text string, info gleann.DocumentInfo, modeStr, lineRanges, query string, maxLines int) *mcp.CallToolResult {
	mode := gleann.ReadMode(modeStr)
	switch mode {
	case gleann.ReadModeSignatures, gleann.ReadModeReference:
		mode = gleann.ReadModeMap
	case gleann.ReadModeAuto:
		mode = gleann.ReadModeFull
	}
	var out string
	if mode == gleann.ReadModeMap {
		out = gleann.DocumentOutline(text)
	} else {
		var err error
		out, err = gleann.ReadContentWithMode(source, text, gleann.ReadModeOptions{
			Mode: mode, LineRanges: lineRanges, TaskQuery: query, MaxLines: maxLines,
		})
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("read error: %v", err))
		}
	}
	s.recordGain(gleann.EstimateTokens(text), gleann.EstimateTokens(out))

	capped, shown, total, truncated := capDocumentText(out, docReadBudgetTokens)
	if truncated {
		if mode == gleann.ReadModeFull && maxLines == 0 {
			capped += fmt.Sprintf("\n[truncated: showing lines 1-%d of %d; continue with mode=lines lines='%d:%d', or use mode=map for the outline or mode=task with a query]\n",
				shown, total, shown+1, min(total, shown+shown))
		} else {
			capped += fmt.Sprintf("\n[truncated at ~%d tokens: narrow it with mode=lines (line numbers count the extracted text) or a more specific query]\n", docReadBudgetTokens)
		}
	}
	header := fmt.Sprintf("# %s (extracted text, mode=%s, %s, ~%d tokens)\n", source, mode, info.Method, gleann.EstimateTokens(capped))
	return mcp.NewToolResultText(header + capped)
}

// capDocumentText keeps the leading lines of s that fit in budget tokens (at
// least one line). It returns the kept text, how many lines were kept, the
// total number of lines, and whether anything was cut.
func capDocumentText(s string, budget int) (kept string, shown, total int, truncated bool) {
	lines := strings.Split(s, "\n")
	total = len(lines)
	if gleann.EstimateTokens(s) <= budget {
		return s, total, total, false
	}
	used := 0
	for i, l := range lines {
		used += gleann.EstimateTokens(l) + 1
		if used > budget && i > 0 {
			return strings.Join(lines[:i], "\n"), i, total, true
		}
	}
	return s, total, total, false
}

// docIngestEnabled reports whether an agent may ask gleann_sync to convert
// documents (Config.DisableDocIngest and GLEANN_MCP_DOC_INGEST=off turn it off).
func (s *Server) docIngestEnabled() bool {
	return !s.docIngestOff
}
