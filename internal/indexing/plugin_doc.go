package indexing

import (
	"path"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/modules/chunking"
	"github.com/tevfik/gleann/pkg/gleann"
)

// maxDocDepth is how deep the sections of a document may nest. Deeper ones hang
// under their ancestor at that depth: every passage carries the headings above
// it, so an endless chain would grow with the square of its length.
const maxDocDepth = 32

// preparePluginResult makes a plugin's answer about one file fit to be stored
// next to those of other files. A plugin sees only the name of a file, so the
// section IDs it makes up from that name are the same for 2023/report.docx and
// 2024/report.docx: they get the path of the file here. A section ID that
// occurs twice in one answer gets a number, and parents that form a circle are
// taken apart.
func preparePluginResult(res *gleann.PluginResult, relPath string) {
	if res == nil {
		return
	}
	prefix := "doc:" + relPath + ":"
	strip := "doc:" + path.Base(relPath) + ":"
	full := func(id string) string {
		if strings.HasPrefix(id, prefix) {
			return id
		}
		return prefix + strings.TrimPrefix(id, strip)
	}

	type occurrence struct {
		node int // index in res.Nodes
		id   string
	}
	sections := map[string][]occurrence{} // by the plugin's ID, in document order
	chunks := map[string]string{}
	taken := map[string]bool{}
	unique := func(id string) string {
		out := id
		for n := 2; taken[out]; n++ {
			out = id + "-" + strconv.Itoa(n)
		}
		taken[out] = true
		return out
	}
	for i, node := range res.Nodes {
		if node.Data == nil {
			continue
		}
		switch node.Type {
		case "Document":
			node.Data["vpath"] = relPath
		case "Section":
			// docs/plugins.md named the field "title" for a long time.
			if strVal(node.Data, "heading") == "" && strVal(node.Data, "title") != "" {
				node.Data["heading"] = node.Data["title"]
			}
			old := strVal(node.Data, "id")
			short := old
			if short == "" {
				short = "section-" + strconv.Itoa(i)
			}
			id := unique(full(short))
			node.Data["id"] = id
			if old != "" {
				sections[old] = append(sections[old], occurrence{i, id})
			}
		}
	}
	sectionID := func(old string) string {
		if occ := sections[old]; len(occ) > 0 {
			return occ[0].id
		}
		return ""
	}
	for _, node := range res.Nodes {
		if node.Type != "Chunk" || node.Data == nil {
			continue
		}
		if old := strVal(node.Data, "id"); old != "" {
			id := unique(full(old))
			node.Data["id"] = id
			if chunks[old] == "" {
				chunks[old] = id
			}
		}
		for _, key := range []string{"section_node_id", "section_id", "parent", "heading_id"} {
			if id := sectionID(strVal(node.Data, key)); id != "" {
				node.Data[key] = id
			}
		}
	}

	parent := map[string]string{}
	var childOrder []string
	used := map[string]int{} // edges seen per child ID: the n-th one means its n-th section
	edges := res.Edges[:0]
	for _, e := range res.Edges {
		switch e.Type {
		case "HAS_SUBSECTION", "HAS_SECTION":
			occ := sections[e.To]
			if len(occ) == 0 {
				continue
			}
			child := occ[min(used[e.To], len(occ)-1)]
			used[e.To]++
			e.To = child.id
			from := sections[e.From]
			if e.Type == "HAS_SECTION" || len(from) == 0 {
				e.Type = "HAS_SECTION"
				edges = append(edges, e)
				continue
			}
			// Of several sections with the parent's ID the last one before the child.
			p := from[0]
			for _, o := range from {
				if o.node < child.node {
					p = o
				}
			}
			if _, ok := parent[child.id]; !ok {
				childOrder = append(childOrder, child.id)
			}
			parent[child.id] = p.id
		case "HAS_CHUNK":
			if id := sectionID(e.From); id != "" {
				e.From = id
			}
			if id := chunks[e.To]; id != "" {
				e.To = id
			}
			edges = append(edges, e)
		case "EXPLAINS":
			if id := chunks[e.From]; id != "" {
				e.From = id
			} else if id := sectionID(strings.TrimSuffix(e.From, ":chunk")); id != "" {
				e.From = id + strings.TrimPrefix(e.From, strings.TrimSuffix(e.From, ":chunk"))
			}
			edges = append(edges, e)
		default:
			edges = append(edges, e)
		}
	}
	boundParents(parent, childOrder)
	for _, child := range childOrder {
		if p, ok := parent[child]; ok {
			edges = append(edges, gleann.PluginEdge{Type: "HAS_SUBSECTION", From: p, To: child})
		}
	}
	res.Edges = edges
}

// boundParents removes the parent of the section that closes a circle, and
// moves sections nested deeper than maxDocDepth up to that depth.
func boundParents(parent map[string]string, order []string) {
	depth := map[string]int{} // known depths, 1 = top level
	for _, id := range order {
		var chain []string
		onChain := map[string]bool{}
		at := id
		for depth[at] == 0 {
			chain = append(chain, at)
			onChain[at] = true
			p, ok := parent[at]
			if !ok {
				break
			}
			if onChain[p] {
				delete(parent, at)
				break
			}
			at = p
		}
		for i := len(chain) - 1; i >= 0; i-- {
			node := chain[i]
			p, ok := parent[node]
			if !ok {
				depth[node] = 1
				continue
			}
			if depth[p] >= maxDocDepth {
				p = parent[p]
				parent[node] = p
			}
			depth[node] = depth[p] + 1
		}
	}
}

// pluginItems are the passages of a plugin's answer about relPath, which it prepares
// for the graph too.
func pluginItems(mc *chunking.MarkdownChunker, plugin *gleann.Plugin, res *gleann.PluginResult, relPath string) []gleann.Item {
	preparePluginResult(res, relPath)
	return chunkPluginResult(mc, plugin, res, relPath)
}

// chunkPluginResult turns a plugin's answer about relPath into passages. The
// answer must have gone through preparePluginResult.
func chunkPluginResult(mc *chunking.MarkdownChunker, plugin *gleann.Plugin, res *gleann.PluginResult, relPath string) []gleann.Item {
	doc := PluginResultToDoc(res)
	marks := res.PageMarks
	mc.SetPageMarks(marks)
	chunks := mc.ChunkDocument(doc)
	if len(chunks) == 0 && res.Markdown != "" {
		// Text without sections (a plugin that sends plain Markdown).
		md := promoteSemanticHeadings(res.Markdown)
		marks = marks || marksAdded(res.Markdown, md)
		mc.SetPageMarks(marks)
		chunks = mc.ChunkMarkdown(md, relPath)
	}
	items := make([]gleann.Item, 0, len(chunks))
	for _, ch := range chunks {
		ch.Metadata["source"] = relPath
		setPluginProvenance(ch.Metadata, plugin, doc.Document.PageCount)
		items = append(items, gleann.Item{Text: ch.Text, Metadata: ch.Metadata})
	}
	if marks {
		items = applyPageMarks(items)
	}
	return items
}

// nativePageMarks reports whether the "--- Page N ---" lines of md mark pages.
// The native reader writes them (as page headings) only for a PDF; elsewhere
// such a line is text of the document, unless promoteSemanticHeadings has just
// made it from a page heading.
func nativePageMarks(relPath, before, md string) bool {
	return strings.EqualFold(path.Ext(relPath), ".pdf") || marksAdded(before, md)
}

func marksAdded(before, after string) bool {
	const mark = "--- Page "
	return !strings.Contains(before, mark) && strings.Contains(after, mark)
}
