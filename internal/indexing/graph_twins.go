package indexing

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/tevfik/gleann/internal/graph/indexer"
	"github.com/tevfik/gleann/internal/graphstore"
	"github.com/tevfik/gleann/modules/chunking"
)

// A symbol's FQN is "<package>.<name>", and a package is a directory. Two
// files of one directory can declare the same name: static functions in C,
// functions of Python or JavaScript modules, init functions and build-tag
// variants in Go. The first file keeps the plain FQN; the declaration of
// another file is its twin and carries its file name in its FQN,
// "c/util.c.helper" beside "c.helper". It still ends in ".helper", so a lookup
// by name finds both.

// twinFQN returns the FQN of the declaration plain when file is not the one
// that owns the plain name. pkg is the FQN prefix of file's package.
func twinFQN(pkg, file, plain string) string {
	rest := strings.TrimPrefix(plain, pkg+".")
	if pkg == "" {
		return path.Base(file) + "." + plain
	}
	return pkg + "/" + path.Base(file) + "." + rest
}

// plainFQN returns the FQN a declaration of file has, or would have, as the
// only one of its name; twin reports whether fqn is a twin's.
func plainFQN(fqn, file string) (plain string, twin bool) {
	base := path.Base(file) + "."
	if rest, ok := strings.CutPrefix(fqn, base); ok {
		return rest, true
	}
	if i := strings.Index(fqn, "/"+base); i >= 0 {
		return fqn[:i] + "." + fqn[i+1+len(base):], true
	}
	return fqn, false
}

// langFamily groups the languages whose files call each other by name.
func langFamily(file string) chunking.Language {
	switch lang := chunking.DetectLanguage(file); lang {
	case chunking.LangTypeScript, chunking.LangTSX, chunking.LangSvelte, chunking.LangVue:
		return chunking.LangJavaScript
	case chunking.LangCPP, chunking.LangObjectiveC:
		return chunking.LangC
	default:
		return lang
	}
}

// callsInto reports whether code of file from can call a declaration of file to
// by its name: in one language, or in two that share their classes.
func callsInto(from, to string) bool {
	group := func(file string) chunking.Language {
		switch lang := langFamily(file); lang {
		case chunking.LangKotlin, chunking.LangScala:
			return chunking.LangJava
		case chunking.LangSwift:
			return chunking.LangC
		default:
			return lang
		}
	}
	return group(from) == group(to)
}

// isForward reports whether a C or C++ symbol announces something defined
// elsewhere, as a function prototype does.
func isForward(file, kind string) bool {
	return kind == "declaration" && langFamily(file) == chunking.LangC
}

// hasTwins reports whether a second declaration of the same name is another
// entity. A namespace, a module, a Rust impl block and a class of a language
// with open or partial classes are continued across files. (A prototype is a
// symbol beside the definition, but no callee: see memberIndex.resolve.)
func hasTwins(file, kind string) bool {
	switch kind {
	case "namespace", "module", "impl", "script":
		return false
	case "class":
		switch chunking.DetectLanguage(file) {
		case chunking.LangRuby, chunking.LangSwift, chunking.LangCSharp:
			return false
		}
	}
	return true
}

// renameTwins gives the declarations of fg whose plain FQN belongs to another
// file their own FQN, in the file's edges too: inside a file its own
// declaration is the one meant. taken reports whether another file owns a
// plain FQN. It returns the new FQNs.
func renameTwins(fg *indexer.FileGraph, taken func(fqn string) bool) []string {
	calls := make(map[string]bool, len(fg.Calls))
	for _, e := range fg.Calls {
		calls[e.CallerFQN] = true
	}
	renamed := make(map[string]string)
	var out []string
	for i := range fg.Symbols {
		s := &fg.Symbols[i]
		if s.File == "" || !taken(s.FQN) || !hasTwins(s.File, s.Kind) {
			continue
		}
		if s.Name == "_" && !calls[s.FQN] {
			continue // "var _ I = T{}" says nothing a graph could show
		}
		fqn := twinFQN(fg.Package, s.File, s.FQN)
		renamed[s.FQN] = fqn
		s.FQN = fqn
		out = append(out, fqn)
	}
	if len(renamed) == 0 {
		return nil
	}
	to := func(fqn *string) {
		if n, ok := renamed[*fqn]; ok {
			*fqn = n
		}
	}
	for i := range fg.Declares {
		to(&fg.Declares[i].SymbolFQN)
	}
	for i := range fg.Calls {
		to(&fg.Calls[i].CallerFQN)
		to(&fg.Calls[i].CalleeFQN)
	}
	for i := range fg.Implements {
		to(&fg.Implements[i].ImplFQN)
		to(&fg.Implements[i].IfaceFQN)
	}
	for i := range fg.References {
		to(&fg.References[i].RefererFQN)
		to(&fg.References[i].RefereeFQN)
	}
	return out
}

