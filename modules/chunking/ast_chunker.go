// Package chunking provides AST-aware text chunking for code files.
// It uses Go's native go/ast parser for Go files and regex-based boundary
// detection for Python, JavaScript, TypeScript, Java, C/C++, and Rust.
//
// AST-aware chunking ensures semantic units (functions, classes, methods)
// are not split mid-definition, producing higher quality chunks for code RAG.
package chunking

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Language represents a supported programming language.
type Language string

const (
	LangGo         Language = "go"
	LangPython     Language = "python"
	LangJavaScript Language = "javascript"
	LangTypeScript Language = "typescript"
	LangTSX        Language = "tsx" // TypeScript with JSX: a grammar of its own
	LangJava       Language = "java"
	LangC          Language = "c"
	LangCPP        Language = "cpp"
	LangRust       Language = "rust"
	LangCSharp     Language = "csharp"
	LangRuby       Language = "ruby"
	LangPHP        Language = "php"
	LangKotlin     Language = "kotlin"
	LangScala      Language = "scala"
	LangSwift      Language = "swift"
	LangLua        Language = "lua"
	LangShell      Language = "shell"
	LangElixir     Language = "elixir"
	LangZig        Language = "zig"
	LangPowerShell Language = "powershell"
	LangJulia      Language = "julia"
	LangObjectiveC Language = "objc"
	LangVue        Language = "vue"
	LangSvelte     Language = "svelte"
	LangUnknown    Language = "unknown"
)

// extensionMap maps file extensions to languages.
var extensionMap = map[string]Language{
	".go":     LangGo,
	".py":     LangPython,
	".js":     LangJavaScript,
	".jsx":    LangJavaScript,
	".mjs":    LangJavaScript,
	".cjs":    LangJavaScript,
	".ts":     LangTypeScript,
	".mts":    LangTypeScript,
	".cts":    LangTypeScript,
	".tsx":    LangTSX,
	".java":   LangJava,
	".c":      LangC,
	".h":      LangC,
	".cpp":    LangCPP,
	".cc":     LangCPP,
	".cxx":    LangCPP,
	".hpp":    LangCPP,
	".rs":     LangRust,
	".cs":     LangCSharp,
	".rb":     LangRuby,
	".php":    LangPHP,
	".kt":     LangKotlin,
	".kts":    LangKotlin,
	".scala":  LangScala,
	".sc":     LangScala,
	".swift":  LangSwift,
	".lua":    LangLua,
	".sh":     LangShell,
	".bash":   LangShell,
	".ex":     LangElixir,
	".exs":    LangElixir,
	".zig":    LangZig,
	".ps1":    LangPowerShell,
	".psm1":   LangPowerShell,
	".jl":     LangJulia,
	".m":      LangObjectiveC,
	".mm":     LangObjectiveC,
	".vue":    LangVue,
	".svelte": LangSvelte,
}

// CodeChunk represents a semantic code chunk with metadata.
type CodeChunk struct {
	Text          string         `json:"text"`
	Metadata      map[string]any `json:"metadata"`
	StartLine     int            `json:"start_line"`
	EndLine       int            `json:"end_line"`
	NodeType      string         `json:"node_type"` // "function", "class", "method", "block", etc.
	Name          string         `json:"name"`      // e.g. function/class name
	OutboundCalls []string       `json:"outbound_calls,omitempty"`
	// LogicalName is set on the pieces of an oversized declaration that
	// splitOversizedChunk cut up ("Foo_part1", "Foo_part2" ...) and holds the
	// declaration's own name ("Foo"). Passages keep the piece names for
	// retrieval; the code graph uses LogicalName so one declaration stays one
	// symbol. Empty for every chunk that is not a piece of a split declaration.
	LogicalName string `json:"logical_name,omitempty"`
	// Callable is set on a JavaScript or TypeScript constant that holds a
	// function (const load = () => {...}): the code graph charges the calls in
	// it to its name, as for a function declaration.
	Callable bool `json:"callable,omitempty"`
	// DeclLine is the line of the declaration itself when decorators or
	// annotations come first; StartLine is the line of the first of them. 0
	// means StartLine.
	DeclLine int `json:"decl_line,omitempty"`
}

