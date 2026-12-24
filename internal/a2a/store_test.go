package a2a

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A task keeps the text of a message and the names of its attachments, not
// their content.
func TestTasksDoNotKeepAttachments(t *testing.T) {
	s := NewServer(DefaultAgentCard("v", ""))
	var seen []FilePart
	s.RegisterSkill("semantic-search", func(c SkillContext) (string, error) { seen = c.Files; return "ok", nil })
	mux := mountServer(s)
	data := strings.Repeat("QUJD", 1000)
	w := postMessage(t, mux, `{"message":{"parts":[{"text":"search this"},{"file":{"name":"a.png","mimeType":"image/png","bytes":"`+data+`"}}]}}`)
	if len(seen) != 1 || seen[0].Bytes != data {
		t.Fatal("the skill did not get the attachment")
	}
	if strings.Contains(w.Body.String(), "QUJDQUJD") {
		t.Error("the reply repeats the attachment")
	}
	var resp SendMessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	h := s.tasks[resp.Task.ID].History[0]
	if h.Parts[0].Text != "search this" || h.Parts[1].File.Name != "a.png" || h.Parts[1].File.Bytes != "" {
		t.Errorf("stored history = %+v, file %+v", h, *h.Parts[1].File)
	}
}

func TestTaskStoreIsBoundedByBytes(t *testing.T) {
	old := maxTaskBytes
	maxTaskBytes = 10_000
	defer func() { maxTaskBytes = old }()
	s := NewServer(DefaultAgentCard("v", ""))
	s.RegisterSkill("semantic-search", func(SkillContext) (string, error) { return strings.Repeat("r", 1000), nil })
	mux := mountServer(s)
	last := ""
	for range 40 {
		w := postMessage(t, mux, `{"message":{"parts":[{"text":"search `+strings.Repeat("x", 1000)+`"}]}}`)
		var resp SendMessageResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		last = resp.Task.ID
	}
	sum := 0
	for _, task := range s.tasks {
		sum += task.size
	}
	if sum != s.bytes || sum > maxTaskBytes || len(s.tasks) < 3 {
		t.Errorf("%d tasks with %d bytes, counted %d, limit %d", len(s.tasks), sum, s.bytes, maxTaskBytes)
	}
	if s.tasks[last] == nil {
		t.Error("the newest task is gone")
	}
	postMessage(t, mux, `{"message":{"parts":[{"text":"search `+strings.Repeat("x", 20_000)+`"}]}}`)
	if len(s.tasks) != 1 {
		t.Errorf("%d tasks beside one that is larger than the limit", len(s.tasks))
	}
}

func TestClientTargetFromEveryPlace(t *testing.T) {
	s := NewServer(DefaultAgentCard("v", ""))
	var got string
	calls := 0
	s.RegisterSkill("semantic-search", func(c SkillContext) (string, error) { got = c.ClientTarget; calls++; return "", nil })
	mux := mountServer(s)
	send := func(url string, headers map[string]string) int {
		r := httptest.NewRequest("POST", url, strings.NewReader(`{"message":{"parts":[{"text":"search x"}]}}`))
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w.Code
	}
	const path = "/a2a/v1/message:send"
	for _, tc := range []struct {
		url     string
		headers map[string]string
	}{
		{path, map[string]string{"X-Gleann-Target": "mine"}}, {path, map[string]string{"X-Gleann-Index": "mine"}},
		{path + "?target=mine", nil}, {path + "?index=mine", nil},
	} {
		got = ""
		if code := send(tc.url, tc.headers); code != 200 || got != "mine" {
			t.Errorf("%s %v: %d, target %q", tc.url, tc.headers, code, got)
		}
	}
	calls = 0
	if code := send(path+"?target=mine", map[string]string{"X-Gleann-Target": "other"}); code != http.StatusForbidden || calls != 0 {
		t.Errorf("contradicting targets: %d, %d calls", code, calls)
	}
}
