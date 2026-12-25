package gleann

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/internal/textenc"
)

// DefinitionResult represents the definition location, signature, and documentation of a symbol.
type DefinitionResult struct {
	FQN       string  `json:"fqn"`
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	File      string  `json:"file"`
	Line      int64   `json:"line"`
	Signature string  `json:"signature,omitempty"`
	Doc       string  `json:"doc,omitempty"`
	Score     float32 `json:"score,omitempty"`
}

// DefinitionOptions configures definition lookup.
type DefinitionOptions struct {
	TopK    int    // Max definitions to return; 0 means 5, or up to 20 when that many symbols have the name
	Kind    string // Filter by kind (e.g., "function", "method", "struct", "class", "interface")
	RootDir string // Base directory for resolving relative file paths
}

// ExtractSignature parses lines around targetLine (1-indexed) from content.
// It returns the signature and any immediately preceding doc comments.
func ExtractSignature(content string, targetLine int) (string, string) {
	if content == "" || targetLine <= 0 {
		return "", ""
	}

	lines := strings.Split(content, "\n")
	if targetLine > len(lines) {
		return "", ""
	}

	idx := targetLine - 1

	// 1. Extract preceding doc comments
	var docLines []string
	for i := idx - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "//") {
			trimmed := strings.TrimSpace(strings.TrimPrefix(line, "//"))
			docLines = append([]string{trimmed}, docLines...)
		} else if strings.HasPrefix(line, "#") {
			trimmed := strings.TrimSpace(strings.TrimPrefix(line, "#"))
			docLines = append([]string{trimmed}, docLines...)
		} else if strings.HasPrefix(line, "@") {
			continue // a decorator between the comment and the declaration
		} else {
			// Stop at empty line or non-comment
			break
		}
	}
	doc := strings.Join(docLines, " ")

	// 2. Extract signature starting from targetLine
	var sigLines []string
	maxLines := 6
	for i := idx; i < len(lines) && i < idx+maxLines; i++ {
		line := lines[i]
		sigLines = append(sigLines, strings.TrimRight(line, "\r"))

		trimmed := strings.TrimSpace(line)
		// Stop if signature ends (or a single-line definition closes its body).
		if strings.HasSuffix(trimmed, "{") || strings.HasSuffix(trimmed, "}") || strings.HasSuffix(trimmed, ":") || strings.HasSuffix(trimmed, ";") {
			break
		}
	}

	signature := strings.Join(sigLines, "\n")
	signature = strings.TrimSpace(signature)
	return signature, doc
}

// valueSignature cuts the lines after a constant, variable, plain type or macro off
// its signature: unlike a function it has no "{" or ":" that ends it.
func valueSignature(kind, sig string) string {
	switch kind {
	case "const", "var", "field", "macro", "type":
		if first, _, more := strings.Cut(sig, "\n"); more && !strings.ContainsAny(first[max(0, len(first)-1):], "({[,=\\") {
			return first
		}
	}
	return sig
}

// ExtractSignatureFromFile reads the file at filePath and extracts the signature at targetLine.
func ExtractSignatureFromFile(filePath string, targetLine int) (string, string) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", ""
	}
	return ExtractSignature(textenc.Decode(data), targetLine)
}

// cutSuffixFold is strings.CutSuffix without regard to upper and lower case,
// for a suffix shorter than s.
func cutSuffixFold(s, suffix string) (string, bool) {
	i := len(s) - len(suffix)
	if i <= 0 || !strings.EqualFold(s[i:], suffix) {
		return s, false
	}
	return s[:i], true
}

// maxSameName is how many symbols of one name are listed when no number is asked for.
const maxSameName = 20

