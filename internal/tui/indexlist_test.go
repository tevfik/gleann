package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestIndexListWithoutIndexesEnterSkips(t *testing.T) {
	m := NewIndexListModel(t.TempDir())
	r, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	il := r.(IndexListModel)
	if il.width != 90 || il.height != 30 {
		t.Errorf("size = %dx%d", il.width, il.height)
	}
	r, cmd := il.Update(testKey("enter"))
	il = r.(IndexListModel)
	if !il.Skipped() || il.Selected() != "" || il.Quitting() || cmd == nil {
		t.Errorf("enter with no index continues without one: skipped=%v selected=%q", il.Skipped(), il.Selected())
	}
}

func TestIndexListNoIndexRowIsHighlighted(t *testing.T) {
	m := IndexListModel{indexes: []gleann.IndexMeta{{Name: "docs", Backend: "hnsw"}}}
	m = testPress(m, "down").(IndexListModel)
	if m.cursor != 1 {
		t.Fatalf("cursor = %d", m.cursor)
	}
	if v := m.View().Content; !strings.Contains(v, "▸ ") || !strings.Contains(v, "Continue without index") {
		t.Errorf("view:\n%s", v)
	}
	// The cursor sits on the "no index" row, not on docs.
	for _, line := range strings.Split(m.View().Content, "\n") {
		if strings.Contains(line, "docs") && strings.Contains(line, "▸") {
			t.Errorf("docs still highlighted: %q", line)
		}
	}
	m = testPress(m, "enter").(IndexListModel)
	if !m.Skipped() || m.Selected() != "" {
		t.Error("enter on the no-index row skips")
	}
}

// manyIndexes is more than a terminal of 24 rows shows.
func manyIndexes() []gleann.IndexMeta {
	var l []gleann.IndexMeta
	for i := range 40 {
		l = append(l, gleann.IndexMeta{Name: fmt.Sprintf("index-%02d", i), Backend: "hnsw", NumPassages: 12345, Dimensions: 1024,
			EmbeddingModel: "a-model-with-a-long-name-multilingual-q8_0.gguf"})
	}
	return l
}

func fitsScreen(t *testing.T, what, view string, w, h int) {
	t.Helper()
	view = ansi.Strip(view)
	if gw, gh := lipgloss.Width(view), lipgloss.Height(view); gw > w || gh > h {
		t.Errorf("%s: %dx%d on a %dx%d terminal:\n%s", what, gw, gh, w, h, view)
	}
}

func TestIndexListScrolls(t *testing.T) {
	m := IndexListModel{indexes: manyIndexes(), width: 80, height: 24}
	for i := range m.indexes {
		fitsScreen(t, "index list", m.View().Content, 80, 24)
		if v := ansi.Strip(m.View().Content); !strings.Contains(v, "▸   "+m.indexes[i].Name) || !strings.Contains(v, "Continue without index") {
			t.Fatalf("%s is not on screen:\n%s", m.indexes[i].Name, v)
		}
		m = testPress(m, "down").(IndexListModel)
	}
	if v := m.View().Content; !strings.Contains(v, "index-39") {
		t.Errorf("the end of the list must be visible on the last row:\n%s", v)
	}
	m.cursor = 3
	r, _ := m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if got := r.(IndexListModel).Selected(); got != "index-03" {
		t.Errorf("space selects, got %q", got)
	}
}

func TestIndexManagerScrollsAndShowsItsStatus(t *testing.T) {
	testHome(t)
	m := IndexManageModel{indexDir: t.TempDir(), indexes: manyIndexes(), width: 80, height: 24, defaultMode: "store"}
	for i := range m.indexes {
		m.status = "✓ done"
		v := ansi.Strip(m.View().Content)
		fitsScreen(t, "index manager", v, 80, 24)
		for _, s := range []string{m.indexes[i].Name, "✓ done", "esc back"} {
			if !strings.Contains(v, s) {
				t.Fatalf("%q is not on screen:\n%s", s, v)
			}
		}
		m = testPress(m, "down").(IndexManageModel)
	}
	m.cursor, m.state = 0, imDetail
	if v := m.View().Content; strings.Contains(v, "esc quit") || !strings.Contains(v, "esc back") {
		t.Errorf("esc goes back from the details:\n%s", v)
	}
	fitsScreen(t, "index details", m.View().Content, 80, 24)

	// Keys that work without an index say what they did.
	empty := IndexManageModel{indexDir: t.TempDir(), width: 80, height: 24, defaultMode: "store"}
	for key, want := range map[string]string{"g": "New indexes will use", "r": "Refreshed"} {
		if v := testPress(empty, key).View().Content; !strings.Contains(v, want) {
			t.Errorf("%s in an empty list is silent:\n%s", key, v)
		}
	}
	r, _ := empty.Update(deleteResultMsg{name: "last"})
	if v := r.View().Content; !strings.Contains(v, `Deleted index "last"`) {
		t.Errorf("the last deletion is not confirmed:\n%s", v)
	}
}
