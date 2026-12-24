package indexing

import "strings"

// maxMemberCandidates bounds how many same-named members a call may fan out
// to. A name shared by more members of one package than this is too ambiguous
// to link (the call stays external instead of producing noise edges).
const maxMemberCandidates = 8

// memberDecl is one declaration a bare callee name can denote: a member named
// "Type::member" (the naming of the tree-sitter languages: Python, JS/TS, Rust,
// Java, C#, Ruby, PHP, Swift, C++), or a function that has twins
// (graph_twins.go).
type memberDecl struct {
	FQN     string
	Class   string // the Name up to the last "::"; "" for a declaration that is no member
	File    string
	Forward bool // see isForward
}

// memberIndex maps "<package>.<name>" to the members and functions of that name
// declared in the package. The tree-sitter call extractor names a callee by its bare
// identifier in the caller's package ("pkg.add"), which never equals a
// method's FQN ("pkg.Registry::add"); the index lets the write path bind such
// a call to the method(s) it can denote, the same union Kùzu produced at query
// time by base name.
type memberIndex map[string][]memberDecl

func joinFQN(pkg, name string) string {
	if pkg == "" {
		return name
	}
	return pkg + "." + name
}

// memberKey splits a member declaration into its lookup key ("<package>.<member>")
// and class; ok is false for a name without "::".
func memberKey(fqn, name string) (key, class string, ok bool) {
	i := strings.LastIndex(name, "::")
	if i < 0 {
		return "", "", false
	}
	pkg := ""
	if fqn != name {
		pkg = strings.TrimSuffix(fqn, "."+name)
	}
	return joinFQN(pkg, name[i+2:]), name[:i], true
}

// add records a declaration. file is "" when it is not known.
func (m memberIndex) add(fqn, name, file string) {
	m.addDecl(fqn, name, memberDecl{FQN: fqn, File: file})
}

func (m memberIndex) addSymbol(fqn, name, file, kind string) {
	m.addDecl(fqn, name, memberDecl{FQN: fqn, File: file, Forward: isForward(file, kind)})
}

func (m memberIndex) addDecl(fqn, name string, decl memberDecl) {
	key := fqn
	if decl.File != "" {
		key, _ = plainFQN(fqn, decl.File)
	}
	if k, class, ok := memberKey(key, name); ok {
		key, decl.Class = k, class
	}
	for _, d := range m[key] {
		if d.FQN == fqn {
			return
		}
	}
	m[key] = append(m[key], decl)
}

// resolve returns the declarations a call from the symbol srcName of srcFile
// to dst can denote, with the edge confidence; nothing when there is no answer
// besides dst itself. declared says that dst is a declaration of another file:
// then its twins are candidates too. Otherwise the candidates are the members
// of that name: one of the caller's own class wins, else all of them count
// ("ambiguous" when more than one). More than maxMemberCandidates are no
// answer.
func (m memberIndex) resolve(srcName, srcFile, dst string, declared bool) ([]string, string) {
	all := m[dst]
	var cands []memberDecl
	defined := false
	for _, c := range all {
		if declared && c.Class != "" || !declared && c.FQN == dst {
			continue
		}
		if c.Class == "" && c.File != "" && srcFile != "" && langFamily(c.File) != langFamily(srcFile) {
			continue // a namesake in another language
		}
		cands = append(cands, c)
		defined = defined || !c.Forward
	}
	if defined { // a prototype is not a second function
		kept := cands[:0]
		for _, c := range cands {
			if !c.Forward {
				kept = append(kept, c)
			}
		}
		cands = kept
	}
	if len(cands) == 0 || declared && len(cands) == 1 && cands[0].FQN == dst {
		return nil, ""
	}
	if i := strings.LastIndex(srcName, "::"); i >= 0 {
		var same []memberDecl
		for _, c := range cands {
			if c.Class == srcName[:i] {
				same = append(same, c)
			}
		}
		if len(same) > 0 {
			cands = same
			// Classes of one name in several files: the caller's file has its own.
			for _, c := range same {
				if c.File != "" && c.File == srcFile {
					return []string{c.FQN}, "inferred"
				}
			}
		}
	}
	if len(cands) > maxMemberCandidates {
		return nil, ""
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.FQN
	}
	if len(out) == 1 {
		return out, "inferred"
	}
	return out, "ambiguous"
}
