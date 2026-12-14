package indexing

import (
	"path"
	"sort"
	"strings"
	"unicode"

	"github.com/tevfik/gleann/internal/graphstore"
)

// genericSymbolStoplist excludes ubiquitous short method/type names from
// unqualified matching so prose or code snippets mentioning `Close` or `Config`
// do not create noisy EXPLAINS edges unless qualified (e.g. `Store.Close`).
var genericSymbolStoplist = map[string]bool{
	"build": true, "builder": true, "check": true, "clear": true, "client": true,
	"clone": true, "close": true, "compact": true, "config": true, "context": true,
	"count": true, "create": true, "data": true, "default": true, "delete": true,
	"error": true, "exec": true, "file": true, "files": true, "filter": true,
	"format": true, "graph": true, "handle": true, "handler": true, "health": true,
	"helper": true, "index": true, "info": true, "init": true, "input": true,
	"item": true, "items": true, "kind": true, "list": true, "load": true,
	"lock": true, "main": true, "manager": true, "match": true, "merge": true,
	"meta": true, "mode": true, "model": true, "name": true, "new": true,
	"node": true, "nodes": true, "open": true, "option": true, "options": true,
	"output": true, "parse": true, "parser": true, "path": true, "print": true,
	"query": true, "read": true, "reader": true, "record": true, "remove": true,
	"repair": true, "reset": true, "result": true, "results": true, "route": true,
	"run": true, "runner": true, "save": true, "scan": true, "search": true,
	"serve": true, "servehttp": true, "server": true, "service": true, "start": true,
	"state": true, "stats": true, "status": true, "stop": true, "store": true,
	"stream": true, "string": true, "sync": true, "table": true, "task": true,
	"test": true, "text": true, "token": true, "tokens": true, "type": true,
	"types": true, "unlock": true, "update": true, "usage": true, "validate": true,
	"value": true, "version": true, "walk": true, "watch": true, "worker": true,
	"write": true, "writer": true,
}

// knownFileExtensions prevents `auth.go` or `guide.md` from being parsed as a
// qualified `pkg.Symbol` reference while still allowing file-path disambiguation.
var knownFileExtensions = map[string]bool{
	"c": true, "cc": true, "cfg": true, "cpp": true, "cs": true, "css": true,
	"csv": true, "db": true, "doc": true, "docx": true, "exe": true, "gguf": true,
	"gif": true, "go": true, "gz": true, "h": true, "hpp": true, "htm": true,
	"html": true, "ini": true, "java": true, "jpeg": true, "jpg": true, "js": true,
	"json": true, "jsonl": true, "jsx": true, "kt": true, "lock": true, "log": true,
	"m4a": true, "md": true, "mjs": true, "mod": true, "mp3": true, "mp4": true,
	"ogg": true, "onnx": true, "pdf": true, "php": true, "png": true, "ppt": true,
	"pptx": true, "proto": true, "py": true, "rb": true, "rs": true, "rst": true,
	"sh": true, "so": true, "sql": true, "sum": true, "svg": true, "swift": true,
	"tar": true, "tiff": true, "toml": true, "ts": true, "tsx": true, "txt": true,
	"wav": true, "webm": true, "webp": true, "xls": true, "xlsx": true, "xml": true,
	"yaml": true, "yml": true, "zip": true,
}

type symCandidate struct {
	fqn  string
	file string
	dir  string
}

// symbolLinker resolves code references mentioned in Markdown and plugin
// documents (PDF, DOCX, PPTX, TXT) against the workspace's first-party AST
// symbols to populate doc_explains edges.
type symbolLinker struct {
	exact     map[string]string
	qualified map[string][]symCandidate
	bare      map[string][]symCandidate
}

func newSymbolLinkerFromGraph(g *graphstore.SQLite) *symbolLinker {
	if g == nil {
		return nil
	}
	syms, err := g.AllSymbols()
	if err != nil || len(syms) == 0 {
		return nil
	}
	return newSymbolLinker(syms)
}

