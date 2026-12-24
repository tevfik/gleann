package indexer

import (
	"errors"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// LocalTypes resolves the calls of Go files that have no exact resolution: the
// module's dependencies are not downloaded, the package does not compile right
// now, or there is no go command or go.mod at all. It type-checks the sources
// of the tree alone, ignoring every error, and answers for the expressions
// whose types it could still determine: a call through a receiver, a local
// variable or a struct field of a type declared in the tree. The remaining
// calls go to the syntactic resolver. Its edges carry the syntactic label
// "extracted": without the dependencies the answer is not verified by a
// compiler.
//
// Packages are checked on demand and kept, so one LocalTypes serves one build
// or one sync. It is safe for concurrent use.
type LocalTypes struct {
	mods   *ModuleIndex
	module string // fallback module path of a file no module owns
	root   string

	mu       sync.Mutex
	r        *ExactResolver                   // FQN rendering: root, fset and package prefixes
	parsed   map[string]map[string]*ast.File  // directory -> path relative to root -> syntax
	checked  map[string]map[string]*exactFile // directory and package name -> files
	imported map[string]*types.Package        // import path -> package without bodies; nil while in progress
}

// NewLocalTypes returns the fallback resolver of the tree under root.
func NewLocalTypes(modules *ModuleIndex, module, root string) *LocalTypes {
	root = filepath.Clean(root)
	return &LocalTypes{
		mods:   modules,
		module: strings.TrimSuffix(module, "/"),
		root:   root,
		r: &ExactResolver{
			root:      root,
			fset:      token.NewFileSet(),
			pkgPrefix: make(map[*types.Package]string),
		},
		parsed:   make(map[string]map[string]*ast.File),
		checked:  make(map[string]map[string]*exactFile),
		imported: make(map[string]*types.Package),
	}
}

// withFile runs fn on the type-checked view of relPath and reports whether
// there is one.
func (l *LocalTypes) withFile(relPath string, fn func(*exactFile)) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	dir := slashDir(relPath)
	syntax := l.syntaxOf(dir)[relPath]
	if syntax == nil {
		return false
	}
	name := syntax.Name.Name
	key := dir + "\x00" + name
	files, ok := l.checked[key]
	if !ok {
		files = l.checkDir(dir, name)
		l.checked[key] = files
	}
	ef := files[relPath]
	if ef == nil {
		return false
	}
	fn(ef)
	return true
}

func slashDir(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return "."
}

// syntaxOf parses the Go files of a directory. A file with syntax errors is
// kept as far as it was read: its declarations still help its siblings.
func (l *LocalTypes) syntaxOf(dir string) map[string]*ast.File {
	if files, ok := l.parsed[dir]; ok {
		return files
	}
	files := make(map[string]*ast.File)
	l.parsed[dir] = files
	abs := filepath.Join(l.root, filepath.FromSlash(dir))
	entries, err := os.ReadDir(abs)
	if err != nil {
		return files
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(abs, e.Name()))
		if err != nil {
			continue
		}
		rel := e.Name()
		if dir != "." {
			rel = dir + "/" + rel
		}
		if syn := parseGoSyntaxIn(l.r.fset, rel, string(src)); syn.file != nil && syn.file.Name != nil {
			files[rel] = syn.file
		}
	}
	return files
}

