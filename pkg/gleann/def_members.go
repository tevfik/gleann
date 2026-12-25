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

// memberRule is how a member of a type is written on its first line; the first
// group is its name, or several with commas.
type memberRule struct {
	kind string
	re   *regexp.Regexp
}

// memberSyntax is how the types of a language are written.
type memberSyntax struct {
	head    *regexp.Regexp          // first line of a type: indentation, keyword and name (groups "kw", "name")
	line    *regexp.Regexp          // a whole type on one line, with the group "body"
	members map[string][]memberRule // by keyword
}

// closingName is the name at the end of "typedef struct { ... } name;".
var closingName = regexp.MustCompile(`^\}\s*(` + ident + `)\s*;`)

const ident = `[\pL_$][\pL\pN_$]*`

var (
	goMembers = map[string][]memberRule{
		"struct":    {{"field", regexp.MustCompile(`^((?:` + ident + `\s*,\s*)*` + ident + `)\s+[\pL_*\[(<]`)}},
		"interface": {{"method", regexp.MustCompile(`^(` + ident + `)\(`)}},
	}
	tsObject = []memberRule{
		{"field", regexp.MustCompile(`^(?:readonly\s+)?["']?(` + ident + `)["']?\??\s*:`)},
		{"method", regexp.MustCompile(`^(` + ident + `)\??\s*(?:<[^>]*>)?\(`)},
	}
	scriptSyntax = &memberSyntax{
		head: regexp.MustCompile(`^(\s*)(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:const\s+)?(?:abstract\s+)?(?P<kw>interface|enum|type|class)\s+(?P<name>` + ident + `)[^{]*\{\s*(?://.*)?$`),
		members: map[string][]memberRule{
			"interface": tsObject,
			"type":      tsObject,
			"enum":      {{"const", regexp.MustCompile(`^(` + ident + `)\s*(?:=.*|,.*)?$`)}},
			"class":     {{"field", regexp.MustCompile(`^(?:(?:public|private|protected|static|readonly|declare|override|abstract)\s+)*(#?` + ident + `)[?!]?\s*(?:[:=;]|$)`)}},
		},
	}
	cStruct = []memberRule{{"field", regexp.MustCompile(`^(?:[\pL_][\pL\pN_:<>]*[\s*&]+)+(` + ident + `)\s*(?:\[[^\]]*\]\s*)*(?::\s*\d+\s*)?(?:=[^;]*)?;`)}}
	cSyntax = &memberSyntax{
		head:    regexp.MustCompile(`^(\s*)(?:typedef\s+)?(?P<kw>struct|union|class)(?:\s+(?P<name>` + ident + `)[^;{()]*)?\s*\{?\s*(?:/[/*].*)?$`),
		members: map[string][]memberRule{"struct": cStruct, "union": cStruct, "class": cStruct},
	}

	memberSyntaxes = map[string]*memberSyntax{
		".go": {
			head:    regexp.MustCompile(`^(\s*)(?:type\s+)?(?P<name>` + ident + `)(?:\[.*\])?\s+(?P<kw>struct|interface)\s*\{\s*(?://.*)?$`),
			line:    regexp.MustCompile(`^(\s*)(?:type\s+)?(?P<name>` + ident + `)(?:\[.*\])?\s+(?P<kw>struct|interface)\s*\{\s*(?P<body>[^{}]+?)\s*\}`),
			members: goMembers,
		},
		".ts": scriptSyntax, ".tsx": scriptSyntax, ".mts": scriptSyntax, ".cts": scriptSyntax,
		".js": scriptSyntax, ".jsx": scriptSyntax, ".mjs": scriptSyntax, ".cjs": scriptSyntax,
		".c": cSyntax, ".h": cSyntax, ".cc": cSyntax, ".cpp": cSyntax, ".cxx": cSyntax, ".hpp": cSyntax,
		".rs": {
			head: regexp.MustCompile(`^(\s*)(?:pub(?:\([^)]*\))?\s+)?(?:unsafe\s+)?(?P<kw>struct|trait|union)\s+(?P<name>` + ident + `)[^;{(]*(?:\([^{]*)?\{\s*(?://.*)?$`),
			members: map[string][]memberRule{
				"struct": {{"field", regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(?:r#)?(` + ident + `)\s*:[^:]`)}},
				"union":  {{"field", regexp.MustCompile(`^(?:pub(?:\([^)]*\))?\s+)?(` + ident + `)\s*:[^:]`)}},
				"trait":  {{"method", regexp.MustCompile(`^(?:(?:async|const|unsafe)\s+)*fn\s+(` + ident + `)`)}},
			},
		},
	}
)

// typeMember is one member of a type in a passage.
type typeMember struct {
	owner, name, kind string
	line              int // in the passage, from 1
}

// typeMembers lists the members the types in text have. A body ends at the
// closing brace with the indentation of its first line; only lines one level
// deeper are members of it. part is the type a passage begins in the middle of,
// partKind its keyword.
func typeMembers(text, ext, part, partKind string) []typeMember {
	syntax := memberSyntaxes[ext]
	if syntax == nil {
		return nil
	}
	var out []typeMember
	add := func(owner, keyword, code string, line int) {
		for _, rule := range syntax.members[keyword] {
			if m := rule.re.FindStringSubmatch(code); m != nil {
				for _, name := range strings.Split(m[1], ",") {
					out = append(out, typeMember{owner: owner, name: strings.TrimSpace(name), kind: rule.kind, line: line})
				}
				return
			}
		}
	}
	owner, keyword, indent, inner := part, partKind, "", ""
	const unnamed = "?"
	first := 0 // of the members of the current type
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
			if m := syntax.head.FindStringSubmatch(line); m != nil {
				indent, inner = m[1], ""
				owner, keyword = m[syntax.head.SubexpIndex("name")], m[syntax.head.SubexpIndex("kw")]
				if first = len(out); owner == "" {
					owner = unnamed
				}
			} else if syntax.line != nil { // type T struct{ a, b int }
				if m := syntax.line.FindStringSubmatch(line); m != nil {
					for _, code := range strings.Split(m[syntax.line.SubexpIndex("body")], ";") {
						add(m[syntax.line.SubexpIndex("name")], m[syntax.line.SubexpIndex("kw")], strings.TrimSpace(code), i+1)
					}
				}
			}
			continue
		}
		if lead == indent {
			if strings.HasPrefix(trimmed, "}") {
				if m := closingName.FindStringSubmatch(trimmed); owner == unnamed && m != nil {
					for j := range out[first:] {
						out[first+j].owner = m[1]
					}
				} else if owner == unnamed {
					out = out[:first]
				}
				owner = ""
			} else if trimmed != "{" && part == "" && inner == "" && !strings.HasSuffix(trimmed, ":") {
				owner = "" // no body: a variable of the type, or a function that returns it
			}
			continue
		}
		if inner == "" { // the first line of the body sets the depth of the members
			inner = lead
		}
		if lead == inner {
			add(owner, keyword, trimmed, i+1)
		}
	}
	if owner == unnamed { // the passage ends before the name
		out = out[:first]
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
		if memberSyntaxes[ext] == nil || !containsIdent(hit.Text, name) {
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
		partKind, _ := hit.Metadata["node_type"].(string)
		if part != "" && memberSyntaxes[ext].members[partKind] == nil {
			continue // the middle of a function
		}
		for _, m := range typeMembers(text, ext, part, partKind) {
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