// ASTChunkerConfig holds configuration for the AST chunker.
type ASTChunkerConfig struct {
	// MaxChunkSize is the maximum number of characters per chunk.
	MaxChunkSize int

	// ChunkOverlap is the number of overlapping characters at boundaries.
	ChunkOverlap int

	// AddLineNumbers prepends line numbers to each line of the chunk.
	AddLineNumbers bool

	// ChunkExpansion prepends parent scope context as a header comment to each chunk.
	// E.g. "// File: api.py | Scope: Calculator > add"
	// This improves embedding quality by giving LLMs semantic context.
	// Only effective when tree-sitter is enabled (-tags treesitter).
	ChunkExpansion bool

	// SignaturesOnly extracts only function/class/struct signatures and docstrings,
	// omitting large implementation bodies to optimize embedding throughput and speed.
	SignaturesOnly bool
}

// DefaultASTChunkerConfig returns reasonable defaults.
func DefaultASTChunkerConfig() ASTChunkerConfig {
	return ASTChunkerConfig{
		MaxChunkSize:   1500,
		ChunkOverlap:   100,
		AddLineNumbers: true,
		ChunkExpansion: false,
	}
}

// TreeSitterAvailable reports whether tree-sitter support is compiled in.
// Use this to check at runtime: if chunking.TreeSitterAvailable() { ... }
func TreeSitterAvailable() bool {
	return treeSitterAvailable
}

// ASTChunker splits code into semantic chunks using AST analysis.
type ASTChunker struct {
	config ASTChunkerConfig
}

// NewASTChunker creates a new AST-aware chunker.
func NewASTChunker(config ASTChunkerConfig) *ASTChunker {
	return &ASTChunker{config: config}
}

// Label is the language as passages name it.
func (l Language) Label() string {
	if l == LangTSX {
		l = LangTypeScript
	}
	return string(l)
}

// DetectLanguage determines the programming language from the filename.
func DetectLanguage(filename string) Language {
	ext := strings.ToLower(filepath.Ext(filename))
	if lang, ok := extensionMap[ext]; ok {
		return lang
	}
	return LangUnknown
}

// IsCodeSourceFile returns true if the filename has a known code extension
// with full AST/regex support (subset of IsCodeFile).
func IsCodeSourceFile(filename string) bool {
	return DetectLanguage(filename) != LangUnknown
}

// ChunkCode splits source code into semantic chunks.
// It uses Go's native AST parser for Go files, and regex-based boundary
// detection for other supported languages. For unknown languages, it
// falls back to sliding window chunking.
func (c *ASTChunker) ChunkCode(source, filename string) []CodeChunk {
	lang := DetectLanguage(filename)

	var chunks []CodeChunk
	switch lang {
	case LangGo:
		// Go always uses native go/ast (no tree-sitter needed).
		chunks = c.chunkGo(source, filename)
	case LangPython, LangJavaScript, LangTypeScript, LangTSX, LangJava, LangCSharp, LangC, LangCPP, LangRust, LangRuby, LangPHP, LangKotlin, LangScala, LangSwift, LangLua, LangShell, LangElixir, LangZig, LangPowerShell, LangJulia, LangObjectiveC, LangVue, LangSvelte:
		// Try tree-sitter first (if compiled with -tags treesitter).
		chunks = treeSitterChunk(source, filename, lang, c.config)
		if chunks == nil {
			// Fall back to regex-based boundary detection.
			chunks = c.chunkByRegex(source, filename, lang)
		}
	default:
		chunks = c.chunkSlidingWindow(source, filename, lang)
	}

	return c.postProcess(chunks)
}

// postProcess splits oversized chunks and adds line numbers.
func (c *ASTChunker) postProcess(chunks []CodeChunk) []CodeChunk {
	var result []CodeChunk
	for _, chunk := range chunks {
		if len(chunk.Text) > c.config.MaxChunkSize {
			split := c.splitOversizedChunk(chunk)
			result = append(result, split...)
		} else {
			result = append(result, chunk)
		}
	}

	if c.config.AddLineNumbers {
		for i := range result {
			result[i].Text = addLineNumbers(result[i].Text, result[i].StartLine)
		}
	}

	return result
}

// chunkGo uses Go's native AST parser for precise function/type boundaries.
func (c *ASTChunker) chunkGo(source, filename string) []CodeChunk {
	fset := token.NewFileSet()
	// The chunker reads declarations, positions and doc comments, never the
	// identifier resolution of go/parser (ast.Ident.Obj, ast.File.Scope), so
	// that pass is skipped.
	file, err := parser.ParseFile(fset, filename, source, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		// Fall back to regex if AST parse fails.
		return c.chunkByPattern(source, filename, goPatterns(), LangGo)
	}
	return c.chunkGoFile(fset, file, source, filename)
}

