package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

type chatRunner struct {
	d1Runner
	url string
}

func (r *chatRunner) BaseURL() string { return r.url }

// llm_provider llamacpp gets its own llama-server with the chat model, also
// when no embedding server runs, and never the embedding server.
func TestLlamaCPPChatStartsItsOwnServer(t *testing.T) {
	origNew := newLlamaRunner
	t.Cleanup(func() { newLlamaRunner, globalLlamaRunner, llamaChatRunner = origNew, nil, nil })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": "from the chat model"}}}})
	}))
	defer srv.Close()
	fake := &chatRunner{url: srv.URL}
	var model string
	newLlamaRunner = func(m string) llamaRunner { model = m; return fake }
	emb := &d1Runner{}
	for _, embedding := range []llamaRunner{nil, emb} {
		globalLlamaRunner = embedding
		fake.stopped = false
		cc := gleann.DefaultChatConfig()
		cc.Provider, cc.Model = "llamacpp", "chat.gguf"
		if err := startLlamaChat(context.Background(), &cc, gleann.Config{}, true); err != nil {
			t.Fatal(err)
		}
		if model != "chat.gguf" || fake.embedding || cc.BaseURL != srv.URL {
			t.Errorf("model %q embedding %v config %+v", model, fake.embedding, cc)
		}
		if got, err := gleann.NewChat(gleann.NullSearcher{}, cc).Ask(context.Background(), "hi"); err != nil || got != "from the chat model" {
			t.Errorf("Ask = %q, %v", got, err)
		}
		cleanupLlamaCPP()
		if !fake.stopped || llamaChatRunner != nil || globalLlamaRunner != nil {
			t.Error("the servers were not stopped")
		}
	}
	if !emb.stopped {
		t.Error("the embedding server was not stopped")
	}
}

// Where nothing starts a server the error says what to use instead.
func TestLlamaCPPChatWithoutServerSaysWhatToDo(t *testing.T) {
	cc := gleann.DefaultChatConfig()
	cc.Provider = "llamacpp"
	chat := gleann.NewChat(gleann.NullSearcher{}, cc)
	_, err := chat.Ask(context.Background(), "hi")
	_, serr := chat.AskStream(context.Background(), "hi", func(string) {})
	for _, e := range []error{err, serr} {
		if e == nil || !strings.Contains(e.Error(), "openai_base_url") {
			t.Errorf("err = %v", e)
		}
	}
}

// A command that fails exits through exitFunc, which skips deferred calls: the
// servers must be stopped there too.
func TestErrorExitStopsLlamaServers(t *testing.T) {
	origExit := osExit
	t.Cleanup(func() { osExit, globalLlamaRunner, llamaChatRunner = origExit, nil, nil })
	code := -1
	osExit = func(c int) { code = c }
	emb, chat := &d1Runner{}, &d1Runner{}
	globalLlamaRunner, llamaChatRunner, llamaRunnerQuiet = emb, chat, true
	exitStoppingServers(3)
	if code != 3 || !emb.stopped || !chat.stopped {
		t.Errorf("code %d, embedding stopped %v, chat stopped %v", code, emb.stopped, chat.stopped)
	}
}