// declarationOwners decides which file keeps the plain FQN of every
// declaration of a full build. A definition goes before a C prototype and a
// file the Go type checker compiled before a variant for another platform;
// otherwise the first file in path order wins.
func declarationOwners(graphs []indexer.FileGraph, compiled func(file string) bool) map[string]string {
	owner := make(map[string]string)
	rank := make(map[string]int)
	for _, fg := range graphs {
		for _, s := range fg.Symbols {
			if s.File == "" {
				continue // callee/type stub, never a declaration
			}
			r := 0
			if isForward(s.File, s.Kind) {
				r = 2
			} else if fg.File.Lang == string(chunking.LangGo) && !compiled(fg.File.Path) {
				r = 1
			}
			if had, ok := rank[s.FQN]; !ok || r < had {
				owner[s.FQN], rank[s.FQN] = fg.File.Path, r
			}
		}
	}
	return owner
}

// claimPlainFQNs lets fg's declarations take the plain FQNs held by a file
// with a lesser claim, as declarationOwners ranks them: a C++ definition that
// arrives after the prototype, or the Go file the type checker compiled after
// a variant for another platform. The other declaration becomes the twin. It
// updates owners.
func claimPlainFQNs(ctx context.Context, g *graphstore.SQLite, fg *indexer.FileGraph, owners map[string]string, compiled func(file string) bool) error {
	rel := fg.File.Path
	held := make(map[string]map[string]graphstore.Symbol) // by file and FQN
	for _, s := range fg.Symbols {
		owner, ok := owners[s.FQN]
		if s.File == "" || !ok || owner == rel || !hasTwins(s.File, s.Kind) {
			continue
		}
		if fg.File.Lang == string(chunking.LangGo) {
			if !compiled(rel) || compiled(owner) {
				continue
			}
		} else if isForward(s.File, s.Kind) || langFamily(owner) != chunking.LangC {
			continue
		}
		if held[owner] == nil {
			syms, err := g.SymbolsInFile(owner)
			if err != nil {
				return fmt.Errorf("looking up the declarations of %s: %w", owner, err)
			}
			held[owner] = make(map[string]graphstore.Symbol, len(syms))
			for _, o := range syms {
				held[owner][o.FQN] = o
			}
		}
		o, ok := held[owner][s.FQN]
		if !ok || fg.File.Lang != string(chunking.LangGo) && !isForward(owner, o.Kind) {
			continue
		}
		if err := g.RenameDeclaration(ctx, s.FQN, twinFQN(fg.Package, owner, s.FQN)); err != nil {
			return err
		}
		delete(owners, s.FQN)
	}
	return nil
}

// markTwinsDirty marks the files dirty that hold a twin of a declaration file
// no longer has: the plain name is free, and the twin is to take it.
func markTwinsDirty(ctx context.Context, g *graphstore.SQLite, file string, gone []string) error {
	free := make(map[string]bool, len(gone))
	for _, fqn := range gone {
		if _, twin := plainFQN(fqn, file); !twin {
			free[fqn] = true
		}
	}
	if len(free) == 0 {
		return nil
	}
	siblings, err := g.SymbolsInDir(path.Dir(file))
	if err != nil {
		return fmt.Errorf("looking for other declarations of %s: %w", file, err)
	}
	marked := make(map[string]bool)
	for _, s := range siblings {
		if s.File == file || marked[s.File] {
			continue
		}
		if plain, twin := plainFQN(s.FQN, s.File); twin && free[plain] {
			marked[s.File] = true
			if err := g.MarkFileDirty(ctx, s.File); err != nil {
				return fmt.Errorf("marking %s dirty after %s: %w", s.File, file, err)
			}
		}
	}
	return nil
}

// promotedFirst moves the files that hold a twin whose plain name is free to
// the front: the files calling it are resolved against the final names then.
func promotedFirst(g *graphstore.SQLite, files []string) ([]string, error) {
	var first, rest []string
	for _, f := range files {
		syms, err := g.SymbolsInFile(f)
		if err != nil {
			return nil, err
		}
		var plains []string
		for _, s := range syms {
			if plain, twin := plainFQN(s.FQN, f); twin {
				plains = append(plains, plain)
			}
		}
		owned, err := g.DeclaredFQNs(plains)
		if err != nil {
			return nil, err
		}
		free := false
		for _, p := range plains {
			if _, ok := owned[p]; !ok {
				free = true
			}
		}
		if free {
			first = append(first, f)
		} else {
			rest = append(rest, f)
		}
	}
	return append(first, rest...), nil
}