// ChunkGoFile is ChunkCode for a Go file the caller has already parsed, so a
// caller that needs the syntax tree for more than chunking (the code graph
// extractor) parses the file once. file must be the error-free result of
// parsing source with parser.ParseComments (the chunks start at the doc
// comments) and fset the file set it was parsed with; filename is the path
// recorded in the chunk metadata. The chunks are those of
// ChunkCode(source, filename).
func (c *ASTChunker) ChunkGoFile(fset *token.FileSet, file *ast.File, source, filename string) []CodeChunk {
	return c.postProcess(c.chunkGoFile(fset, file, source, filename))
}

// chunkGoFile cuts a parsed Go file into its preamble and one chunk per
// top-level declaration.
func (c *ASTChunker) chunkGoFile(fset *token.FileSet, file *ast.File, source, filename string) []CodeChunk {
	var chunks []CodeChunk
	lines := strings.Split(source, "\n")

	// Extract package + imports as a preamble chunk.
	preambleEnd := 0
	if file.Name != nil {
		preambleEnd = fset.Position(file.Name.End()).Line
	}
	for _, imp := range file.Imports {
		end := fset.Position(imp.End()).Line
		if end > preambleEnd {
			preambleEnd = end
		}
	}
	// Check for import block close paren.
	for _, decl := range file.Decls {
		if genDecl, ok := decl.(*ast.GenDecl); ok && genDecl.Tok == token.IMPORT {
			end := fset.Position(genDecl.End()).Line
			if end > preambleEnd {
				preambleEnd = end
			}
		}
	}

	if preambleEnd > 0 {
		text := joinLines(lines, 0, preambleEnd)
		if strings.TrimSpace(text) != "" {
			chunks = append(chunks, CodeChunk{
				Text:      text,
				StartLine: 1,
				EndLine:   preambleEnd,
				NodeType:  "preamble",
				Name:      "imports",
				Metadata: map[string]any{
					"language":  "go",
					"file_path": filename,
					"node_type": "preamble",
				},
			})
		}
	}

	// Extract each top-level declaration.
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			start := fset.Position(d.Pos()).Line
			end := fset.Position(d.End()).Line

			name := d.Name.Name
			nodeType := "function"
			if d.Recv != nil {
				nodeType = "method"
				if len(d.Recv.List) > 0 {
					recvType := exprName(d.Recv.List[0].Type)
					name = recvType + "." + name
				}
			}

			// Include preceding comment group.
			if d.Doc != nil {
				docStart := fset.Position(d.Doc.Pos()).Line
				if docStart < start {
					start = docStart
				}
			}

			text := joinLines(lines, start-1, end)
			if c.config.SignaturesOnly && d.Type != nil {
				sigEnd := fset.Position(d.Type.End()).Line
				if sigEnd >= start && sigEnd <= len(lines) {
					text = joinLines(lines, start-1, sigEnd)
					end = sigEnd
				}
			}
			chunks = append(chunks, CodeChunk{
				Text:      text,
				StartLine: start,
				EndLine:   end,
				NodeType:  nodeType,
				Name:      name,
				Metadata: map[string]any{
					"language":  "go",
					"file_path": filename,
					"node_type": nodeType,
					"name":      name,
				},
			})

		case *ast.GenDecl:
			if d.Tok == token.IMPORT {
				continue // Already in preamble.
			}
			start := fset.Position(d.Pos()).Line
			end := fset.Position(d.End()).Line

			if d.Doc != nil {
				docStart := fset.Position(d.Doc.Pos()).Line
				if docStart < start {
					start = docStart
				}
			}

			nodeType := "type"
			name := ""
			if d.Tok == token.TYPE && len(d.Specs) > 0 {
				if ts, ok := d.Specs[0].(*ast.TypeSpec); ok {
					name = ts.Name.Name
					if _, ok := ts.Type.(*ast.InterfaceType); ok {
						nodeType = "interface"
					} else if _, ok := ts.Type.(*ast.StructType); ok {
						nodeType = "struct"
					}
				}
			} else if d.Tok == token.VAR || d.Tok == token.CONST {
				nodeType = strings.ToLower(d.Tok.String())
				if len(d.Specs) > 0 {
					if vs, ok := d.Specs[0].(*ast.ValueSpec); ok && len(vs.Names) > 0 {
						name = vs.Names[0].Name
					}
				}
			}

			text := joinLines(lines, start-1, end)
			chunks = append(chunks, CodeChunk{
				Text:      text,
				StartLine: start,
				EndLine:   end,
				NodeType:  nodeType,
				Name:      name,
				Metadata: map[string]any{
					"language":  "go",
					"file_path": filename,
					"node_type": nodeType,
					"name":      name,
				},
			})
		}
	}

	if len(chunks) == 0 {
		// No declarations found; use entire file.
		return c.chunkSlidingWindow(source, filename, LangGo)
	}
	if !c.config.SignaturesOnly {
		chunks = withGoNotes(chunks, lines, filename)
	}
	return chunks
}

