package indexing

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/tevfik/gleann/pkg/gleann"
)

func utf16le(s string) string {
	var b strings.Builder
	b.WriteString("\xff\xfe")
	for _, u := range utf16.Encode([]rune(s)) {
		b.Write([]byte{byte(u), byte(u >> 8)})
	}
	return b.String()
}

// After any change a sync leaves the index with the sources a fresh build of
// the same mode would have, and the next sync finds nothing to do.
func TestSyncKeepsTheFilesOfABuild(t *testing.T) {
	script := "#!/usr/bin/env python3\nprint('one')\n"
	first := map[string]string{
		"main.go":     "package main\n\nfunc one() {}\n",
		"config.json": `{"name": "one"}`,
		"Makefile":    "one:\n\techo one\n",
		"deploy":      script,
		"tool":        script,
		"bundle.js":   "function one() {}\n",
		"wide.go":     "package main\n\nfunc wideOne() {}\n",
	}
	second := map[string]string{
		"config.json": `{"name": "two"}`,
		"Makefile":    "two:\n\techo two\n",
		"deploy":      strings.Replace(script, "one", "two", 1),
		"tool":        "\x00\x01\x02 a program now",
		"bundle.js":   strings.Repeat("var a=1;", 400),
		"wide.go":     utf16le("package main\n\nfunc wideTwo() {}\n"),
	}
	for _, mode := range []Mode{ModeCode, ModeAll} {
		t.Run(string(mode), func(t *testing.T) {
			env := newEnv(t)
			docs := t.TempDir()
			for name, text := range first {
				writeFile(t, filepath.Join(docs, name), text)
			}
			opts := env.options(nil)
			opts.Mode = mode
			ctx := context.Background()
			if _, err := Build(ctx, BuildOptions{Options: opts, Name: "s", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			for name, text := range second {
				writeFile(t, filepath.Join(docs, name), text)
			}
			if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "s", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			if _, err := Build(ctx, BuildOptions{Options: opts, Name: "b", DocsDir: docs}); err != nil {
				t.Fatal(err)
			}
			synced, built := passagesOf(t, env.cfg, "s"), passagesOf(t, env.cfg, "b")
			if !slices.Equal(synced, built) {
				t.Errorf("sync:\n%q\nbuild:\n%q", synced, built)
			}
			all := strings.Join(synced, "\n")
			for _, want := range []string{`"two"`, "echo two", "print('two')", "wideTwo"} {
				if !strings.Contains(all, want) {
					t.Errorf("%q is not indexed", want)
				}
			}
			res, err := Sync(ctx, SyncOptions{Options: opts, Name: "s", DocsDir: docs})
			if err != nil || !res.UpToDate {
				t.Errorf("the next sync: %+v, %v", res, err)
			}
		})
	}
}

func passagesOf(t *testing.T, cfg gleann.Config, name string) []string {
	t.Helper()
	ps, err := gleann.OpenPassageStore(filepath.Join(cfg.IndexDir, name, name), true)
	if err != nil {
		t.Fatal(err)
	}
	defer ps.Close()
	if err := ps.Load(); err != nil {
		t.Fatal(err)
	}
	var out []string
	if err := ps.ForEachPassage(func(p gleann.Passage) error {
		out = append(out, p.Metadata["source"].(string)+"\n"+p.Text)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// A sync in code mode leaves the documents of an index built in all modes.
func TestCodeSyncKeepsOtherModesFiles(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	writeFile(t, filepath.Join(docs, "main.go"), "package main\n")
	writeFile(t, filepath.Join(docs, "notes"), "plain words about a quokka\n")
	opts := env.options(nil)
	ctx := context.Background()
	if _, err := Build(ctx, BuildOptions{Options: opts, Name: "s", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	opts.Mode = ModeCode
	writeFile(t, filepath.Join(docs, "main.go"), "package main\n\nfunc two() {}\n")
	if _, err := Sync(ctx, SyncOptions{Options: opts, Name: "s", DocsDir: docs}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(passagesOf(t, env.cfg, "s"), "\n"); !strings.Contains(got, "quokka") || !strings.Contains(got, "two") {
		t.Errorf("passages: %s", got)
	}
}

func TestBuildNamesAHugeFile(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "run.txt"), strings.Repeat("a line of a long log file that goes on.\n", 60_000))
	writeFile(t, filepath.Join(dir, "a.md"), "# A\n\ntext\n")
	var out bytes.Buffer
	if _, _, err := ReadDocuments(context.Background(), dir, ReadOptions{ChunkSize: 64, NoPlugins: true, Stdout: &out, Stderr: &out}); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "run.txt alone gives") || strings.Contains(s, "a.md alone") {
		t.Errorf("output: %s", s)
	}
}

// A message saved by Outlook is a document; a text file that is named .msg too,
// as those of ROS are, is read as text.
func TestOutlookMailAndTextNamedMsg(t *testing.T) {
	docs := t.TempDir()
	mail, err := os.ReadFile("testdata/offer.msg")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(docs, "offer.msg"), string(mail))
	writeFile(t, filepath.Join(docs, "Pose.msg"), "# position\nfloat64 x\n")
	ro := ReadOptions{ChunkSize: 500, NoPlugins: true, Mode: ModeAll}
	check := func(how string, items []gleann.Item, err error) {
		t.Helper()
		if err != nil || len(items) != 2 {
			t.Fatalf("%s: %d items, %v", how, len(items), err)
		}
		for _, it := range items {
			want, extractor := "Teklifimiz 12.500 liradır.", any("native")
			if it.Metadata["source"] == "Pose.msg" {
				want, extractor = "float64 x", nil
			}
			if !strings.Contains(it.Text, want) || it.Metadata["extractor"] != extractor {
				t.Errorf("%s: %v %q", how, it.Metadata, it.Text)
			}
		}
	}
	p := &printer{}
	items, _, err := readDocuments(context.Background(), docs, ro, p)
	check("build", items, err)
	items, _, _, err = readDocumentsForFiles(context.Background(), docs, []string{filepath.Join(docs, "offer.msg"), filepath.Join(docs, "Pose.msg")}, ro, p)
	check("sync", items, err)
}
