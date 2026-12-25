package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/indexadmin"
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

// docIndexAllowed applies the access rules to an index: it must be the one the
// client is pinned to, if any, be exposed to MCP and match GLEANN_TAGS when
// that is set. Under GLEANN_TAGS every refusal reads the same.
func docIndexAllowed(ctx context.Context, meta *gleann.IndexMeta) error {
	if err := clientpin.FromContext(ctx).Check(meta.Name); err != nil {
		return fmt.Errorf("%w%s", indexadmin.ErrAccessDenied, strings.TrimPrefix(err.Error(), indexadmin.ErrAccessDenied.Error()))
	}
	allowed := indexadmin.AllowedTags()
	if len(allowed) > 0 && !(meta.IsMCPExposed() && meta.HasAnyTag(allowed)) {
		return indexadmin.ErrIndexForbidden(meta.Name)
	}
	if !meta.IsMCPExposed() {
		return fmt.Errorf("%w: index %q is private and not exposed to MCP", indexadmin.ErrAccessDenied, meta.Name)
	}
	return nil
}

// indexMetaFor reads the metadata of the index a client names and checks it
// with docIndexAllowed. An index that is missing or cannot be read gives the
// error of GetIndexMeta, except under GLEANN_TAGS: there it is refused like one
// of another group, so the client cannot find out which names exist.
func indexMetaFor(ctx context.Context, dir, indexName string) (*gleann.IndexMeta, error) {
	if err := clientpin.FromContext(ctx).Check(indexName); err != nil {
		return nil, fmt.Errorf("%w%s", indexadmin.ErrAccessDenied, strings.TrimPrefix(err.Error(), indexadmin.ErrAccessDenied.Error()))
	}
	meta, err := gleann.GetIndexMeta(dir, indexName)
	if err != nil {
		if len(indexadmin.AllowedTags()) == 0 {
			return nil, err
		}
		if !indexadmin.IndexMissing(err) {
			log.Printf("access check for index %q: %v", indexName, err)
		}
		return nil, indexadmin.ErrIndexForbidden(indexName)
	}
	if err := docIndexAllowed(ctx, meta); err != nil {
		return nil, err
	}
	return meta, nil
}

func (s *Server) accessDir() string {
	if s.config.IndexDir == "" && s.gPool != nil {
		return s.gPool.dir
	}
	return s.config.IndexDir
}

// authorizeIndex verifies that indexName is valid, exists in IndexDir and may
// be used by the client (see docIndexAllowed).
func (s *Server) authorizeIndex(ctx context.Context, indexName string) (*gleann.IndexMeta, error) {
	if err := gleann.ValidateName(indexName); err != nil {
		return nil, err
	}
	return indexMetaFor(ctx, s.accessDir(), indexName)
}

// authorizeIndexIfPresent is authorizeIndex that accepts an index without
// metadata when GLEANN_TAGS is not set (used by graph/KG handlers whose pools
// may also run on standalone or mock stores).
func (s *Server) authorizeIndexIfPresent(ctx context.Context, indexName string) error {
	_, err := s.authorizeIndex(ctx, indexName)
	if err == nil || errors.Is(err, indexadmin.ErrAccessDenied) || gleann.ValidateName(indexName) != nil {
		return err
	}
	return nil
}

// authorizeIndexCreate checks a request that creates the index, or writes it
// when it exists. Metadata that cannot be read is not a missing index: whether
// the client may write that index is unknown, so it is refused.
func (s *Server) authorizeIndexCreate(ctx context.Context, indexName string) error {
	dir := s.currentConfig().IndexDir
	_, err := indexMetaFor(ctx, dir, indexName)
	if err == nil || clientpin.FromContext(ctx).Check(indexName) != nil {
		return err
	}
	if _, merr := gleann.GetIndexMeta(dir, indexName); indexadmin.IndexMissing(merr) {
		return nil
	}
	if errors.Is(err, indexadmin.ErrAccessDenied) {
		return err
	}
	return fmt.Errorf("the metadata of index %q cannot be read; rebuild it with `gleann index rebuild %s --docs <dir>`", indexName, indexName)
}