func newSymbolLinker(syms []graphstore.Symbol) *symbolLinker {
	l := &symbolLinker{
		exact:     make(map[string]string, len(syms)),
		qualified: make(map[string][]symCandidate, len(syms)*2),
		bare:      make(map[string][]symCandidate, len(syms)),
	}
	addCand := func(m map[string][]symCandidate, key string, c symCandidate) {
		if key == "" {
			return
		}
		existing := m[key]
		for _, e := range existing {
			if e.fqn == c.fqn {
				return
			}
		}
		m[key] = append(existing, c)
	}

	for _, s := range syms {
		if s.FQN == "" || s.File == "" || s.IsTest {
			continue
		}
		switch s.Kind {
		case "package", "file", "script":
			continue
		}
		dir := path.Dir(s.File)
		if dir == "." {
			dir = ""
		}
		cand := symCandidate{fqn: s.FQN, file: s.File, dir: dir}
		l.exact[s.FQN] = s.FQN

		// Package-qualified tail after the last '/' (e.g. "auth.VerifyToken",
		// "gleann.LeannBuilder.CompactVectors").
		if slash := strings.LastIndexByte(s.FQN, '/'); slash >= 0 && slash+1 < len(s.FQN) {
			tail := s.FQN[slash+1:]
			addCand(l.qualified, tail, cand)
			addCand(l.qualified, normalizeReceiverSyntax(tail), cand)
		} else if strings.Contains(s.FQN, ".") || strings.Contains(s.FQN, "::") {
			addCand(l.qualified, s.FQN, cand)
			addCand(l.qualified, normalizeReceiverSyntax(strings.ReplaceAll(s.FQN, "::", ".")), cand)
		}

		// Receiver-qualified symbol name (e.g. "LeannBuilder.CompactVectors" or
		// "AudioMixer::mix_frame").
		base := s.Name
		if strings.Contains(s.Name, "::") || strings.Contains(s.Name, ".") {
			addCand(l.qualified, s.Name, cand)
			norm := normalizeReceiverSyntax(strings.ReplaceAll(s.Name, "::", "."))
			addCand(l.qualified, norm, cand)
			if dot := strings.LastIndexByte(norm, '.'); dot >= 0 && dot+1 < len(norm) {
				base = norm[dot+1:]
			}
		}

		if len(base) >= 4 && !genericSymbolStoplist[strings.ToLower(base)] {
			addCand(l.bare, base, cand)
		}
	}
	if len(l.exact) == 0 {
		return nil
	}
	return l
}

// normalizeReceiverSyntax turns "(*LeannBuilder).CompactVectors" into
// "LeannBuilder.CompactVectors" so natural prose and backtick references match.
func normalizeReceiverSyntax(s string) string {
	s = strings.ReplaceAll(s, "(*", "")
	s = strings.ReplaceAll(s, "(", "")
	s = strings.ReplaceAll(s, ")", "")
	return s
}

// LinkDelta inspects all chunk nodes of d and appends deduplicated EXPLAINS
// edges for first-party symbols referenced in each chunk.
func (l *symbolLinker) LinkDelta(d *graphstore.DocDelta) {
	if l == nil || d == nil || len(d.Nodes) == 0 {
		return
	}
	type edgeKey struct{ chunk, fqn string }
	seen := make(map[edgeKey]bool, len(d.Explains))
	for _, x := range d.Explains {
		seen[edgeKey{chunk: x.ChunkID, fqn: x.FQN}] = true
	}
	for _, n := range d.Nodes {
		if n.Type != "chunk" || n.ID == "" || n.Text == "" {
			continue
		}
		for _, fqn := range l.LinkChunk(n.Text) {
			k := edgeKey{chunk: n.ID, fqn: fqn}
			if !seen[k] {
				seen[k] = true
				d.Explains = append(d.Explains, graphstore.DocExplains{
					ChunkID: n.ID,
					FQN:     fqn,
				})
			}
		}
	}
}

// LinkChunk returns the sorted unique FQNs of first-party symbols referenced in
// text (via backtick code spans, exact FQNs, qualified Type.Method / pkg.Sym
// names, or distinctive CamelCase / snake_case identifiers).
func (l *symbolLinker) LinkChunk(text string) []string {
	if l == nil || text == "" {
		return nil
	}
	matched := make(map[string]struct{})
	record := func(fqn string) {
		if fqn != "" {
			matched[fqn] = struct{}{}
		}
	}

	// 1. Scan inline and fenced backtick spans (`...`) with code-span sensitivity.
	for i := 0; i < len(text); {
		bt := strings.IndexByte(text[i:], '`')
		if bt < 0 {
			break
		}
		start := i + bt
		ticks := 0
		for start+ticks < len(text) && text[start+ticks] == '`' {
			ticks++
		}
		contentStart := start + ticks
		closeRel := strings.Index(text[contentStart:], text[start:contentStart])
		if closeRel < 0 {
			break
		}
		span := text[contentStart : contentStart+closeRel]
		l.scanTokens(span, text, true, record)
		i = contentStart + closeRel + ticks
	}

	// 2. Scan full chunk text for exact FQNs, qualified pkg.Symbol / Type.Method
	// references, and distinctive CamelCase / snake_case identifiers (covering
	// PDF, DOCX, and plain-text documents that carry no Markdown backticks).
	l.scanTokens(text, text, false, record)

	if len(matched) == 0 {
		return nil
	}
	out := make([]string, 0, len(matched))
	for fqn := range matched {
		out = append(out, fqn)
	}
	sort.Strings(out)
	return out
}