// minNoteWords is the length from which a comment that belongs to no
// declaration gets a chunk of its own. Shorter ones are section headings, which
// say nothing to a search on their own.
const minNoteWords = 5

// withGoNotes adds the comments between the declarations and after the last
// one, which go/ast attaches to none of them, in the order of the file.
func withGoNotes(chunks []CodeChunk, lines []string, filename string) []CodeChunk {
	out := make([]CodeChunk, 0, len(chunks))
	note := func(from, to int) { // lines from..to, counted from 1
		for from <= to && strings.TrimSpace(lines[from-1]) == "" {
			from++
		}
		for to >= from && strings.TrimSpace(lines[to-1]) == "" {
			to--
		}
		if from > to {
			return
		}
		text := joinLines(lines, from-1, to)
		words := 0
		for _, w := range strings.Fields(text) {
			if strings.ContainsFunc(w, unicode.IsLetter) {
				words++
			}
		}
		if words < minNoteWords {
			return
		}
		out = append(out, CodeChunk{
			Text:      text,
			StartLine: from,
			EndLine:   to,
			NodeType:  "block",
			Name:      fmt.Sprintf("gap_%d", from),
			Metadata: map[string]any{
				"language":  "go",
				"file_path": filename,
				"node_type": "block",
			},
		})
	}
	end := 0
	for _, ch := range chunks {
		note(end+1, ch.StartLine-1)
		out = append(out, ch)
		end = max(end, ch.EndLine)
	}
	note(end+1, len(lines))
	return out
}

// boundaryPattern defines a regex pattern for detecting code boundaries.
type boundaryPattern struct {
	Pattern  *regexp.Regexp
	NodeType string
}

// boundary represents a detected code boundary at a specific line.
type boundary struct {
	line     int
	nodeType string
	name     string
}

// pythonPatterns returns patterns for Python code boundaries.
func pythonPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^def\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^    def\s+(\w+)`), "method"},
		{regexp.MustCompile(`(?m)^async\s+def\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^    async\s+def\s+(\w+)`), "method"},
	}
}

// jstsPatterns returns patterns for JavaScript/TypeScript boundaries.
func jstsPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^(?:export\s+)?class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^(?:export\s+)?(?:async\s+)?function\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^(?:export\s+)?const\s+(\w+)\s*=\s*(?:async\s+)?\(`), "function"},
		{regexp.MustCompile(`(?m)^(?:export\s+)?(?:default\s+)?interface\s+(\w+)`), "interface"},
		{regexp.MustCompile(`(?m)^(?:export\s+)?type\s+(\w+)`), "type"},
	}
}

// javaPatterns returns patterns for Java/C# boundaries.
func javaPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^(?:public|private|protected)?\s*(?:static\s+)?class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^(?:public|private|protected)?\s*(?:static\s+)?interface\s+(\w+)`), "interface"},
		{regexp.MustCompile(`(?m)^\s*(?:public|private|protected)?\s*(?:static\s+)?(?:\w+\s+)+(\w+)\s*\(`), "method"},
	}
}

// cPatterns returns patterns for C/C++ boundaries.
func cPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^(?:class|struct)\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^(?:static\s+)?(?:inline\s+)?(?:\w+[\s*]+)+(\w+)\s*\([^)]*\)\s*\{`), "function"},
		{regexp.MustCompile(`(?m)^namespace\s+(\w+)`), "namespace"},
		{regexp.MustCompile(`(?m)^#define\s+(\w+)`), "macro"},
	}
}

