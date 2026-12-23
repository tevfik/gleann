package openaichat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// strictServer refuses the thinking switch with status when refuse is set and
// records the switch of every request ("" = not sent).
func strictServer(t *testing.T, status int, ok func(map[string]any) bool) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		sw := ""
		if kw, sent := body["chat_template_kwargs"]; sent {
			b, _ := json.Marshal(kw)
			sw = string(b)
		}
		seen = append(seen, sw)
		if !ok(body) {
			w.WriteHeader(status)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func send(t *testing.T, base string, think *bool) int {
	t.Helper()
	body := map[string]any{"model": "m"}
	resp, err := Post(context.Background(), http.DefaultClient, base, "", body, think)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if len(body) != 1 {
		t.Errorf("the caller's body was changed: %v", body)
	}
	return resp.StatusCode
}

func TestPostThinkingSwitch(t *testing.T) {
	on, off := true, false
	srv, seen := strictServer(t, 400, func(map[string]any) bool { return true })
	send(t, srv.URL, &off)
	send(t, srv.URL, &on)
	send(t, srv.URL, nil)
	want := []string{`{"enable_thinking":false}`, `{"enable_thinking":true}`, ""}
	for i, w := range want {
		if (*seen)[i] != w {
			t.Errorf("request %d: switch %q, want %q", i, (*seen)[i], w)
		}
	}
}

func TestPostServerRefusesSwitch(t *testing.T) {
	off := false
	for _, status := range []int{400, 422} {
		srv, seen := strictServer(t, status, func(b map[string]any) bool { return b["chat_template_kwargs"] == nil })
		for range 2 {
			if got := send(t, srv.URL, &off); got != 200 {
				t.Errorf("status %d", got)
			}
		}
		// Asked twice the first time, then it is known.
		if len(*seen) != 3 || (*seen)[1] != "" || (*seen)[2] != "" {
			t.Errorf("requests = %q", *seen)
		}
	}
}

func TestPostBadRequestIsNotBlamedOnTheSwitch(t *testing.T) {
	off := false
	good := false
	srv, seen := strictServer(t, 400, func(map[string]any) bool { return good })
	if got := send(t, srv.URL, &off); got != 400 {
		t.Errorf("status %d", got)
	}
	good = true
	send(t, srv.URL, &off)
	if last := (*seen)[len(*seen)-1]; last == "" {
		t.Error("the switch was dropped although the request itself was bad")
	}
}

func TestIsOpenAI(t *testing.T) {
	for u, want := range map[string]bool{
		"https://api.openai.com": true, "https://eu.api.openai.com": true,
		"http://localhost:4711": false, "https://notopenai.com": false, "https://openai.com.example.org": false,
	} {
		if isOpenAI(u) != want {
			t.Errorf("isOpenAI(%q) != %v", u, want)
		}
	}
}

func TestCheckAnswer(t *testing.T) {
	for _, c := range []struct {
		content, finish string
		thought         bool
		want            error
	}{
		{"", "length", true, ErrOnlyThought},
		{" \n", "length", true, ErrOnlyThought},
		{"cut answ", "length", true, nil},
		{"", "stop", true, nil},
		{"", "length", false, nil},
	} {
		if err := CheckAnswer(c.content, c.finish, c.thought); !errors.Is(err, c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
	if (Message{Reasoning: "a"}).Thinking() != "a" || (Message{ReasoningContent: "b"}).Thinking() != "b" {
		t.Error("reasoning field not read")
	}
}
