package tui

import (
	"bytes"
	"context"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/tevfik/agenttui"

	"github.com/tevfik/gleann/pkg/gleann"
)

// logsSearcher logs like a search whose embedding server is down.
type logsSearcher struct{ fakeSearcher }

func (s logsSearcher) Search(ctx context.Context, q string, o ...gleann.SearchOption) ([]gleann.SearchResult, error) {
	log.Printf("embedder down")
	return s.fakeSearcher.Search(ctx, q, o...)
}

// A log line on the terminal ended up inside the screen of the UI.
func TestLogStaysOutOfTheScreen(t *testing.T) {
	held, release := holdLog()
	if held == nil {
		t.Fatal("the log goes to the terminal in tests")
	}
	log.Print("one")
	log.Print("one")
	if got := held.take(); len(got) != 1 || got[0] != "one" {
		t.Errorf("held %q", got)
	}
	release()
	if log.Writer() != os.Stderr {
		t.Error("release restores the log")
	}

	// Someone else's log file is left alone.
	var file bytes.Buffer
	log.SetOutput(&file)
	defer log.SetOutput(os.Stderr)
	_, release = holdLog()
	log.Print("to the file")
	release()
	if !strings.Contains(file.String(), "to the file") {
		t.Errorf("file: %q", file.String())
	}
}

func TestChatShowsWhatTheSearchLogged(t *testing.T) {
	t.Setenv("GLEANN_CONVERSATIONS_DIR", t.TempDir())
	ac := newTestAgentChat(nil)
	t.Cleanup(ac.close)
	ac.cm.chat.SetSearcher(logsSearcher{})
	held, release := holdLog()
	defer release()
	ac.log = held
	var shown string
	if _, err := ac.stream(context.Background(), "q", func(e agenttui.Event) {
		if e.Kind == agenttui.EventToolEnd {
			shown += e.ToolOutput
		}
	}); err != nil {
		t.Fatal(err)
	}
	// The mock server answers the search plan with prose: that warning is
	// shown too, not written over the screen.
	if !strings.HasPrefix(shown, "search plan warning") || !strings.HasSuffix(shown, "embedder down") {
		t.Errorf("shown: %q", shown)
	}
}

func TestQuitCommandSaysHow(t *testing.T) {
	ac := newTestAgentChat(nil)
	for _, name := range []string{"quit", "exit"} {
		if out := runAgentCmd(t, ac, name); !strings.Contains(out, "Ctrl+C") {
			t.Errorf("/%s: %q", name, out)
		}
	}
}