// rustPatterns returns patterns for Rust boundaries.
func rustPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^pub\s+(?:async\s+)?fn\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^fn\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^(?:pub\s+)?struct\s+(\w+)`), "struct"},
		{regexp.MustCompile(`(?m)^(?:pub\s+)?enum\s+(\w+)`), "enum"},
		{regexp.MustCompile(`(?m)^(?:pub\s+)?trait\s+(\w+)`), "trait"},
		{regexp.MustCompile(`(?m)^impl(?:<[^>]+>)?\s+(\w+)`), "impl"},
		{regexp.MustCompile(`(?m)^(?:pub\s+)?mod\s+(\w+)`), "module"},
	}
}

// goPatterns returns fallback regex patterns for Go (when AST parse fails).
func goPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^func\s+\((\w+)\s+[^)]+\)\s+(\w+)\s*\(`), "method"},
		{regexp.MustCompile(`(?m)^func\s+(\w+)\s*\(`), "function"},
		{regexp.MustCompile(`(?m)^type\s+(\w+)\s+struct`), "struct"},
		{regexp.MustCompile(`(?m)^type\s+(\w+)\s+interface`), "interface"},
	}
}

// rubyElixirPatterns returns fallback regex patterns for Ruby/Elixir.
func rubyElixirPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*def\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*defp?\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^\s*module\s+(\w+)`), "module"},
		{regexp.MustCompile(`(?m)^\s*defmodule\s+(\w+)`), "module"},
		{regexp.MustCompile(`(?m)^\s*defstruct\b`), "struct"},
	}
}

// phpPatterns returns fallback regex patterns for PHP.
func phpPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*(?:public|private|protected|static)?\s*function\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^\s*interface\s+(\w+)`), "interface"},
		{regexp.MustCompile(`(?m)^\s*trait\s+(\w+)`), "trait"},
	}
}

// swiftPatterns returns fallback regex patterns for Swift.
func swiftPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*(?:public|private|internal|open)?\s*func\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*(?:public|private|internal|open)?\s*class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?m)^\s*(?:public|private|internal|open)?\s*struct\s+(\w+)`), "struct"},
		{regexp.MustCompile(`(?m)^\s*(?:public|private|internal|open)?\s*protocol\s+(\w+)`), "interface"},
		{regexp.MustCompile(`(?m)^\s*(?:public|private|internal|open)?\s*enum\s+(\w+)`), "enum"},
	}
}

// luaPatterns returns fallback regex patterns for Lua.
func luaPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*function\s+(\w[\w.]*)\s*\(`), "function"},
		{regexp.MustCompile(`(?m)^\s*local\s+function\s+(\w+)\s*\(`), "function"},
		{regexp.MustCompile(`(?m)^\s*(\w+)\s*=\s*function\s*\(`), "function"},
	}
}

// shellPatterns returns fallback regex patterns for shell scripts.
func shellPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*function\s+([\w:.-]+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*([\w:.-]+)\s*\(\)`), "function"},
	}
}

// powershellPatterns returns fallback regex patterns for PowerShell.
func powershellPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?mi)^\s*function\s+(\w[\w-]*)`), "function"},
		{regexp.MustCompile(`(?mi)^\s*class\s+(\w+)`), "class"},
		{regexp.MustCompile(`(?mi)^\s*filter\s+(\w+)`), "function"},
	}
}

// juliaPatterns returns fallback regex patterns for Julia.
func juliaPatterns() []boundaryPattern {
	return []boundaryPattern{
		{regexp.MustCompile(`(?m)^\s*function\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*macro\s+(\w+)`), "function"},
		{regexp.MustCompile(`(?m)^\s*(?:mutable\s+)?struct\s+(\w+)`), "struct"},
		{regexp.MustCompile(`(?m)^\s*abstract\s+type\s+(\w+)`), "type"},
		{regexp.MustCompile(`(?m)^\s*module\s+(\w+)`), "module"},
	}
}

