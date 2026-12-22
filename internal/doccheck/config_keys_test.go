package doccheck

import (
	"go/ast"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// jsonKeys returns the json names of the fields of struct typeName in file.
func jsonKeys(t *testing.T, file, typeName string) []string {
	t.Helper()
	var keys []string
	ast.Inspect(parseFile(t, file), func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok || ts.Name.Name != typeName {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok {
			return false
		}
		for _, f := range st.Fields.List {
			if f.Tag == nil {
				continue
			}
			tag, err := strconv.Unquote(f.Tag.Value)
			if err != nil {
				t.Fatal(err)
			}
			if name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ","); name != "" && name != "-" {
				keys = append(keys, name)
			}
		}
		return false
	})
	if len(keys) == 0 {
		t.Fatalf("no json keys found for %s in %s; the scanner is broken", typeName, file)
	}
	return keys
}

// TestConfigKeysAreDocumented: every key gleann reads from config.json, and
// every key of its "rag" object, is named in docs/configuration.md.
func TestConfigKeysAreDocumented(t *testing.T) {
	root := repoRoot(t)
	doc := readFile(t, filepath.Join(root, "docs/configuration.md"))
	for _, key := range jsonKeys(t, filepath.Join(root, "internal/tui/onboard.go"), "OnboardResult") {
		// llamacpp_config is documented by its sub-key.
		if !strings.Contains(doc, "`"+key+"`") && !strings.Contains(doc, "`"+key+".") {
			t.Errorf("config key %q (OnboardResult) is not in docs/configuration.md", key)
		}
	}

	for _, key := range jsonKeys(t, filepath.Join(root, "internal/tui/config_engine.go"), "engineSettings") {
		if !strings.Contains(doc, "`"+key+"`") {
			t.Errorf("config key %q (engineSettings) is not in docs/configuration.md", key)
		}
	}

	ragFile := filepath.Join(root, "pkg/gleann/rag_config.go")
	for group, typeName := range map[string]string{
		"retrieval": "RAGRetrievalConfig", "graph": "RAGGraphConfig", "rerank": "RAGRerankConfig",
		"context": "RAGContextConfig", "ingestion": "RAGIngestionConfig",
	} {
		_, row, ok := strings.Cut(doc, "| `rag."+group+"` |")
		if !ok {
			t.Errorf("docs/configuration.md has no row for rag.%s", group)
			continue
		}
		row, _, _ = strings.Cut(row, "\n")
		for _, key := range jsonKeys(t, ragFile, typeName) {
			if !strings.Contains(row, "`"+key+"`") && !strings.Contains(row, "`"+key+".") {
				t.Errorf("config key rag.%s.%s is not in docs/configuration.md", group, key)
			}
		}
	}
}

var shellVar = regexp.MustCompile(`\$\{(GLEANN_[A-Z0-9_]+)`)

// TestInstallerVarsAreDocumented: every GLEANN_* variable scripts/install.sh
// reads is in docs/env-vars.md.
func TestInstallerVarsAreDocumented(t *testing.T) {
	root := repoRoot(t)
	doc := readFile(t, filepath.Join(root, "docs/env-vars.md"))
	found := shellVar.FindAllStringSubmatch(readFile(t, filepath.Join(root, "scripts/install.sh")), -1)
	if len(found) == 0 {
		t.Fatal("no variables found in scripts/install.sh; the scanner is broken")
	}
	for _, m := range found {
		// GLEANN_FULL only leads to the message that the build is not published.
		if m[1] != "GLEANN_FULL" && !strings.Contains(doc, "`"+m[1]+"`") {
			t.Errorf("%s (scripts/install.sh) is not in docs/env-vars.md", m[1])
		}
	}
}