// newIndexTags returns the tags a new index gets: under GLEANN_TAGS an
// untagged one would be out of reach of the client that made it. With one
// allowed tag that is the tag; with several nothing says which one is meant,
// and setting all of them would show the index to every group, so it is
// refused.
func newIndexTags(indexName string) ([]string, error) {
	tags := dedupStrings(gleann.NormalizeTags(indexadmin.AllowedTags()))
	if len(tags) > 1 {
		return nil, fmt.Errorf("cannot create index %q here: this server is restricted to several tags (GLEANN_TAGS=%s) and a new index needs one of them; ask the user to run `gleann index build %s --docs <dir> --tag <tag>`", indexName, strings.Join(tags, ","), indexName)
	}
	return tags, nil
}

// docIndexes returns the indexes a document tool may look at: the named one
// (refused when private, unknown or filtered out), or the resolved index
// followed by every other index exposed to MCP.
func (s *Server) docIndexes(ctx context.Context, explicit string) ([]gleann.IndexMeta, error) {
	dir := s.currentConfig().IndexDir
	if explicit != "" {
		if err := gleann.ValidateName(explicit); err != nil {
			return nil, err
		}
		meta, err := indexMetaFor(ctx, dir, explicit)
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			return nil, err
		}
		if err != nil {
			return nil, fmt.Errorf("index %q not found (%s)", explicit, s.listIndexHint())
		}
		return []gleann.IndexMeta{*meta}, nil
	}
	var out []gleann.IndexMeta
	seen := map[string]bool{}
	add := func(m *gleann.IndexMeta) {
		if m != nil && !seen[m.Name] && docIndexAllowed(ctx, m) == nil {
			seen[m.Name] = true
			out = append(out, *m)
		}
	}
	if name := s.resolveIndexNameCtx(ctx); name != "" {
		if m, err := gleann.GetIndexMeta(dir, name); err == nil {
			add(m)
		}
	}
	if all, err := gleann.ListIndexes(dir); err == nil {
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
		// The name as written first (a symlink inside the source directory is
		// indexed under its own name), then the resolved target's.
		for _, name := range gleann.DocumentSourceNames(m.SourceDir, path) {
			refs = append(refs, docRef{Index: m.Name, Source: name, Full: full})
		}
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
	here := "" // the first file that exists; one of the same path elsewhere is another document
	for _, r := range refs {
		if here != "" && r.Full != here {
			continue
		}
		if _, err := os.Stat(r.Full); err == nil {
			here = r.Full
		}
		if !isBinaryOnDisk(r.Full) {
			continue
		}
		t, inf, found, err := gleann.StoredDocumentText(ctx, s.config.IndexDir, r.Index, r.Source)
		if err != nil {
			// An index in the old store format or a damaged one has no document
			// text; the file is still binary, so it must not be read raw.
			if gleann.IsStoreBusy(err) {
				blocked = fmt.Sprintf("%s is a binary file and index %q is busy (a build or sync holds its database), so its text cannot be read right now. Retry in a moment; do not start a conversion.", r.Source, r.Index)
				continue
			}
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
// header; the reply is capped at docReadBudgetTokens (gleann.ReadDocumentText).
func (s *Server) renderDocument(source string, text string, info gleann.DocumentInfo, modeStr, lineRanges, query string, maxLines int) *mcp.CallToolResult {
	out, mode, note, err := gleann.ReadDocumentText(source, text, gleann.ReadMode(modeStr), lineRanges, query, maxLines, docReadBudgetTokens)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("read error: %v", err))
	}
	s.recordGain(gleann.EstimateTokens(text), gleann.EstimateTokens(out))
	if note != "" {
		out += "\n" + note + "\n"
	}
	header := fmt.Sprintf("# %s (extracted text, mode=%s, %s, ~%d tokens)\n", source, mode, info.Method, gleann.EstimateTokens(out))
	return mcp.NewToolResultText(header + out)
}

func (s *Server) renderDocumentSection(source, fullText, method, sectionRef string, maxLines int) *mcp.CallToolResult {
	sec, err := gleann.ExtractMarkdownSection(fullText, sectionRef)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("section read error: %v", err))
	}
	return s.renderExtractedSection(source, method, sec, maxLines)
}

