package indexer

import (
	"fmt"
	"go/ast"
	"go/token"
	"path/filepath"
	"strings"

	gtypes "github.com/tevfik/gleann/internal/graph/types"
	"github.com/tevfik/gleann/modules/chunking"
)

// collectGoCallQueries inspects Go source with go/ast and returns CALLS edges
// plus callee stub symbols (to be batched into a transaction by the caller).
func collectGoCallQueries(module, relPath, source string, chunks []chunking.CodeChunk) (nodes []gtypes.SymbolNode, edges []gtypes.EdgeCalls, err error) {
	return collectGoCallQueriesOf(parseGoSyntax(relPath, source), module, relPath, chunks)
}

// collectGoCallQueriesOf is collectGoCallQueries over a file that is already
// parsed (see goSyntax).
func collectGoCallQueriesOf(syn *goSyntax, module, relPath string, chunks []chunking.CodeChunk) (nodes []gtypes.SymbolNode, edges []gtypes.EdgeCalls, err error) {
	if syn.err != nil {
		return nil, nil, fmt.Errorf("parse: %w", syn.err)
	}
	file := syn.file

	localFQN, pkgPrefix := buildGoFQNMaps(module, relPath, chunks)

	importMap := goImportMap(file)

	seen := make(map[string]bool) // avoid duplicate edges in same file

	for _, site := range goCallSites(file, localFQN, pkgPrefix) {
		callerFQN := site.caller

		ast.Inspect(site.body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			calleeFQN := resolveCallFQN(call.Fun, importMap, localFQN, pkgPrefix)
			if calleeFQN == "" || calleeFQN == callerFQN {
				return true
			}
			edgeKey := callerFQN + "→" + calleeFQN
			if seen[edgeKey] {
				return true
			}
			seen[edgeKey] = true

			nodes = append(nodes, calleeStub(calleeFQN))
			edges = append(edges, gtypes.EdgeCalls{CallerFQN: callerFQN, CalleeFQN: calleeFQN, Confidence: "extracted"})
			return true
		})
	}
	return nodes, edges, nil
}

// goCallSite is code that runs on behalf of a declared symbol.
type goCallSite struct {
	caller string // FQN
	body   ast.Node
}

// goCallSites lists the function bodies and the initialisers of package-level
// variables of a file. Calls in an initialiser are the variable's: that is
// where command tables and registrations live (var cmd = &Command{Run: func()
// { run() }}).
func goCallSites(file *ast.File, localFQN map[string]string, pkgPrefix string) []goCallSite {
	var sites []goCallSite
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Body != nil {
				sites = append(sites, goCallSite{goCallerFQN(d, localFQN, pkgPrefix), d.Body})
			}
		case *ast.GenDecl:
			if d.Tok != token.VAR {
				continue
			}
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, v := range vs.Values {
					name := vs.Names[0]
					if len(vs.Values) == len(vs.Names) {
						name = vs.Names[i]
					}
					sites = append(sites, goCallSite{resolveFQN(name.Name, localFQN, pkgPrefix), v})
				}
			}
		}
	}
	return sites
}

// goGroupedSpecs returns a declaration for every name of a var, const or type
// declaration the chunker does not name: it keeps a group in one passage,
// named after its first name. A blank variable is listed when its initialiser
// calls something, as the caller of that call.
func goGroupedSpecs(syn *goSyntax) []chunking.CodeChunk {
	if syn == nil || syn.err != nil {
		return nil
	}
	var out []chunking.CodeChunk
	add := func(name, kind string, n ast.Node) {
		out = append(out, chunking.CodeChunk{Name: name, NodeType: kind,
			StartLine: syn.fset.Position(n.Pos()).Line, EndLine: syn.fset.Position(n.End()).Line})
	}
	for _, decl := range syn.file.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for i, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if i == 0 {
					continue
				}
				kind := "type"
				switch s.Type.(type) {
				case *ast.InterfaceType:
					kind = "interface"
				case *ast.StructType:
					kind = "struct"
				}
				add(s.Name.Name, kind, s)
			case *ast.ValueSpec:
				for j, name := range s.Names {
					if i == 0 && j == 0 || name.Name == "_" && !callsSomething(s.Values) {
						continue
					}
					add(name.Name, d.Tok.String(), s)
				}
			}
		}
	}
	return out
}

