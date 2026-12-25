package gleann

import (
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The code graph knows types, functions and values, not what is inside a type.
// The members of a type (the fields of a struct, the methods of an interface,
// the values of an enum) are read from the passages of the type.

// memberPassages is how many passages with the name of a member are looked at:
// a common field name is in more passages than its few types, and reading them
// takes a tenth of a second.
const memberPassages = 2000

var (
	goTypeHead = regexp.MustCompile(`^(\s*)(?:type\s+)?([\pL_][\pL\pN_]*)(?:\[.*\])?\s+(struct|interface)\s*\{\s*(?://.*)?$`)
	goTypeLine = regexp.MustCompile(`^\s*(?:type\s+)?([\pL_][\pL\pN_]*)(?:\[.*\])?\s+(struct|interface)\s*\{\s*([^{}]+?)\s*\}`)
	tsTypeHead = regexp.MustCompile(`^(\s*)(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:const\s+)?(interface|enum|type)\s+([\pL_$][\pL\pN_$]*)[^{]*\{\s*(?://.*)?$`)

	goField  = regexp.MustCompile(`^((?:[\pL_][\pL\pN_]*\s*,\s*)*[\pL_][\pL\pN_]*)\s+[\pL_*\[(<]`)
	goMethod = regexp.MustCompile(`^([\pL_][\pL\pN_]*)\(`)
	tsField  = regexp.MustCompile(`^(?:readonly\s+)?["']?([\pL_$][\pL\pN_$]*)["']?\??\s*:`)
	tsMethod = regexp.MustCompile(`^([\pL_$][\pL\pN_$]*)\??\s*(?:<[^>]*>)?\(`)
	tsValue  = regexp.MustCompile(`^([\pL_$][\pL\pN_$]*)\s*(?:=.*|,.*)?$`)
)

// typeMember is one member of a type in a passage.
type typeMember struct {
	owner, name, kind string
	line              int // in the passage, from 1
}

// typeMembers lists the members the types in text have. A body ends at the
// closing brace with the indentation of its first line; only lines one level
// deeper are members of it. part is the type a passage begins in the middle of.
func typeMembers(text, ext, part string) []typeMember {
	isGo := ext == ".go"
	var out []typeMember
	owner, kind, indent, inner := part, "struct", "", ""
	comment := false
	for i, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		lead := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if comment || strings.HasPrefix(trimmed, "/*") {
			comment = !strings.Contains(trimmed, "*/")
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if owner == "" {
			head := goTypeHead
			if !isGo {
				head = tsTypeHead
			}
			if m := head.FindStringSubmatch(line); m != nil {
				indent, inner = m[1], ""
				owner, kind = m[2], m[3]
				if !isGo {
					owner, kind = m[3], m[2]
				}
			} else if m := goTypeLine.FindStringSubmatch(line); isGo && m != nil { // type T struct{ a, b int }
				for _, member := range strings.Split(m[3], ";") {
					re, kind := goField, "field"
					if m[2] == "interface" {
						re, kind = goMethod, "method"
					}
					if mm := re.FindStringSubmatch(strings.TrimSpace(member)); mm != nil {
						for _, name := range strings.Split(mm[1], ",") {
							out = append(out, typeMember{owner: m[1], name: strings.TrimSpace(name), kind: kind, line: i + 1})
						}
					}
				}
			}
			continue
		}
		if inner == "" { // the first line of the body sets the depth of the members
			inner = lead
		}
		if lead == indent && strings.HasPrefix(trimmed, "}") {
			owner = ""
			continue
		}
		if lead != inner {
			continue
		}
		add := func(m []string, kind string) bool {
			if m == nil {
				return false
			}
			for _, name := range strings.Split(m[1], ",") {
				out = append(out, typeMember{owner: owner, name: strings.TrimSpace(name), kind: kind, line: i + 1})
			}
			return true
		}
		switch {
		case isGo && kind == "interface":
			add(goMethod.FindStringSubmatch(trimmed), "method")
		case isGo:
			add(goField.FindStringSubmatch(trimmed), "field")
		case kind == "enum":
			add(tsValue.FindStringSubmatch(trimmed), "const")
		default:
			_ = add(tsField.FindStringSubmatch(trimmed), "field") || add(tsMethod.FindStringSubmatch(trimmed), "method")
		}
	}
	return out
}

// memberDefinitions finds the members called query, which may name their type
// too ("Config.MaxRetries").
func memberDefinitions(ctx context.Context, s *LeannSearcher, query, kind string) []DefinitionResult {
	owner, name := "", query
	if i := strings.LastIndexByte(query, '.'); i >= 0 {
		owner, name = query[:i], query[i+1:]
		owner = owner[strings.LastIndexAny(owner, "./")+1:]
	}
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return r < 0x80 && r != '$' && !isIdentByte(byte(r)) }) {
		return nil
	}
	hits, err := s.SearchBM25(ctx, name, memberPassages)
	if err != nil {
		return nil
	}
	var out []DefinitionResult
	for _, hit := range hits {
		source, _ := hit.Metadata["source"].(string)
		ext := strings.ToLower(filepath.Ext(source))
		if !slices.Contains([]string{".go", ".ts", ".tsx", ".mts", ".cts"}, ext) || !containsIdent(hit.Text, name) {
			continue
		}
		text, first := unnumberPassage(hit.Text)
		if first == 0 {
			continue
		}
		part, _ := hit.Metadata["name"].(string)
		if m := chunkPart.FindStringSubmatch(part); m != nil && m[1] != "1" {
			part = strings.TrimSuffix(part, m[0])
		} else {
			part = ""
		}
		if nt, _ := hit.Metadata["node_type"].(string); part != "" && nt != "struct" {
			continue // the middle of a function, or of a type of which the kind is not known
		}
		for _, m := range typeMembers(text, ext, part) {
			if m.name != name || owner != "" && m.owner != owner || kind != "" && !strings.EqualFold(kind, m.kind) {
				continue
			}
			def := DefinitionResult{FQN: m.owner + "." + m.name, Name: m.name, Kind: m.kind, File: source, Line: int64(first + m.line - 1), Score: 1}
			if slices.ContainsFunc(out, func(d DefinitionResult) bool { return d.File == def.File && d.Line == def.Line }) {
				continue
			}
			sig, doc := ExtractSignature(text, m.line)
			def.Signature, _, _ = strings.Cut(sig, "\n")
			def.Doc = doc
			if test, _ := hit.Metadata["is_test"].(bool); test {
				def.Score *= 0.8
			}
			def.FQN = memberFQN(s, m, source)
			out = append(out, def)
		}
	}
	return out
}

// memberFQN is the name of the type in the code graph with the member behind it.
func memberFQN(s *LeannSearcher, m typeMember, source string) string {
	if db := s.GraphDB(); db != nil {
		if syms, err := db.SymbolSearch(m.owner); err == nil {
			for _, sym := range syms {
				if sym.Name == m.owner && filepath.ToSlash(sym.File) == filepath.ToSlash(source) {
					return sym.FQN + "." + m.name
				}
			}
		}
	}
	return m.owner + "." + m.name
}