// FindDefinitions locates where a symbol is defined in the codebase.
func FindDefinitions(ctx context.Context, searcher *LeannSearcher, query string, opts DefinitionOptions) ([]DefinitionResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("symbol query cannot be empty")
	}

	topK := opts.TopK
	if topK <= 0 {
		topK = 5
	}

	var results []DefinitionResult

	// Path 1: High-precision AST Graph lookup (SQLite code graph)
	if searcher != nil && searcher.GraphDB() != nil {
		symbols, err := searcher.GraphDB().SymbolSearch(query)
		if err == nil && len(symbols) > 0 {
			for _, sym := range symbols {
				if opts.Kind != "" && !strings.EqualFold(sym.Kind, opts.Kind) {
					continue
				}

				def := DefinitionResult{
					FQN:   sym.FQN,
					Name:  sym.Name,
					Kind:  sym.Kind,
					File:  sym.File,
					Line:  sym.Line,
					Score: 0.70,
				}

				// The same name in other upper and lower case comes after it.
				if strings.EqualFold(sym.Name, query) {
					def.Score = 1.0
					if sym.Name != query {
						def.Score = 0.8
					}
				} else if strings.EqualFold(sym.FQN, query) {
					def.Score = 0.95
				} else if head, ok := cutSuffixFold(sym.FQN, query); ok && strings.ContainsAny(head[len(head)-1:], ".:/") {
					def.Score = 0.85
					if !strings.HasSuffix(sym.FQN, query) {
						def.Score = 0.75
					}
				}

				if sym.IsTest {
					def.Score *= 0.8
				}

				// Resolve signature from file if line and file are available
				if sym.File != "" && sym.Line > 0 {
					targetPath := sym.File
					if !filepath.IsAbs(targetPath) && opts.RootDir != "" {
						targetPath = filepath.Join(opts.RootDir, targetPath)
					}
					sig, doc := ExtractSignatureFromFile(targetPath, int(sym.Line))
					def.Signature = valueSignature(sym.Kind, sig)
					def.Doc = doc
				}

				results = append(results, def)
			}
		}
	}

	// The graph has no members of types: look for one when no symbol has the name.
	if searcher != nil && !slices.ContainsFunc(results, func(d DefinitionResult) bool {
		return d.Name == query || d.Score > 0.7 && strings.HasSuffix(d.FQN, query)
	}) {
		results = append(results, memberDefinitions(ctx, searcher, query, opts.Kind)...)
	}

	// Path 2: Fallback to passage search when GraphDB is not available or yields 0 results
	if len(results) == 0 && searcher != nil {
		searchResults, err := searcher.Search(ctx, query, WithTopK(topK*2), WithSeparateCopies(true))
		if err == nil {
			seenDefs := make(map[string]bool)
			for _, sr := range searchResults {
				source, _ := sr.Metadata["source"].(string)
				text, first := unnumberPassage(sr.Text)
				foundDef := scanPassageForSymbol(text, query, source)
				if foundDef == nil {
					foundDef = definitionFromMetadata(sr.Metadata, text, query, source)
				}
				if foundDef != nil {
					if opts.Kind != "" && !strings.EqualFold(foundDef.Kind, opts.Kind) {
						continue
					}
					// scanPassageForSymbol reports a passage-relative line; shift
					// it by the chunk's start line so it points into the file.
					// Code passages carry their line numbers in the text.
					if first != 0 {
						foundDef.Line += int64(first - 1)
					} else if start := metaInt(sr.Metadata["start_line"]); start > 1 {
						foundDef.Line += int64(start - 1)
					}
					key := fmt.Sprintf("%s:%d", foundDef.File, foundDef.Line)
					if seenDefs[key] {
						continue // overlapping chunks yield the same definition
					}
					seenDefs[key] = true
					results = append(results, *foundDef)
				}
			}
		}
	}

	// Sort results descending by score
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].Score > results[j].Score
	})

	if opts.TopK <= 0 { // "Config" of the seventh package counts as much as that of the first
		for topK < min(len(results), maxSameName) && results[topK].Score == 1 {
			topK++
		}
	}
	if len(results) > topK {
		results = results[:topK]
	}

	return results, nil
}

// numberedLine is a line of a code passage: the code chunker writes the line
// number of the file in front of every line.
var numberedLine = regexp.MustCompile(`^ *(\d+)\|`)

// unnumberPassage returns the source text of a passage of the code chunker,
// without its "// file: ..." line and line numbers, and the file line it starts
// at. Any other text comes back as it is, with 0.
func unnumberPassage(text string) (string, int) {
	lines := strings.Split(text, "\n")
	if len(lines) > 1 && strings.Contains(lines[0], "file: ") {
		lines = lines[1:]
	}
	first := 0
	for i, l := range lines {
		m := numberedLine.FindStringSubmatch(l)
		if m == nil {
			return text, 0
		}
		if i == 0 {
			first, _ = strconv.Atoi(m[1])
		}
		lines[i] = l[len(m[0]):]
	}
	return strings.Join(lines, "\n"), first
}

// chunkPart is the suffix the code chunker gives the pieces of a declaration
// that is too long for one passage. The declaration itself is in part 1.
var chunkPart = regexp.MustCompile(`_part(\d+)$`)