// renderExtractedSection renders an already resolved section (doc_nodes or
// disk parsed) with the same line/token limits and header.
func (s *Server) renderExtractedSection(source, method string, sec *gleann.ExtractedSection, maxLines int) *mcp.CallToolResult {
	if sec == nil {
		return mcp.NewToolResultError("section read error: no section")
	}
	body := sec.Text
	if maxLines > 0 {
		if ls := strings.Split(body, "\n"); len(ls) > maxLines {
			body = strings.Join(ls[:maxLines], "\n") + fmt.Sprintf("\n... (%d more lines truncated)", len(ls)-maxLines)
		}
	}
	out, note := gleann.LimitTokens(body, docReadBudgetTokens)
	s.recordGain(gleann.EstimateTokens(body), gleann.EstimateTokens(out))
	if note != "" {
		out += "\n" + note + "\n"
	}
	pageInfo := ""
	if sec.StartPage > 0 {
		if sec.EndPage > sec.StartPage {
			pageInfo = fmt.Sprintf(", p. %d-%d", sec.StartPage, sec.EndPage)
		} else {
			pageInfo = fmt.Sprintf(", p. %d", sec.StartPage)
		}
	}
	header := fmt.Sprintf("# %s (section=%s %q%s, %s, ~%d tokens)\n", source, sec.ID, sec.Title, pageInfo, method, gleann.EstimateTokens(out))
	return mcp.NewToolResultText(header + out)
}

// docIngestEnabled reports whether an agent may ask gleann_sync to convert
// documents (Config.DisableDocIngest or GLEANN_MCP_DOC_INGEST=off turns it off).
func (s *Server) docIngestEnabled() bool {
	return !s.docIngestOff
}

// ── gleann_doc_info ───────────────────────────────────────────────────────