// chunkByRegex dispatches to the appropriate regex patterns for a language.
// Used as fallback when tree-sitter is not available.
func (c *ASTChunker) chunkByRegex(source, filename string, lang Language) []CodeChunk {
	switch lang {
	case LangPython:
		return c.chunkByPattern(source, filename, pythonPatterns(), lang)
	case LangJavaScript, LangTypeScript, LangTSX, LangVue, LangSvelte:
		return c.chunkByPattern(source, filename, jstsPatterns(), lang)
	case LangJava, LangCSharp, LangKotlin, LangScala:
		return c.chunkByPattern(source, filename, javaPatterns(), lang)
	case LangC, LangCPP, LangObjectiveC:
		return c.chunkByPattern(source, filename, cPatterns(), lang)
	case LangRust, LangZig:
		return c.chunkByPattern(source, filename, rustPatterns(), lang)
	case LangRuby, LangElixir:
		return c.chunkByPattern(source, filename, rubyElixirPatterns(), lang)
	case LangPHP:
		return c.chunkByPattern(source, filename, phpPatterns(), lang)
	case LangSwift:
		return c.chunkByPattern(source, filename, swiftPatterns(), lang)
	case LangLua:
		return c.chunkByPattern(source, filename, luaPatterns(), lang)
	case LangShell:
		return c.chunkByPattern(source, filename, shellPatterns(), lang)
	case LangPowerShell:
		return c.chunkByPattern(source, filename, powershellPatterns(), lang)
	case LangJulia:
		return c.chunkByPattern(source, filename, juliaPatterns(), lang)
	default:
		return c.chunkSlidingWindow(source, filename, lang)
	}
}

// chunkByPattern splits source code using regex boundary patterns.
// It finds all boundary locations, then groups lines between boundaries
// into semantic chunks.
func (c *ASTChunker) chunkByPattern(source, filename string, patterns []boundaryPattern, lang Language) []CodeChunk {
	lines := strings.Split(source, "\n")
	if len(lines) == 0 {
		return nil
	}

	// Find all boundary lines.
	var boundaries []boundary

	for _, p := range patterns {
		matches := p.Pattern.FindAllStringSubmatchIndex(source, -1)
		for _, match := range matches {
			// Convert byte offset to line number.
			lineNum := strings.Count(source[:match[0]], "\n")
			name := ""
			if len(match) >= 4 {
				name = source[match[2]:match[3]]
			}
			boundaries = append(boundaries, boundary{
				line:     lineNum,
				nodeType: p.NodeType,
				name:     name,
			})
		}
	}

	if len(boundaries) == 0 {
		return c.chunkSlidingWindow(source, filename, lang)
	}

	// Sort boundaries by line number.
	sortBoundariesSlice(boundaries)

	// Remove duplicate lines (multiple patterns matching same line).
	deduped := []boundary{boundaries[0]}
	for i := 1; i < len(boundaries); i++ {
		if boundaries[i].line != boundaries[i-1].line {
			deduped = append(deduped, boundaries[i])
		}
	}
	boundaries = deduped

	var chunks []CodeChunk

	// Preamble before first boundary.
	if boundaries[0].line > 0 {
		text := joinLines(lines, 0, boundaries[0].line)
		if strings.TrimSpace(text) != "" {
			chunks = append(chunks, CodeChunk{
				Text:      text,
				StartLine: 1,
				EndLine:   boundaries[0].line,
				NodeType:  "preamble",
				Name:      "imports",
				Metadata: map[string]any{
					"language":  lang.Label(),
					"file_path": filename,
					"node_type": "preamble",
				},
			})
		}
	}

	// Each boundary to the next.
	for i, b := range boundaries {
		startLine := b.line
		var endLine int
		if i+1 < len(boundaries) {
			endLine = boundaries[i+1].line
		} else {
			endLine = len(lines)
		}

		text := joinLines(lines, startLine, endLine)
		if c.config.SignaturesOnly && (b.nodeType == "function" || b.nodeType == "method") {
			sigEnd := startLine + 1
			for l := startLine; l < endLine && l < startLine+5; l++ {
				sigEnd = l + 1
				lineStr := lines[l]
				if strings.Contains(lineStr, "{") || strings.HasSuffix(strings.TrimSpace(lineStr), ":") {
					break
				}
			}
			text = joinLines(lines, startLine, sigEnd)
			endLine = sigEnd
		}
		if strings.TrimSpace(text) == "" {
			continue
		}

		chunks = append(chunks, CodeChunk{
			Text:      text,
			StartLine: startLine + 1,
			EndLine:   endLine,
			NodeType:  b.nodeType,
			Name:      b.name,
			Metadata: map[string]any{
				"language":  lang.Label(),
				"file_path": filename,
				"node_type": b.nodeType,
				"name":      b.name,
			},
		})
	}

	return chunks
}

