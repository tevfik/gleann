package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/agenttui"

	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
)

func savedChats(t *testing.T) []conversations.Conversation {
	t.Helper()
	items, err := conversations.DefaultStore().List()
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// Chats of the terminal were written where /history does not look.
func TestChatIsKeptForHistory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "convs")
	t.Setenv("GLEANN_CONVERSATIONS_DIR", dir)
	ac := newTestAgentChat(nil)
	t.Cleanup(ac.close)
	ask := func(q string) {
		t.Helper()
		if _, err := ac.stream(context.Background(), q, func(agenttui.Event) {}); err != nil {
			t.Fatal(err)
		}
	}

	ask("first question")
	ask("second question")
	items := savedChats(t)
	if len(items) != 1 || len(items[0].Messages) != 4 || items[0].Title != "first question" ||
		items[0].IndexLabel() != "idx" || items[0].Model != "mock" {
		t.Fatalf("two answers are one conversation, got %+v", items)
	}
	if runtime.GOOS != "windows" {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		if fi, err := os.Stat(files[0]); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("a chat is for its owner only: %v %v", fi.Mode(), err)
		}
	}
	first := items[0].ID

	// /new and /clear start another conversation and keep the old one.
	for i, cmd := range []string{"new", "clear"} {
		runAgentCmd(t, ac, cmd)
		if n := len(savedChats(t)); n != i+1 {
			t.Errorf("/%s alone saves nothing: %d conversations", cmd, n)
		}
		ask("after " + cmd)
		if n := len(savedChats(t)); n != i+2 {
			t.Errorf("after /%s: %d conversations, want %d", cmd, n, i+2)
		}
	}

	// A resumed conversation grows; its system prompt stays.
	conv, err := conversations.DefaultStore().Load(first)
	if err != nil {
		t.Fatal(err)
	}
	conv.Title = "my title"
	conv.Messages = append([]conversations.Message{{Role: "system", Content: "be brief"}}, conv.Messages...)
	if err := conversations.DefaultStore().Save(conv); err != nil {
		t.Fatal(err)
	}
	ac.prompt = &testPrompter{ask: func(q agenttui.Question) (string, error) { return q.Options[0], nil }}
	runAgentCmd(t, ac, "history")
	ask("third question")
	ask("fourth question")
	conv, err = conversations.DefaultStore().Load(first)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(savedChats(t)); n != 3 || conv.Title != "my title" || len(conv.Messages) != 9 || conv.Messages[0].Content != "be brief" {
		t.Errorf("resumed: %d conversations, %q with %d messages", n, conv.Title, len(conv.Messages))
	}
}

func TestClassicChatIsKeptForHistory(t *testing.T) {
	t.Setenv("GLEANN_CONVERSATIONS_DIR", t.TempDir())
	chat := gleann.NewChat(fakeSearcher{}, gleann.ChatConfig{Provider: gleann.LLMMock, Model: "mock"})
	var m tea.Model = NewChatModel(chat, "idx", "mock")
	answer := func(q string) {
		chat.AppendHistory(gleann.ChatMessage{Role: "user", Content: q})
		chat.AppendHistory(gleann.ChatMessage{Role: "assistant", Content: "a"})
		m, _ = m.Update(streamDoneMsg{})
	}
	answer("one")
	answer("two")
	if items := savedChats(t); len(items) != 1 || len(items[0].Messages) != 4 {
		t.Fatalf("got %+v", items)
	}
	m, _, _ = m.(ChatModel).handleSlashCommand("/new")
	answer("three")
	if n := len(savedChats(t)); n != 2 {
		t.Errorf("/new starts another conversation: %d", n)
	}
}