// checkDir type-checks package name of a directory with its function bodies.
func (l *LocalTypes) checkDir(dir, name string) map[string]*exactFile {
	info := &types.Info{
		Uses:       make(map[*ast.Ident]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	pkg, rels := l.check(dir, name, dir, true, info)
	if pkg == nil {
		return nil
	}
	files := make(map[string]*exactFile, len(rels))
	for _, rel := range rels {
		files[rel] = &exactFile{r: l.r, file: l.parsed[dir][rel], info: info, prefix: l.r.pkgPrefix[pkg]}
	}
	return files
}

// check type-checks the files of one package. The errors are dropped: what
// could be determined is in info. A panic of the checker on a broken tree
// counts as no result.
func (l *LocalTypes) check(dir, name, path string, bodies bool, info *types.Info) (pkg *types.Package, rels []string) {
	defer func() {
		if recover() != nil {
			pkg, rels = nil, nil
		}
	}()
	syntax := l.syntaxOf(dir)
	for rel, f := range syntax {
		if f.Name.Name == name && (bodies || !strings.HasSuffix(rel, "_test.go")) {
			rels = append(rels, rel)
		}
	}
	if len(rels) == 0 {
		return nil, nil
	}
	sort.Strings(rels)
	files := make([]*ast.File, len(rels))
	for i, rel := range rels {
		files[i] = syntax[rel]
	}
	conf := types.Config{
		Importer:         l,
		IgnoreFuncBodies: !bodies,
		FakeImportC:      true,
		Error:            func(error) {},
	}
	pkg, _ = conf.Check(path, l.r.fset, files, info)
	if pkg != nil {
		prefix := l.prefixOf(rels[0])
		if isExternalTest(rels[0], name) {
			prefix = externalTestPrefix(prefix, name)
		}
		l.r.pkgPrefix[pkg] = prefix
	}
	return pkg, rels
}

// prefixOf is the FQN prefix the extractor gives the declarations of rel.
func (l *LocalTypes) prefixOf(rel string) string {
	if m, ok := l.mods.ModuleFor(rel); ok {
		return m.PrefixFor(rel)
	}
	return buildPkgPrefixOf(l.module, rel)
}

var errNotInTree = errors.New("not a package of the indexed tree")

// Import implements types.Importer for the packages of the tree's modules; any
// other import is unknown and leaves the expressions that use it unresolved.
// The caller holds l.mu (go/types imports during check).
func (l *LocalTypes) Import(path string) (*types.Package, error) {
	if path == "unsafe" {
		return types.Unsafe, nil
	}
	if pkg, ok := l.imported[path]; ok {
		if pkg == nil {
			return nil, errNotInTree // unknown, or an import cycle
		}
		return pkg, nil
	}
	l.imported[path] = nil
	dir, ok := l.dirOf(path)
	if !ok {
		return nil, errNotInTree
	}
	name := ""
	for rel, f := range l.syntaxOf(dir) {
		// Files of package main beside a library are build-ignored helpers.
		if !strings.HasSuffix(rel, "_test.go") && (name == "" || name == "main") {
			name = f.Name.Name
		}
	}
	pkg, _ := l.check(dir, name, path, false, nil)
	if pkg == nil {
		return nil, errNotInTree
	}
	pkg.MarkComplete()
	l.imported[path] = pkg
	return pkg, nil
}

// dirOf returns the directory of an import path, relative to the root.
func (l *LocalTypes) dirOf(path string) (string, bool) {
	for _, m := range l.mods.Modules() {
		rest, ok := strings.CutPrefix(path, m.Path)
		if !ok || (rest != "" && rest[0] != '/') {
			continue
		}
		dir := joinModuleRel(m.Rel, strings.TrimPrefix(rest, "/"))
		if dir == "" {
			dir = "."
		}
		if owner, ok := l.mods.ModuleFor(dir); ok && owner.Dir == m.Dir && len(l.syntaxOf(dir)) > 0 {
			return dir, true
		}
	}
	return "", false
}

// known reports whether the checker determined what fun refers to. If so its
// answer stands, also when that is no function (a conversion, a builtin, a
// variable); otherwise the syntactic resolver may still name an import.
func (ef *exactFile) known(fun ast.Expr) bool {
	switch f := fun.(type) {
	case *ast.Ident:
		return ef.info.Uses[f] != nil
	case *ast.SelectorExpr:
		return ef.info.Selections[f] != nil || ef.info.Uses[f.Sel] != nil
	case *ast.IndexExpr:
		return ef.known(f.X)
	case *ast.IndexListExpr:
		return ef.known(f.X)
	case *ast.ParenExpr:
		return ef.known(f.X)
	}
	return false
}
