package gleann

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/internal/store"
)

// ReadIndexedSection resolves sectionRef (short id, canonical node id or
// heading title) from the index's doc_nodes tree. found is false when the
// index has no document graph or no matching heading, so callers fall back to
// parsing stored/disk text. It never writes to the index.
func ReadIndexedSection(ctx context.Context, indexDir, name, source, sectionRef string) (*ExtractedSection, bool, error) {
	if err := checkPathName(name); err != nil {
		return nil, false, err
	}
	base := filepath.Join(indexDir, name, name)
	if DetectStoreFormat(base) != StoreV2 {
		return nil, false, nil
	}
	var out *ExtractedSection
	found := false
	err := withDocStore(ctx, indexDir, name, "indexed section", func(st *store.Store) error {
		g := graphstore.New(st)
		sec, err := g.SectionText(source, sectionRef)
		if errors.Is(err, graphstore.ErrSectionNotFound) || errors.Is(err, graphstore.ErrDocumentNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		out = &ExtractedSection{
			ID:      sec.ID,
			Title:   sec.Title,
			Level:   sec.Level,
			Summary: sec.Summary,
			Text:    sec.Text,
			Tokens:  sec.Tokens,
		}
		found = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return out, found, nil
}

// IndexedDocumentTOC reads a document's heading tree from doc_nodes in the
// PluginNode shape tree search consumes. found is false when the index has no
// document graph for source.
func IndexedDocumentTOC(ctx context.Context, indexDir, name, source string) ([]PluginNode, bool, error) {
	if err := checkPathName(name); err != nil {
		return nil, false, err
	}
	base := filepath.Join(indexDir, name, name)
	if DetectStoreFormat(base) != StoreV2 {
		return nil, false, nil
	}
	var nodes []PluginNode
	found := false
	err := withDocStore(ctx, indexDir, name, "indexed document toc", func(st *store.Store) error {
		g := graphstore.New(st)
		toc, err := g.DocumentTOC(source)
		if err != nil {
			if errors.Is(err, graphstore.ErrDocumentNotFound) {
				return nil
			}
			return err
		}
		if toc == nil || len(toc.Headings) == 0 {
			return nil
		}
		var add func(h graphstore.Heading)
		add = func(h graphstore.Heading) {
			nodes = append(nodes, PluginNode{
				Type: "Section",
				Data: map[string]any{
					"id":         h.ID,
					"heading":    h.Title,
					"level":      h.Level,
					"summary":    h.Summary,
					"start_char": int(h.StartChar),
					"end_char":   int(h.EndChar),
				},
			})
			for _, c := range h.Children {
				add(c)
			}
		}
		for _, h := range toc.Headings {
			add(h)
		}
		found = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return nodes, found, nil
}

func indexDirFor(indexDir string, indexDirs map[string]string, name string) string {
	if indexDirs != nil {
		if d := indexDirs[name]; d != "" {
			return d
		}
	}
	return indexDir
}

// indexMetaKey is the metadata key under which a search over several indexes
// (MultiSearcher) notes the index a result came from.
const indexMetaKey = "_index"

// resultIndex returns the index a result came from, "" when the search ran
// over a single index. Two indexes can hold the same source path (README.md)
// with different text, so whatever looks up or groups by source needs both.
func resultIndex(r SearchResult) string {
	name, _ := r.Metadata[indexMetaKey].(string)
	return strings.TrimSpace(name)
}

// docRef names one document: a source path within an index.
type docRef struct {
	index  string // "" when the search ran over a single index
	source string
}

func resultDocRef(r SearchResult) docRef {
	return docRef{index: resultIndex(r), source: resultSourcePath(r)}
}

// key is d as a map key or key prefix. Without an index it is the bare source.
func (d docRef) key() string {
	if d.index == "" || d.source == "" {
		return d.source
	}
	return d.index + "\x00" + d.source
}

// tag notes d's index in the metadata of a result derived from d.
func (d docRef) tag(meta map[string]any) map[string]any {
	if d.index != "" {
		meta[indexMetaKey] = d.index
	}
	return meta
}

// scope limits names to d's own index, so its text is never taken from a
// document of the same path in another index.
func (d docRef) scope(names []string) []string {
	if d.index == "" {
		return names
	}
	return []string{d.index}
}

// indexedSectionFromIndexes tries the active indexes for source/ref in order.
func indexedSectionFromIndexes(ctx context.Context, indexDir string, indexNames []string, indexDirs map[string]string, source, ref string) (*ExtractedSection, bool) {
	for _, idx := range indexNames {
		idx = strings.TrimSpace(idx)
		if idx == "" {
			continue
		}
		dir := indexDirFor(indexDir, indexDirs, idx)
		if dir == "" {
			continue
		}
		sec, found, err := ReadIndexedSection(ctx, dir, idx, source, ref)
		if err == nil && found {
			return sec, true
		}
	}
	return nil, false
}

// indexedTOCFromIndexes tries the active indexes for source's doc_nodes TOC.
func indexedTOCFromIndexes(ctx context.Context, indexDir string, indexNames []string, indexDirs map[string]string, source string) ([]PluginNode, bool) {
	for _, idx := range indexNames {
		idx = strings.TrimSpace(idx)
		if idx == "" {
			continue
		}
		dir := indexDirFor(indexDir, indexDirs, idx)
		if dir == "" {
			continue
		}
		nodes, found, err := IndexedDocumentTOC(ctx, dir, idx, source)
		if err == nil && found {
			return nodes, true
		}
	}
	return nil, false
}

// sectionContextFallback builds a chunk-specific SectionContext from passage
// metadata (section_id/section_path/section_title/chunk_index) and the
// document context, for passages without a doc_nodes heading or old rows.
func sectionContextFallback(source, sectionID, sectionNodeID string, md map[string]any, docCtx *DocumentContextData, pid string, chunkNo int) *SectionContext {
	if md != nil {
		if sectionID == "" {
			sectionID, _ = md["section_id"].(string)
		}
		if sectionNodeID == "" {
			sectionNodeID, _ = md["section_node_id"].(string)
		}
	}
	sectionPath, title, level := "", "", 0
	if md != nil {
		sectionPath, _ = md["section_path"].(string)
		title, _ = md["section_title"].(string)
		level = metaInt(md["heading_level"])
		if chunkNo == 0 {
			chunkNo = metaInt(md["chunk_index"])
		}
	}
	if title == "" && sectionPath != "" {
		parts := strings.Split(sectionPath, " > ")
		title = strings.TrimSpace(parts[len(parts)-1])
	}
	if sectionID == "" && sectionNodeID == "" && sectionPath == "" && title == "" {
		return nil
	}
	breadcrumb := ""
	if docCtx != nil {
		var parts []string
		if docCtx.FolderName != "" {
			parts = append(parts, docCtx.FolderName)
		}
		docName := docCtx.Name
		if docName == "" {
			docName = docCtx.RPath
		}
		if docName != "" {
			parts = append(parts, docName)
		}
		if sectionPath != "" {
			parts = append(parts, sectionPath)
		} else if title != "" {
			parts = append(parts, title)
		}
		breadcrumb = strings.Join(parts, " > ")
	} else if sectionPath != "" {
		if source != "" {
			breadcrumb = source + " > " + sectionPath
		} else {
			breadcrumb = sectionPath
		}
	} else if title != "" && source != "" {
		breadcrumb = source + " > " + title
	}
	return &SectionContext{
		Source:      source,
		SectionID:   sectionID,
		NodeID:      sectionNodeID,
		SectionPath: sectionPath,
		Title:       title,
		Breadcrumb:  breadcrumb,
		Level:       level,
		ChunkNo:     chunkNo,
		PassagePID:  pid,
	}
}

func metaFromJSON(metaJSON string) map[string]any {
	if metaJSON == "" {
		return nil
	}
	var md map[string]any
	if err := json.Unmarshal([]byte(metaJSON), &md); err != nil {
		return nil
	}
	return md
}

// SectionContextForPassage returns the chunk-specific structural context of a
// passage's section: the doc_nodes breadcrumb when available, falling back to
// passages.meta.section_path and the document name. Locator fields carry the
// passage's source, section id, section path, chunk number, stable pid and
// heading node id when known.
func (s *LeannSearcher) SectionContextForPassage(source, sectionID, sectionNodeID string) (*SectionContext, error) {
	if s == nil {
		return nil, nil
	}
	var out *SectionContext
	if q, ok := s.graphDB.(SectionContextQuerier); ok {
		c, err := q.SectionContextForPassage(source, sectionID, sectionNodeID)
		if err != nil {
			if !errors.Is(err, graphstore.ErrSectionNotFound) && !errors.Is(err, graphstore.ErrDocumentNotFound) {
				return nil, err
			}
		} else {
			out = c
		}
	}
	var docCtx *DocumentContextData
	if s.graphDB != nil {
		if dc, err := s.graphDB.DocumentContext(source); err == nil {
			docCtx = dc
		}
	}
	var md map[string]any
	var pid string
	chunkNo := 0
	if sp, ok := s.passages.(*storePassages); ok && sp != nil && sp.st != nil {
		if ps, err := sp.st.SourcePassages(context.Background(), source); err == nil {
			var firstP *store.Passage
			for i := range ps {
				p := ps[i]
				effSID := p.EffectiveSectionID()
				effNode := p.EffectiveSectionNodeID()
				match := (sectionID != "" && effSID == sectionID) || (sectionNodeID != "" && effNode == sectionNodeID)
				if !match {
					if firstP == nil {
						cp := p
						firstP = &cp
					}
					continue
				}
				pid = p.PID
				chunkNo = p.ChunkNo
				md = metaFromJSON(p.Meta)
				if sectionID == "" {
					sectionID = effSID
				}
				if sectionNodeID == "" {
					sectionNodeID = effNode
				}
				break
			}
			// No section matched: fall back to the first passage's metadata
			// only when the caller gave no section hint at all.
			if md == nil && firstP != nil && sectionID == "" && sectionNodeID == "" {
				md = metaFromJSON(firstP.Meta)
				pid = firstP.PID
				chunkNo = firstP.ChunkNo
				sectionID = firstP.EffectiveSectionID()
				sectionNodeID = firstP.EffectiveSectionNodeID()
			}
		}
	}
	if out == nil {
		out = sectionContextFallback(source, sectionID, sectionNodeID, md, docCtx, pid, chunkNo)
		return out, nil
	}
	if out.SectionID == "" {
		out.SectionID = sectionID
	}
	if out.PassagePID == "" {
		out.PassagePID = pid
	}
	if out.ChunkNo == 0 {
		out.ChunkNo = chunkNo
	}
	if out.SectionPath == "" && md != nil {
		out.SectionPath, _ = md["section_path"].(string)
	}
	return out, nil
}

// sectionContextForResult resolves a search result's section context using
// optional per-query caches, filling locator fields from the result itself.
func (s *LeannSearcher) sectionContextForResult(r SearchResult, source string, docCtx *DocumentContextData, cache map[string]*SectionContext) *SectionContext {
	sectionID, _ := r.Metadata["section_id"].(string)
	sectionNodeID, _ := r.Metadata["section_node_id"].(string)
	key := source + "\x00" + sectionID + "\x00" + sectionNodeID
	if cache != nil {
		if c, ok := cache[key]; ok {
			if c == nil {
				return nil
			}
			cp := *c
			if cp.SectionID == "" {
				cp.SectionID = sectionID
			}
			cp.ChunkNo = metaInt(r.Metadata["chunk_index"])
			if r.pid != "" {
				cp.PassagePID = r.pid
			}
			return &cp
		}
	}
	var base *SectionContext
	if q, ok := s.graphDB.(SectionContextQuerier); ok && (sectionID != "" || sectionNodeID != "") {
		if c, err := q.SectionContextForPassage(source, sectionID, sectionNodeID); err == nil && c != nil {
			base = c
		}
	}
	if base == nil {
		// Metadata fallback (old rows / headingless docs). Existing document
		// context is preserved when no section metadata is present.
		base = sectionContextFallback(source, sectionID, sectionNodeID, r.Metadata, docCtx, r.pid, metaInt(r.Metadata["chunk_index"]))
	}
	if cache != nil {
		if base != nil {
			cp := *base
			cache[key] = &cp
		} else {
			cache[key] = nil
		}
	}
	if base == nil {
		return nil
	}
	cp := *base
	if cp.SectionID == "" {
		cp.SectionID = sectionID
	}
	cp.ChunkNo = metaInt(r.Metadata["chunk_index"])
	cp.PassagePID = r.pid
	return &cp
}