func (s *Server) buildDocInfoTool() mcp.Tool {
	return mcp.NewTool("gleann_doc_info",
		mcp.WithDescription("Say what an indexed document is, or list the documents of an index. "+
			"With path: type, how its text was obtained (text layer, OCR, speech-to-text, office conversion, plain), size, passages, pages, title, "+
			"plugin, when it was indexed, and whether the file changed since; a file that is not indexed yet comes back with the gleann_sync call that converts it. "+
			"Without path: a paginated list of the converted documents (PDFs, scans, DOCX/PPTX/XLSX files, audio and video recordings, images), "+
			"filterable by type and path prefix. Use it to find recordings and scans that grep cannot see into; read their text with gleann_read."),
		mcp.WithString("path", mcp.Description("Document path, absolute or relative to an indexed source directory. Omit to list documents.")),
		mcp.WithString("index", mcp.Description("Index name. Defaults to the index of the current workspace.")),
		mcp.WithString("type", mcp.Description("List filter: 'converted' (default: PDF, office, audio, video, image), 'all' (every indexed file), a category ('pdf', 'office', 'audio', 'video', 'image') or one extension such as 'docx'.")),
		mcp.WithString("prefix", mcp.Description("List filter: only paths below this prefix, e.g. 'reports/2024/'.")),
		mcp.WithNumber("limit", mcp.Description("List page size (default 50, max 200).")),
		mcp.WithNumber("offset", mcp.Description("List offset for the next page (default 0).")),
		mcp.WithString("format", mcp.Description("'text' (default) or 'json'."), mcp.Enum("text", "json")),
	)
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

// docListIndex picks the index a listing runs on: the named one, else the
// resolved workspace index (never leaking an unrelated project's index).
func (s *Server) docListIndex(ctx context.Context, metas []gleann.IndexMeta, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if name := s.resolveIndexNameCtx(ctx); name != "" {
		for _, m := range metas {
			if m.Name == name {
				return name, nil
			}
		}
	}
	var names []string
	for _, m := range metas {
		names = append(names, m.Name)
	}
	if len(names) == 0 {
		return "", fmt.Errorf("no index is available to MCP (build one with gleann index build, or %s)", s.listIndexHint())
	}
	return "", fmt.Errorf("several indexes are available (%s): pass index", strings.Join(names, ", "))
}

func (s *Server) handleDocInfo(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	path := strings.TrimSpace(request.GetString("path", ""))
	explicit := strings.TrimSpace(request.GetString("index", ""))
	asJSON := request.GetString("format", "text") == "json"

	metas, err := s.docIndexes(ctx, explicit)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if path != "" {
		return s.docInfoOne(ctx, metas, path, asJSON), nil
	}

	index, err := s.docListIndex(ctx, metas, explicit)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	typ := request.GetString("type", "")
	prefix := request.GetString("prefix", "")
	limit := int(request.GetFloat("limit", 0))
	offset := int(request.GetFloat("offset", 0))
	docs, total, err := gleann.ListStoredDocuments(ctx, s.config.IndexDir, index, gleann.DocumentFilter{Prefix: prefix, Type: typ}, limit, offset)
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("listing documents of index %q: %v", index, err)), nil
	}
	if limit == 0 {
		limit = 50
	}
	if asJSON {
		if docs == nil {
			docs = []gleann.DocumentInfo{}
		}
		data, _ := json.MarshalIndent(map[string]any{"index": index, "total": total, "offset": offset, "limit": limit, "documents": docs}, "", "  ")
		return mcp.NewToolResultText(string(data)), nil
	}
	var b strings.Builder
	filter := typ
	if filter == "" {
		filter = "converted"
	}
	fmt.Fprintf(&b, "Documents in index %q (type=%s", index, filter)
	if prefix != "" {
		fmt.Fprintf(&b, ", prefix=%q", prefix)
	}
	fmt.Fprintf(&b, "): %d total", total)
	if len(docs) > 0 {
		fmt.Fprintf(&b, ", showing %d-%d", offset+1, offset+len(docs))
	}
	b.WriteString("\n")
	for _, d := range docs {
		fmt.Fprintf(&b, "- %s [%s] %s", d.Source, d.Type, d.Method)
		if d.HasText {
			fmt.Fprintf(&b, "; %d passages", d.Passages)
		}
		if d.Pages > 0 {
			fmt.Fprintf(&b, "; %d pages", d.Pages)
		}
		if d.SizeBytes > 0 {
			fmt.Fprintf(&b, "; %s", humanBytes(d.SizeBytes))
		}
		if d.IndexedAt != "" {
			fmt.Fprintf(&b, "; indexed %s", d.IndexedAt)
		}
		b.WriteString("\n")
	}
	if offset+len(docs) < total {
		fmt.Fprintf(&b, "More: call again with offset=%d.\n", offset+len(docs))
	}
	if len(docs) == 0 {
		b.WriteString("Nothing matches. Files that were never indexed are not listed: ask gleann_doc_info with a path, or convert one with gleann_sync (files=[...]).\n")
	}
	b.WriteString("Read a document's text with gleann_read path=<source>.\n")
	return mcp.NewToolResultText(b.String()), nil
}