// definitionFromMetadata recognises a declaration by the name the code chunker
// recorded for the passage. It covers the languages whose declarations
// scanPassageForSymbol does not know (Rust, Java, JavaScript, ...).
func definitionFromMetadata(md map[string]any, text, query, source string) *DefinitionResult {
	name, _ := md["name"].(string)
	kind, _ := md["node_type"].(string)
	if m := chunkPart.FindStringSubmatch(name); m != nil && m[1] == "1" {
		name = strings.TrimSuffix(name, m[0])
	}
	if name == "" || kind == "" || !strings.EqualFold(name, query) {
		return nil
	}
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "*") ||
			!containsIdent(strings.ToLower(trimmed), strings.ToLower(query)) {
			continue
		}
		sig, doc := ExtractSignature(text, i+1)
		fqn, _ := md["fqn"].(string)
		return &DefinitionResult{
			Name: name, FQN: chunkPart.ReplaceAllString(fqn, ""), Kind: kind, File: source,
			Line: int64(i + 1), Signature: sig, Doc: doc, Score: 0.80,
		}
	}
	return nil
}

// declarationLine matches a line that declares a name, after its indentation:
// the keyword, the receiver of a Go method, and the name.
var declarationLine = regexp.MustCompile(`(?i)^(?:(func)\s+(?:(\([^)]*\))\s*)?|(type|def|class)\s+(?:self\.)?)([\pL_][\pL\pN_]*)`)

// scanPassageForSymbol scans lines of passage text for common declaration
// patterns. Only the declared name counts: "func Make() p.Gamma {" is not a
// definition of Gamma.
func scanPassageForSymbol(text, query, source string) *DefinitionResult {
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		m := declarationLine.FindStringSubmatch(trimmed)
		if m == nil || !strings.EqualFold(m[4], query) {
			continue
		}
		kind := "function"
		switch lower := strings.ToLower(trimmed); {
		case m[2] != "":
			kind = "method"
		case strings.EqualFold(m[3], "class"):
			kind = "class"
		case strings.EqualFold(m[3], "type") && strings.Contains(lower, "struct"):
			kind = "struct"
		case strings.EqualFold(m[3], "type") && strings.Contains(lower, "interface"):
			kind = "interface"
		case strings.EqualFold(m[3], "type"):
			kind = "type"
		}
		sig, doc := ExtractSignature(text, i+1)
		return &DefinitionResult{
			Name:      query,
			FQN:       query,
			Kind:      kind,
			File:      source,
			Line:      int64(i + 1),
			Signature: sig,
			Doc:       doc,
			Score:     0.80,
		}
	}
	return nil
}

// isIdentByte reports whether b can be part of an identifier.
func isIdentByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= 0x80
}

// indexIdent returns the byte index of the first occurrence of ident in s that
// is delimited by non-identifier characters, or -1. This prevents a query like
// "Get" from matching "func GetUserByID".
func indexIdent(s, ident string) int {
	if ident == "" {
		return -1
	}
	for off := 0; off <= len(s)-len(ident); {
		i := strings.Index(s[off:], ident)
		if i < 0 {
			return -1
		}
		i += off
		end := i + len(ident)
		if (i == 0 || !isIdentByte(s[i-1])) && (end == len(s) || !isIdentByte(s[end])) {
			return i
		}
		off = i + 1
	}
	return -1
}

func containsIdent(s, ident string) bool { return indexIdent(s, ident) >= 0 }

// metaInt converts numeric metadata (int, int64, float64 after JSON) to int.
func metaInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float64:
		return int(n)
	case float32:
		return int(n)
	}
	return 0
}

// FormatDefinitions renders a concise, token-efficient view of symbol definitions.
func FormatDefinitions(defs []DefinitionResult) string {
	if len(defs) == 0 {
		return "No symbol definitions found."
	}

	var sb strings.Builder
	for i, def := range defs {
		sb.WriteString(fmt.Sprintf("---\n[%d] Symbol: %s (%s)\n", i+1, def.FQN, def.Kind))
		if def.File != "" {
			if def.Line > 0 {
				sb.WriteString(fmt.Sprintf("Defined at: %s:%d\n", def.File, def.Line))
			} else {
				sb.WriteString(fmt.Sprintf("Defined at: %s\n", def.File))
			}
		}
		if def.Signature != "" {
			sb.WriteString("Signature:\n  ")
			indented := strings.ReplaceAll(def.Signature, "\n", "\n  ")
			sb.WriteString(indented)
			sb.WriteString("\n")
		}
		if def.Doc != "" {
			sb.WriteString(fmt.Sprintf("Doc:\n  %s\n", def.Doc))
		}
	}

	sb.WriteString("\n---\nTip: To view full surrounding file context, run: gleann doc read <file> --lines <N>\n")
	return sb.String()
}
