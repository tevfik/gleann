package gleann

import (
	"cmp"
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

// identifier finds the name in "*next" and "names[4]".
var identifier = regexp.MustCompile(`#?` + ident)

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
	cName   = `[*&\s]*` + ident + `\s*(?:\[[^\]]*\]\s*)*(?::\s*\d+\s*)?`
	cStruct = []memberRule{
		{"field", regexp.MustCompile(`^(?:[\pL_][\pL\pN_:]*(?:<[^;()]*>)?[\s*&]+)+(` + cName + `(?:,` + cName + `)*)(?:=[^;]*)?;`)},
		{"field", regexp.MustCompile(`^[^;=(]*\(\s*\*\s*(` + ident + `)\s*\)\s*\(`)}, // int (*callback)(int);
	}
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
					out = append(out, typeMember{owner: owner, name: identifier.FindString(name), kind: rule.kind, line: line})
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
	var out, assigned []DefinitionResult
	for _, hit := range hits {
		source, _ := hit.Metadata["source"].(string)
		ext := strings.ToLower(filepath.Ext(source))
		if memberSyntaxes[ext] == nil && selfNames[ext] == "" || !containsIdent(hit.Text, name) {
			continue
		}
		text, first := unnumberPassage(hit.Text)
		if first == 0 {
			continue
		}
		part, _ := hit.Metadata["name"].(string)
		for _, def := range assignedMember(text, ext, chunkPart.ReplaceAllString(part, ""), name, source, first) {
			if test, _ := hit.Metadata["is_test"].(bool); test {
				def.Score *= 0.8
			}
			assigned = append(assigned, def)
		}
		if m := chunkPart.FindStringSubmatch(part); m != nil && m[1] != "1" {
			part = strings.TrimSuffix(part, m[0])
		} else {
			part = ""
		}
		partKind, _ := hit.Metadata["node_type"].(string)
		if syntax := memberSyntaxes[ext]; syntax == nil || part != "" && syntax.members[partKind] == nil {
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
	return append(out, firstAssignments(s, assigned, out, owner, kind)...)
}

// selfNames is what the methods of a class call their object, in languages
// where an assignment to it is all the declaration a member needs.
var selfNames = map[string]string{
	".py": "self", ".js": "this", ".jsx": "this", ".mjs": "this", ".cjs": "this",
	".ts": "this", ".tsx": "this", ".mts": "this", ".cts": "this",
}

var (
	assignment    = regexp.MustCompile(`[^=!<>+\-*/%&|^:~@?]=(?:[^=>]|$)`)
	annotation    = regexp.MustCompile(`:.*$`)
	selfAttribute = regexp.MustCompile(`^\s*[(\[]?\s*(self|this)\.([\pL_$][\pL\pN_$]*)\s*[)\]]?\s*$`)
)

// assignedMember returns the first line of a passage of the method
// ("Config::__init__") that assigns to the attribute name of its object.
func assignedMember(text, ext, method, name, source string, first int) []DefinitionResult {
	cut := strings.LastIndex(method, "::")
	if cut < 0 || selfNames[ext] == "" {
		return nil
	}
	for i, line := range strings.Split(text, "\n") {
		code := strings.TrimSpace(line)
		if !strings.Contains(code, selfNames[ext]+"."+name) {
			continue
		}
		targets := 0 // the end of what is assigned to: "self.a = self.b" of "self.a = self.b = 0"
		for _, m := range assignment.FindAllStringIndex(code, -1) {
			targets = m[0] + 1
		}
		left := code[:targets]
		if targets == 0 {
			if ext != ".py" || !strings.HasPrefix(annotation.ReplaceAllString(code, ":"), "self."+name+":") {
				continue
			}
			left = code // self.limit: int
		}
		for _, target := range strings.FieldsFunc(left, func(r rune) bool { return r == '=' || r == ',' }) {
			if strings.LastIndexByte(strings.TrimSpace(target), '(') > 0 {
				break // the value begins, or a call
			}
			m := selfAttribute.FindStringSubmatch(annotation.ReplaceAllString(target, ""))
			if m == nil || m[1] != selfNames[ext] || m[2] != name {
				continue
			}
			_, doc := ExtractSignature(text, i+1)
			return []DefinitionResult{{FQN: method, Name: name, Kind: "field", File: source, Line: int64(first + i), Signature: code, Doc: doc, Score: 1}}
		}
	}
	return nil
}

// firstAssignments reduces the assignments of every class to the one in its
// constructor, else the first in the file. A class that declares the member
// (declared) has its definition already.
func firstAssignments(s *LeannSearcher, assigned, declared []DefinitionResult, owner, kind string) []DefinitionResult {
	if kind != "" && !strings.EqualFold(kind, "field") {
		return nil
	}
	rank := func(d DefinitionResult) int64 {
		if strings.HasSuffix(d.FQN, "::__init__") || strings.HasSuffix(d.FQN, "::constructor") {
			return d.Line - 1<<40
		}
		return d.Line
	}
	slices.SortStableFunc(assigned, func(a, b DefinitionResult) int { return cmp.Compare(rank(a), rank(b)) })
	var out []DefinitionResult
	seen := make(map[string]bool)
	for _, d := range declared {
		seen[d.File+"\x00"+d.FQN] = true
	}
	for _, d := range assigned {
		class := d.FQN[:strings.LastIndex(d.FQN, "::")]
		class = class[strings.LastIndex(class, "::")+1:]
		class = strings.TrimPrefix(class, ":")
		if owner != "" && class != owner {
			continue
		}
		d.FQN = memberFQN(s, typeMember{owner: class, name: d.Name}, d.File)
		if key := d.File + "\x00" + d.FQN; !seen[key] {
			seen[key] = true
			out = append(out, d)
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