// docInfoOne answers gleann_doc_info for one path.
func (s *Server) docInfoOne(ctx context.Context, metas []gleann.IndexMeta, path string, asJSON bool) *mcp.CallToolResult {
	refs := locateDocs(path, metas)
	if len(refs) == 0 {
		return mcp.NewToolResultError(fmt.Sprintf("%s is not inside the source directory of any index available to gleann, so nothing is known about it and gleann will not read or convert it.", path))
	}
	var (
		ref   docRef
		info  gleann.DocumentInfo
		found bool
	)
	busy := false
	for _, r := range refs {
		inf, ok, err := gleann.StoredDocumentInfo(ctx, s.config.IndexDir, r.Index, r.Source)
		if err != nil {
			busy = busy || gleann.IsStoreBusy(err)
			continue
		}
		if ok {
			ref, info, found = r, inf, true
			break
		}
	}
	if !found {
		ref = refs[0]
		if busy {
			return mcp.NewToolResultError(fmt.Sprintf("index %q is busy (a build or sync holds its database), so nothing can be said about %s right now. Retry in a moment.", ref.Index, ref.Source))
		}
	}

	st, statErr := os.Stat(ref.Full)
	onDisk := statErr == nil && !st.IsDir()
	stale := ""
	if found && onDisk {
		if info.SizeBytes != 0 && st.Size() != info.SizeBytes || info.MtimeNS != 0 && st.ModTime().UnixNano() != info.MtimeNS {
			stale = "the file changed since it was indexed"
		}
	}
	syncHint := ""
	if s.docIngestEnabled() && gleann.IsConvertibleDocument(ref.Full) && onDisk {
		syncHint = fmt.Sprintf("gleann_sync with index=%q and files=[%q]", ref.Index, ref.Source)
	}

	if asJSON {
		out := map[string]any{"index": ref.Index, "indexed": found, "on_disk": onDisk}
		if found {
			out["document"] = info
		} else {
			out["source"] = ref.Source
		}
		if stale != "" {
			out["stale"] = true
		}
		if syncHint != "" && (!found || stale != "") {
			out["sync"] = syncHint
		}
		data, _ := json.MarshalIndent(out, "", "  ")
		return mcp.NewToolResultText(string(data))
	}

	var b strings.Builder
	fmt.Fprintf(&b, "source: %s\nindex: %s\n", ref.Source, ref.Index)
	typ := strings.TrimPrefix(strings.ToLower(filepath.Ext(ref.Source)), ".")
	if !found {
		fmt.Fprintf(&b, "type: %s\nindexed: no\n", typ)
		switch {
		case !onDisk:
			b.WriteString("The file does not exist on disk and the index knows nothing about it.\n")
		case syncHint != "":
			fmt.Fprintf(&b, "Its content is not readable yet. Convert and index it with %s, then read it with gleann_read (long conversions run in the background; call gleann_sync again to see the progress).\n", syncHint)
		case gleann.IsConvertibleDocument(ref.Full):
			b.WriteString("It is not indexed, and indexing documents through MCP is switched off on this server.\n")
		default:
			b.WriteString("It is not indexed. Plain text files are read directly with gleann_read.\n")
		}
		return mcp.NewToolResultText(b.String())
	}

	if info.Category != "" {
		fmt.Fprintf(&b, "type: %s (%s)\n", info.Type, info.Category)
	} else {
		fmt.Fprintf(&b, "type: %s\n", info.Type)
	}
	if info.HasText {
		fmt.Fprintf(&b, "indexed: yes, %d passages, %s of text\n", info.Passages, humanBytes(int64(info.Chars)))
	} else {
		b.WriteString("indexed: yes, but no text was extracted from it\n")
	}
	fmt.Fprintf(&b, "text obtained by: %s\n", info.Method)
	if info.Extractor != "" {
		fmt.Fprintf(&b, "extractor: %s\n", info.Extractor)
	} else if info.HasText {
		b.WriteString("extractor: unknown (indexed before this was recorded)\n")
	}
	if info.Plugin != "" {
		if info.PluginVersion != "" {
			fmt.Fprintf(&b, "plugin: %s %s\n", info.Plugin, info.PluginVersion)
		} else {
			fmt.Fprintf(&b, "plugin: %s\n", info.Plugin)
		}
	}
	if info.Title != "" {
		fmt.Fprintf(&b, "title: %s\n", info.Title)
	}
	if info.Format != "" {
		fmt.Fprintf(&b, "format: %s\n", info.Format)
	}
	if info.Pages > 0 {
		fmt.Fprintf(&b, "pages: %d\n", info.Pages)
	} else if info.Category == gleann.DocCategoryPDF || info.Category == gleann.DocCategoryOffice {
		b.WriteString("pages: unknown\n")
	}
	if info.Category == gleann.DocCategoryAudio || info.Category == gleann.DocCategoryVideo {
		b.WriteString("duration, language: not recorded by the index\n")
	}
	if info.SizeBytes > 0 {
		fmt.Fprintf(&b, "size: %s (%d bytes)\n", humanBytes(info.SizeBytes), info.SizeBytes)
	}
	if info.IndexedAt != "" {
		fmt.Fprintf(&b, "indexed at: %s\n", info.IndexedAt)
	}
	switch {
	case !onDisk:
		b.WriteString("file: no longer on disk (the indexed text can still be read)\n")
	case stale != "":
		fmt.Fprintf(&b, "status: stale, %s.", stale)
		if syncHint != "" {
			fmt.Fprintf(&b, " Refresh it with %s.", syncHint)
		}
		b.WriteString("\n")
	default:
		b.WriteString("status: up to date\n")
	}
	if info.HasText {
		fmt.Fprintf(&b, "read it with: gleann_read path=%q (mode=map for headings and pages, mode=task query=... for the relevant part)\n", ref.Source)
	}
	return mcp.NewToolResultText(b.String())
}