func (l *symbolLinker) scanTokens(segment, fullChunk string, inCodeSpan bool, emit func(string)) {
	start := -1
	for i := 0; i <= len(segment); i++ {
		var c byte
		isTok := false
		if i < len(segment) {
			c = segment[i]
			isTok = (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
				(c >= '0' && c <= '9') || c == '_' || c == '.' || c == '/' || c == ':' || c == '-'
		}
		if isTok {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			tok := segment[start:i]
			start = -1
			l.matchToken(tok, fullChunk, inCodeSpan, emit)
		}
	}
}

func (l *symbolLinker) matchToken(raw, fullChunk string, inCodeSpan bool, emit func(string)) {
	tok := strings.Trim(raw, ".:/-")
	if len(tok) < 4 {
		return
	}

	// 1. Exact FQN match.
	if fqn, ok := l.exact[tok]; ok {
		emit(fqn)
		return
	}

	// 2. Qualified reference (pkg.Symbol, Type.Method, Class::method).
	if strings.Contains(tok, ".") || strings.Contains(tok, "::") {
		if dot := strings.LastIndexByte(tok, '.'); dot >= 0 && dot+1 < len(tok) {
			ext := strings.ToLower(tok[dot+1:])
			if knownFileExtensions[ext] {
				return
			}
		}
		if cands, ok := l.qualified[tok]; ok {
			if fqn := resolveCandidates(cands, fullChunk); fqn != "" {
				emit(fqn)
				return
			}
		}
		norm := strings.ReplaceAll(tok, "::", ".")
		if cands, ok := l.qualified[norm]; ok {
			if fqn := resolveCandidates(cands, fullChunk); fqn != "" {
				emit(fqn)
				return
			}
		}
		// Trailing sub-chain (e.g. "s.builder.CompactVectors" -> "builder.CompactVectors" or "CompactVectors").
		if dot := strings.LastIndexByte(norm, '.'); dot > 0 && dot+1 < len(norm) {
			tail := norm[dot+1:]
			if (inCodeSpan || isDistinctiveIdentifier(tail)) && len(tail) >= 4 {
				if cands, ok := l.bare[tail]; ok {
					if fqn := resolveCandidates(cands, fullChunk); fqn != "" {
						emit(fqn)
					}
				}
			}
		}
		return
	}

	// 3. Unqualified identifier: allowed inside backtick code spans (e.g. `VerifyToken`)
	// or in plain prose/PDF text when structurally distinctive (CamelCase or snake_case).
	if strings.IndexByte(tok, '/') >= 0 || strings.IndexByte(tok, '-') >= 0 {
		return
	}
	if !inCodeSpan && !isDistinctiveIdentifier(tok) {
		return
	}
	if cands, ok := l.bare[tok]; ok {
		if fqn := resolveCandidates(cands, fullChunk); fqn != "" {
			emit(fqn)
		}
	}
}

func resolveCandidates(cands []symCandidate, chunkText string) string {
	if len(cands) == 0 {
		return ""
	}
	if len(cands) == 1 {
		return cands[0].fqn
	}
	matchedFQN := ""
	for _, c := range cands {
		fileHit := c.file != "" && strings.Contains(chunkText, c.file)
		dirHit := !fileHit && c.dir != "" && len(c.dir) >= 3 && strings.Contains(chunkText, c.dir)
		if fileHit || dirHit {
			if matchedFQN != "" && matchedFQN != c.fqn {
				return "" // still ambiguous even with path context
			}
			matchedFQN = c.fqn
		}
	}
	return matchedFQN
}

// isDistinctiveIdentifier reports whether ident has code-identifier structure
// (mixed CamelCase like "VerifyToken" / "DualMixer" or multi-part snake_case
// like "verify_token") so plain-text/PDF documents without backticks still link
// symbols accurately without matching ordinary prose words or ALL-CAPS acronyms.
func isDistinctiveIdentifier(ident string) bool {
	if len(ident) < 5 {
		return false
	}
	hasLower := false
	hasUpper := false
	upperTransitions := 0
	hasUnderscore := false
	prevLower := false

	for i, r := range ident {
		switch {
		case r == '_':
			if i > 0 && i+1 < len(ident) {
				hasUnderscore = true
			}
			prevLower = false
		case unicode.IsLower(r):
			hasLower = true
			prevLower = true
		case unicode.IsUpper(r):
			hasUpper = true
			if prevLower {
				upperTransitions++
			}
			prevLower = false
		default:
			prevLower = false
		}
	}

	if hasUnderscore && (hasLower || hasUpper) {
		return true
	}
	// CamelCase with at least one lowercase -> uppercase transition (e.g.
	// VerifyToken, DualMixer, parseHTML) or PascalCase with >= 2 uppercase
	// letters and lowercase letters (e.g. HTTPServer).
	if hasLower && hasUpper {
		if upperTransitions >= 1 {
			return true
		}
		// Count leading uppercase letters for acronyms like "OAuthClient" / "SQLiteStore".
		uppers := 0
		for _, r := range ident {
			if unicode.IsUpper(r) {
				uppers++
			}
		}
		return uppers >= 2
	}
	return false
}
