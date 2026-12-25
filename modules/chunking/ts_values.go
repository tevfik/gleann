//go:build treesitter

package chunking

import (
	"strings"

	sitter "github.com/smacker/go-tree-sitter"
)

// valueRule says how a language declares named values: constants, module
// variables, fields and macros.
type valueRule struct {
	kind string
	name string // field of the node that holds the name; "" looks for the types in nested
	// nested are the types of the nodes inside that carry one name each, for
	// "static final int A = 1, B = 2;".
	nested []string
}

// valueRules lists the value declarations nodeTypeRules leaves out. Those rules
// cut a file into passages for the search, and a passage for each line of a
// settings file would be noise there; a definition lookup needs them all.
var valueRules = map[Language]map[string]valueRule{
	LangPython: {
		"assignment": {kind: "var", name: "left"},
	},
	LangJava: {
		"field_declaration":    {kind: "var", nested: []string{"variable_declarator"}},
		"constant_declaration": {kind: "const", nested: []string{"variable_declarator"}},
		"enum_constant":        {kind: "const", name: "name"},
	},
	LangCSharp: {
		"field_declaration":       {kind: "var", nested: []string{"variable_declarator"}},
		"enum_member_declaration": {kind: "const", name: "name"},
	},
	LangRust: {
		"const_item":       {kind: "const", name: "name"},
		"static_item":      {kind: "var", name: "name"},
		"macro_definition": {kind: "macro", name: "name"},
		"enum_variant":     {kind: "const", name: "name"},
	},
	LangC: {
		"enumerator":      {kind: "const", name: "name"},
		"init_declarator": {kind: "var", name: "declarator"},
	},
	LangCPP: {
		"enumerator":           {kind: "const", name: "name"},
		"preproc_def":          {kind: "macro", name: "name"},
		"preproc_function_def": {kind: "macro", name: "name"},
	},
	LangObjectiveC: {
		"enumerator":  {kind: "const", name: "name"},
		"preproc_def": {kind: "macro", name: "name"},
	},
	LangRuby: {
		"assignment": {kind: "const", name: "left"},
	},
	LangPHP: {
		"const_declaration":    {kind: "const", nested: []string{"const_element"}},
		"property_declaration": {kind: "var", nested: []string{"property_element"}},
		"enum_case":            {kind: "const", name: "name"},
	},
	LangSwift: {
		"property_declaration": {kind: "var", name: "name"},
	},
}

// functionNodes are the nodes whose insides are local: their variables are no
// declarations of the file.
var functionNodes = map[string]bool{
	"function_definition": true, "function_declaration": true, "function_item": true, "method_declaration": true,
	"constructor_declaration": true, "method": true, "singleton_method": true, "lambda": true, "block": false,
	"lambda_expression": true, "closure_expression": true, "arrow_function": true, "anonymous_function_creation_expression": true,
	"init_declaration": true, "static_initializer": true, "do_block": true, "list_comprehension": true,
}

// ValueDeclarations returns the constants, module variables, fields and macros
// of a parsed file that ChunkCodeWithTree does not list, each name once per
// scope. Local variables of functions are left out.
func ValueDeclarations(lang Language, filename string, tree *sitter.Tree, source []byte) []CodeChunk {
	rules := valueRules[lang]
	if rules == nil || tree == nil || tree.RootNode() == nil {
		return nil
	}
	scopes := make(map[string]string)
	for _, r := range nodeTypeRules[lang] {
		if isClassLike(r.ChunkType) || r.ChunkType == "enum" || r.ChunkType == "trait" || r.ChunkType == "interface" {
			scopes[r.Type] = r.ChunkType
		}
	}

	var out []CodeChunk
	seen := make(map[string]bool)
	add := func(decl, nameNode *sitter.Node, kind, scope string) {
		name := valueName(nameNode, source)
		if name == "" || name == "_" {
			return
		}
		if kind == "var" && strings.ToUpper(name) == name && strings.ToLower(name) != name {
			kind = "const" // LIMIT = 5: constant by convention
		}
		if lang == LangRuby && !('A' <= name[0] && name[0] <= 'Z') {
			return // a local variable of the script
		}
		if scope != "" {
			name = scope + "::" + name
		}
		if seen[name] {
			return
		}
		seen[name] = true
		out = append(out, CodeChunk{
			Text:      decl.Content(source),
			StartLine: int(decl.StartPoint().Row) + 1,
			EndLine:   int(decl.EndPoint().Row) + 1,
			NodeType:  kind,
			Name:      name,
			Metadata:  map[string]any{"language": string(lang), "file_path": filename, "node_type": kind, "parser": "tree-sitter"},
		})
	}

	var walk func(n *sitter.Node, scope string)
	walk = func(n *sitter.Node, scope string) {
		if rule, ok := rules[n.Type()]; ok && n.IsNamed() {
			if rule.name != "" {
				add(n, n.ChildByFieldName(rule.name), rule.kind, scope)
			} else {
				for i := 0; i < int(n.NamedChildCount()); i++ {
					valueNames(n.NamedChild(i), rule.nested, func(name *sitter.Node) { add(n, name, rule.kind, scope) })
				}
			}
			return
		}
		if functionNodes[n.Type()] {
			return
		}
		if _, ok := scopes[n.Type()]; ok && n.IsNamed() {
			if name := extractNodeName(n, n.Type(), lang, source); name != "" {
				if scope != "" {
					name = scope + "::" + name
				}
				scope = name
			}
		}
		for i := 0; i < int(n.NamedChildCount()); i++ {
			walk(n.NamedChild(i), scope)
		}
	}
	walk(tree.RootNode(), "")
	return out
}

// valueNames calls found with the name node of each node of the given types.
func valueNames(n *sitter.Node, types []string, found func(*sitter.Node)) {
	for _, t := range types {
		if n.Type() == t {
			if name := n.ChildByFieldName("name"); name != nil {
				found(name)
			} else {
				found(firstNamedChild(n))
			}
			return
		}
	}
	if n.Type() == "variable_declaration" { // C#
		for i := 0; i < int(n.NamedChildCount()); i++ {
			valueNames(n.NamedChild(i), types, found)
		}
	}
}

// valueName returns the plain name in a name node: the identifier below a C
// pointer or array declarator, a PHP variable without its "$". A tuple, an
// index or an attribute ("a, b = f()", "x[0] = 1", "self.a = 1") has none.
func valueName(n *sitter.Node, source []byte) string {
	for n != nil {
		switch n.Type() {
		case "identifier", "constant", "name", "simple_identifier":
			return n.Content(source)
		case "variable_name":
			return strings.TrimPrefix(n.Content(source), "$")
		case "pointer_declarator", "array_declarator":
			n = n.ChildByFieldName("declarator")
		case "pattern", "value_binding_pattern", "property_name":
			n = firstNamedChild(n)
		default:
			return ""
		}
	}
	return ""
}