// chunkSlidingWindow provides fallback chunking with a sliding window.
func (c *ASTChunker) chunkSlidingWindow(source, filename string, lang Language) []CodeChunk {
	lines := strings.Split(source, "\n")
	if len(lines) == 0 {
		return nil
	}

	maxLines := c.config.MaxChunkSize / 40 // ~40 chars per line estimate
	if maxLines < 10 {
		maxLines = 10
	}
	overlapLines := c.config.ChunkOverlap / 40
	if overlapLines < 2 {
		overlapLines = 2
	}

	var chunks []CodeChunk
	for start := 0; start < len(lines); {
		end := start + maxLines
		if end > len(lines) {
			end = len(lines)
		}

		text := joinLines(lines, start, end)
		if strings.TrimSpace(text) != "" {
			chunks = append(chunks, CodeChunk{
				Text:      text,
				StartLine: start + 1,
				EndLine:   end,
				NodeType:  "block",
				Name:      fmt.Sprintf("block_%d", start+1),
				Metadata: map[string]any{
					"language":  lang.Label(),
					"file_path": filename,
					"node_type": "block",
				},
			})
		}

		step := maxLines - overlapLines
		if step < 1 {
			step = 1
		}
		start += step
	}

	return chunks
}

// IsTestSymbol reports whether the file or symbol name indicates a test.
func IsTestSymbol(filePath, name string) bool {
	base := filepath.Base(filePath)
	if strings.HasSuffix(base, "_test.go") ||
		strings.HasPrefix(base, "test_") ||
		strings.HasSuffix(base, "_test.py") ||
		strings.HasSuffix(base, ".spec.ts") ||
		strings.HasSuffix(base, ".spec.js") ||
		strings.HasSuffix(base, ".test.ts") ||
		strings.HasSuffix(base, ".test.js") ||
		strings.HasSuffix(base, "Test.java") {
		return true
	}
	if strings.HasPrefix(name, "Test") ||
		strings.HasPrefix(name, "Benchmark") ||
		strings.HasPrefix(name, "Fuzz") ||
		strings.HasPrefix(name, "test_") {
		return true
	}
	return false
}

// splitOversizedChunk splits a chunk that exceeds MaxChunkSize into smaller pieces with overlap.
func (c *ASTChunker) splitOversizedChunk(chunk CodeChunk) []CodeChunk {
	lines := strings.Split(chunk.Text, "\n")
	maxLines := c.config.MaxChunkSize / 40
	if maxLines < 10 {
		maxLines = 10
	}

	overlapLines := c.config.ChunkOverlap / 40
	if overlapLines < 1 && c.config.ChunkOverlap > 0 {
		overlapLines = 2
	}
	if overlapLines >= maxLines {
		overlapLines = maxLines / 2
	}

	var result []CodeChunk
	for start := 0; start < len(lines); {
		end := start + maxLines
		if end > len(lines) {
			end = len(lines)
		}

		text := strings.Join(lines[start:end], "\n")
		if strings.TrimSpace(text) != "" {
			partNum := len(result) + 1
			result = append(result, CodeChunk{
				Text:        text,
				StartLine:   chunk.StartLine + start,
				EndLine:     chunk.StartLine + end - 1,
				NodeType:    chunk.NodeType,
				Name:        fmt.Sprintf("%s_part%d", chunk.Name, partNum),
				LogicalName: chunk.Name,
				Callable:    chunk.Callable,
				DeclLine:    chunk.DeclLine,
				Metadata:    copyMetadata(chunk.Metadata),
			})
		}

		if end >= len(lines) {
			break
		}
		start = end - overlapLines
		if start < 0 {
			start = 0
		}
	}

	return result
}

// Chunk implements the gleann Chunker interface — splits text with no metadata.
func (c *ASTChunker) Chunk(text string) []string {
	chunks := c.ChunkCode(text, "unknown.txt")
	result := make([]string, len(chunks))
	for i, ch := range chunks {
		result[i] = ch.Text
	}
	return result
}