// checkDocumentFiles looks at the files of a gleann_sync call (already known to
// lie inside docsDir). It returns the converted-document files among them as
// source-relative slash paths, or a message when document ingestion is refused:
// switched off, or a file over maxIngestFileBytes.
func (s *Server) checkDocumentFiles(docsDir string, files []string) (docFiles []string, refusal string) {
	for _, f := range files {
		if !gleann.IsConvertibleDocument(f) {
			continue
		}
		cand := f
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(docsDir, cand)
		}
		if !s.docIngestEnabled() {
			return nil, "converting documents through MCP is switched off on this server (GLEANN_MCP_DOC_INGEST=off); ask the user to run `gleann index sync` instead."
		}
		limit := int64(maxIngestFileBytes)
		if s.maxIngestBytes > 0 {
			limit = s.maxIngestBytes
		}
		if st, err := os.Stat(cand); err == nil && st.Size() > limit {
			return nil, fmt.Sprintf("%s is %s, over the %s limit for converting one document through MCP; ask the user to run `gleann index sync` for it.", f, humanBytes(st.Size()), humanBytes(limit))
		}
		// The source name the index stores: the path relative to the source
		// directory as written (what indexing.Sync records).
		names := gleann.DocumentSourceNames(docsDir, f)
		if len(names) == 0 {
			return nil, fmt.Sprintf("%s is not inside the index's source directory", f)
		}
		docFiles = append(docFiles, names[0])
	}
	return docFiles, ""
}

// addDocumentNote tells the agent, after a sync that converted documents, which
// of them are now readable and which produced no text (so a missing or stopped
// plugin, an empty scan or a recording without speech is not mistaken for a
// success).
func (s *Server) addDocumentNote(res map[string]any, index string, docFiles []string) {
	if len(docFiles) == 0 {
		return
	}
	var ready, empty []string
	for _, f := range docFiles {
		info, ok, err := gleann.StoredDocumentInfo(context.Background(), s.config.IndexDir, index, f)
		if err == nil && ok && info.HasText {
			ready = append(ready, f)
		} else {
			empty = append(empty, f)
		}
	}
	if len(ready) > 0 {
		res["readable"] = ready
	}
	if len(empty) > 0 {
		res["no_text"] = empty
		res["documents_note"] = "No text was stored for: " + strings.Join(empty, ", ") +
			". The converter plugin may be missing or not running (see `gleann plugin list` and the sync output above), the file type may not be supported, or the file has no readable content."
	}
}

// sameDir reports whether two directory names resolve to the same place.
func sameDir(a, b string) bool {
	ra, err := pathpolicy.Resolve(a)
	if err != nil {
		return false
	}
	rb, err := pathpolicy.Resolve(b)
	if err != nil {
		return false
	}
	return pathpolicy.Within(ra, rb) && pathpolicy.Within(rb, ra)
}
