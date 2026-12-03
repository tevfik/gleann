package cfgfile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEditChangesOnlyTheNamedKeysAndKeepsOrder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := "{\n  \"zeta\": [1, 2,   3],\n  \"future_key\": {\"a\": {\"b\": 1.50}},\n  \"alpha\": \"x\",\n  \"drop_me\": true\n}"
	if err := os.WriteFile(p, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Edit(p, map[string]any{"alpha": "y", "new_b": 2, "new_a": []string{"q"}}, []string{"drop_me"}); err != nil {
		t.Fatal(err)
	}
	got := read(t, p)
	want := "{\n  \"zeta\": [\n    1,\n    2,\n    3\n  ],\n  \"future_key\": {\n    \"a\": {\n      \"b\": 1.50\n    }\n  },\n  \"alpha\": \"y\",\n  \"new_a\": [\n    \"q\"\n  ],\n  \"new_b\": 2\n}"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode %v, want 0600", fi.Mode().Perm())
		}
	}
	// An unchanged value is not rewritten, so a second identical edit changes nothing.
	if err := Edit(p, map[string]any{"alpha": "y"}, nil); err != nil || read(t, p) != want {
		t.Fatalf("second edit: %v\n%s", err, read(t, p))
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(p), ".config-*.tmp")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}
}

func TestEditRefusesWhatIsNotAnObjectAndCreatesMissingFile(t *testing.T) {
	dir := t.TempDir()
	for _, body := range []string{"{broken", "[1,2]", `{"a":1} trailing`} {
		p := filepath.Join(dir, "c.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		err := Edit(p, map[string]any{"a": 2}, nil)
		if err == nil || !strings.Contains(err.Error(), "not valid JSON") || read(t, p) != body {
			t.Errorf("%q: err %v, file %q", body, err, read(t, p))
		}
	}
	p := filepath.Join(dir, "new", "c.json")
	if err := Edit(p, map[string]any{"a": 1}, nil); err != nil || !strings.Contains(read(t, p), `"a": 1`) {
		t.Fatalf("create: %v", err)
	}
	if err := Edit(filepath.Join(dir, "blank.json"), nil, nil); err != nil || read(t, filepath.Join(dir, "blank.json")) != "{}\n" {
		t.Fatalf("empty edit: %v", err)
	}
}

func TestEditWritesThroughASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real", "config.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"keep":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if err := Edit(link, map[string]any{"new": 2}, nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v %v", fi, err)
	}
	if got := read(t, target); !strings.Contains(got, `"keep": 1`) || !strings.Contains(got, `"new": 2`) {
		t.Fatalf("target not edited:\n%s", got)
	}
}

func TestUpdateSeesTheStoredKeysAndAnErrorChangesNothing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := Update(p, func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		if len(cur) != 0 {
			t.Errorf("missing file: cur = %v", cur)
		}
		return map[string]any{"a": 1, "b": "x"}, nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	before := read(t, p)
	wantErr := errors.New("stop")
	err := Update(p, func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		if string(cur["b"]) != `"x"` {
			t.Errorf("cur[b] = %s", cur["b"])
		}
		return map[string]any{"a": 2}, []string{"b"}, wantErr
	})
	if !errors.Is(err, wantErr) || read(t, p) != before {
		t.Fatalf("err %v, file changed: %q", err, read(t, p))
	}
	if err := Update(p, func(cur map[string]json.RawMessage) (map[string]any, []string, error) {
		return nil, []string{"b"}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); strings.Contains(got, `"b"`) || !strings.Contains(got, `"a"`) {
		t.Fatalf("after remove: %s", got)
	}
}

func TestRemovingKeysFromAMissingFileDoesNotCreateIt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := Edit(p, nil, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("file created: %v", err)
	}
}