// ChunkWithMetadata implements the gleann Chunker interface with rich symbol metadata and context headers.
func (c *ASTChunker) ChunkWithMetadata(text string, metadata map[string]any) []Chunk {
	filename := "unknown.txt"
	if fp, ok := metadata["file"].(string); ok && fp != "" {
		filename = fp
	} else if fp, ok := metadata["file_path"].(string); ok && fp != "" {
		filename = fp
	} else if src, ok := metadata["source"].(string); ok && src != "" {
		filename = src
	}

	chunks := c.ChunkCode(text, filename)
	if len(chunks) == 0 && strings.TrimSpace(text) != "" {
		// Fallback for files with no extracted symbols
		chunks = []CodeChunk{{
			Text:      text,
			StartLine: 1,
			EndLine:   strings.Count(text, "\n") + 1,
			NodeType:  "file",
			Name:      filepath.Base(filename),
		}}
	}

	lang := DetectLanguage(filename)
	ext := FileExt(filename)
	isVendor := strings.Contains(filename, "vendor/") || strings.Contains(filename, "third_party/")

	items := make([]Chunk, len(chunks))
	for i, ch := range chunks {
		merged := copyMetadata(metadata)
		for k, v := range ch.Metadata {
			merged[k] = v
		}

		if _, exists := merged["source"]; !exists {
			merged["source"] = filename
		}
		if _, exists := merged["file"]; !exists {
			merged["file"] = filename
		}
		merged["start_line"] = ch.StartLine
		merged["end_line"] = ch.EndLine
		merged["node_type"] = ch.NodeType
		merged["kind"] = ch.NodeType
		merged["lang"] = lang.Label()
		merged["ext"] = ext
		merged["is_test"] = IsTestSymbol(filename, ch.Name)
		merged["is_vendor"] = isVendor
		merged["chunk_index"] = i
		merged["total_chunks"] = len(chunks)

		fqn := ch.Name
		if fqn == "" {
			fqn = filepath.Base(filename)
		} else if !strings.Contains(fqn, "/") && !strings.Contains(fqn, ":") {
			fqn = filename + ":" + ch.Name
		}
		merged["fqn"] = fqn
		if ch.Name != "" {
			merged["name"] = ch.Name
		}

		// Extract first line as signature
		firstLine := strings.TrimSpace(strings.SplitN(ch.Text, "\n", 2)[0])
		if len(firstLine) > 120 {
			firstLine = firstLine[:120]
		}
		merged["signature"] = firstLine

		// Prepend context header comment for LLM & embedding alignment
		commentPrefix := "//"
		if lang == LangPython || lang == LangRuby || lang == LangElixir || ext == ".sh" || ext == ".bash" {
			commentPrefix = "#"
		}
		header := fmt.Sprintf("%s file: %s — %s\n", commentPrefix, filename, fqn)
		chunkText := ch.Text
		if !strings.HasPrefix(chunkText, commentPrefix+" file:") {
			chunkText = header + chunkText
		}

		items[i] = Chunk{
			Text:     chunkText,
			Metadata: merged,
		}
	}
	return items
}

// --- Helpers ---

// joinLines joins lines[start:end] with newline.
func joinLines(lines []string, start, end int) string {
	if start < 0 {
		start = 0
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start >= end {
		return ""
	}
	return strings.Join(lines[start:end], "\n")
}

// addLineNumbers prepends line numbers to each line.
func addLineNumbers(text string, startLine int) string {
	lines := strings.Split(text, "\n")
	lastLine := startLine + len(lines) - 1
	width := len(fmt.Sprintf("%d", lastLine))

	var sb strings.Builder
	for i, line := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%*d|%s", width, startLine+i, line)
	}
	return sb.String()
}

// exprName extracts the type name from a Go AST expression.
func exprName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return exprName(e.X)
	case *ast.SelectorExpr:
		return exprName(e.X) + "." + e.Sel.Name
	case *ast.IndexExpr:
		return exprName(e.X)
	case *ast.IndexListExpr:
		return exprName(e.X)
	default:
		return ""
	}
}

// sortBoundariesSlice sorts a slice of boundaries by line number.
func sortBoundariesSlice(boundaries []boundary) {
	sort.Slice(boundaries, func(i, j int) bool {
		return boundaries[i].line < boundaries[j].line
	})
}

// copyMetadata makes a shallow copy of a metadata map.
func copyMetadata(m map[string]any) map[string]any {
	if m == nil {
		return make(map[string]any)
	}
	cp := make(map[string]any, len(m))
	for k, v := range m {
		cp[k] = v
	}
	return cp
}
