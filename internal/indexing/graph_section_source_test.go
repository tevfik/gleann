package indexing

import (
	"context"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

const readmeMarkdown = "# Project\n\nIntro text about the project.\n\n## Usage\n\nRun the binary.\n"

func TestBuildFormat2DocNodesServeSections(t *testing.T) {
	env := newEnv(t)
	docs := fixture(t)
	buildFormat2(t, env, docs)

	sec, found, err := gleann.ReadIndexedSection(context.Background(), env.cfg.IndexDir, "g", "README.md", "s0.0")
	if err != nil || !found {
		t.Fatalf("ReadIndexedSection = %+v, found=%v, err=%v", sec, found, err)
	}
	want, err := gleann.ExtractMarkdownSection(readmeMarkdown, "s0.0")
	if err != nil {
		t.Fatalf("ExtractMarkdownSection: %v", err)
	}
	if sec.ID != want.ID || sec.Title != want.Title || sec.Text != want.Text {
		t.Errorf("built doc_nodes section = %+v, disk parse = %+v", sec, want)
	}

	nodes, found, err := gleann.IndexedDocumentTOC(context.Background(), env.cfg.IndexDir, "g", "README.md")
	if err != nil || !found || len(nodes) < 2 {
		t.Fatalf("IndexedDocumentTOC = %+v, found=%v, err=%v", nodes, found, err)
	}
	var titles []string
	for _, n := range nodes {
		if n.Type == "Section" {
			titles = append(titles, strVal(n.Data, "heading"))
			if _, ok := n.Data["level"].(int); !ok {
				t.Errorf("TOC node level has type %T, want int", n.Data["level"])
			}
		}
	}
	if len(titles) != 2 || titles[0] != "Project" || titles[1] != "Usage" {
		t.Errorf("TOC titles = %v, want [Project Usage]", titles)
	}
}
