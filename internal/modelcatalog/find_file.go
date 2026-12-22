package modelcatalog

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// quantSuffix is what may follow a model name in its file name when only the
// quantisation is missing from the name: "-Q4_K_M.gguf", ".f16.gguf". Anything
// else ("-0.5b-instruct-q8_0.gguf") would be another model.
var quantSuffix = regexp.MustCompile(`^[-_.](?:i?q\d[a-z0-9_]*|bf16|fp?16|fp?32)\.gguf$`)

// FindFile returns the installed file a model name without its exact file name
// stands for: a catalogue id, or a file in Dir that differs from the name only
// by case, the .gguf extension or a quantisation suffix. Q8_0 is preferred,
// then the first by name. It never returns a different model.
func FindFile(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, `/\`) {
		return "", false
	}
	if e, ok := Find(name); ok && e.Installed() {
		return e.Path(), true
	}
	want := strings.ToLower(name)
	entries, err := os.ReadDir(Dir())
	if err != nil {
		return "", false
	}
	var found []string
	for _, e := range entries {
		file := strings.ToLower(e.Name())
		rest, ok := strings.CutPrefix(file, want)
		if !ok || (rest != "" && rest != ".gguf" && !quantSuffix.MatchString(rest)) {
			continue
		}
		p := filepath.Join(Dir(), e.Name())
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() { // follows links
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return "", false
	}
	sort.SliceStable(found, func(i, j int) bool {
		return strings.Contains(strings.ToLower(found[i]), "q8_0") && !strings.Contains(strings.ToLower(found[j]), "q8_0")
	})
	return found[0], true
}