func callsSomething(values []ast.Expr) bool {
	found := false
	for _, v := range values {
		ast.Inspect(v, func(n ast.Node) bool {
			if _, ok := n.(*ast.CallExpr); ok {
				found = true
			}
			return !found
		})
	}
	return found
}

// goImportMap maps the names a file uses for its imports to their paths. An
// import without an alias gets the last element of its path.
func goImportMap(file *ast.File) map[string]string {
	importMap := make(map[string]string)
	for _, imp := range file.Imports {
		impPath := strings.Trim(imp.Path.Value, `"`)
		alias := ""
		if imp.Name != nil {
			alias = imp.Name.Name
		} else {
			parts := strings.Split(impPath, "/")
			alias = parts[len(parts)-1]
		}
		if alias != "_" && alias != "." {
			importMap[alias] = impPath
		}
	}

	return importMap
}

// resolveCallFQN attempts to convert a call expression function node into a FQN.
// Returns "" for calls that cannot be resolved statically (receiver methods,
// chained field access, etc.).
func resolveCallFQN(fun ast.Expr, imports map[string]string, local map[string]string, pkgPrefix string) string {
	switch f := fun.(type) {
	case *ast.Ident:
		name := f.Name
		if fqn, ok := local[name]; ok {
			return fqn
		}
		// Builtins or same-package functions without a chunk entry.
		return pkgPrefix + "." + name

	case *ast.SelectorExpr:
		ident, ok := f.X.(*ast.Ident)
		if !ok {
			// Chained calls like a.field.Method() — can't resolve statically.
			return ""
		}
		pkgAlias := ident.Name
		funcName := f.Sel.Name

		// Known import: forge.NewClient() → github.com/tevfik/.../forge.NewClient
		if importPath, ok := imports[pkgAlias]; ok {
			return importPath + "." + funcName
		}

		// Local type method: Agent.Run() — check localFQN for "Agent.Run"
		combined := pkgAlias + "." + funcName
		if fqn, ok := local[combined]; ok {
			return fqn
		}

		// Unknown receiver variable (a.Run(), ctx.Done()) — skip.
		// Without type information we'd create bogus FQNs like pkg.a.Run.
		return ""

	case *ast.IndexExpr:
		return resolveCallFQN(f.X, imports, local, pkgPrefix)
	case *ast.IndexListExpr:
		return resolveCallFQN(f.X, imports, local, pkgPrefix)
	}
	return ""
}

// exprTypeName extracts the type name string from a receiver field type expression.
func exprTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return exprTypeName(t.X)
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	}
	return ""
}

// calleeStub builds a minimal SymbolNode for an unknown callee.
func calleeStub(fqn string) gtypes.SymbolNode {
	parts := strings.SplitN(fqn, ".", -1)
	name := parts[len(parts)-1]
	return gtypes.SymbolNode{FQN: fqn, Kind: "function", Name: name}
}

// buildGoFQNMaps builds the name → FQN lookup map shared by the syntactic and
// the exact (go/types) call collectors so both attribute edges to the same
// caller symbols. localFQN maps (logical, already merged) chunk symbol names to
// their FQN; pkgPrefix is the package FQN prefix.
func buildGoFQNMaps(module, relPath string, chunks []chunking.CodeChunk) (localFQN map[string]string, pkgPrefix string) {
	localFQN = make(map[string]string)
	for _, ch := range chunks {
		if ch.Name != "" {
			localFQN[ch.Name] = buildFQNOf(module, relPath, ch.Name)
		}
	}
	pkgDir := filepath.Dir(relPath)
	pkgDir = strings.ReplaceAll(pkgDir, string(filepath.Separator), "/")
	pkgPrefix = module
	if pkgDir != "." {
		pkgPrefix = module + "/" + pkgDir
	}
	return localFQN, pkgPrefix
}

// goCallerFQN resolves the FQN of the function declaring a call site: the
// declared symbol when the file has one, else the package-qualified guess
// (an edge from an undeclared caller is dropped by the sink).
func goCallerFQN(funcDecl *ast.FuncDecl, localFQN map[string]string, pkgPrefix string) string {
	callerName := funcDecl.Name.Name
	if funcDecl.Recv != nil && len(funcDecl.Recv.List) > 0 {
		recvType := exprTypeName(funcDecl.Recv.List[0].Type)
		callerName = recvType + "." + callerName
	}
	if fqn, ok := localFQN[callerName]; ok {
		return fqn
	}
	return pkgPrefix + "." + callerName
}
