package a2a

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServer() *Server {
	card := DefaultAgentCard("test-1.0", "http://localhost:8080")
	s := NewServer(card)

	// Register test skill handlers.
	s.RegisterSkill("semantic-search", func(ctx SkillContext) (string, error) {
		return fmt.Sprintf("Search results for: %s", ctx.Query), nil
	})
	s.RegisterSkill("ask-rag", func(ctx SkillContext) (string, error) {
		return fmt.Sprintf("Answer: based on the context, %s", ctx.Query), nil
	})
	s.RegisterSkill("memory-management", func(ctx SkillContext) (string, error) {
		return "Memory stored successfully", nil
	})
	s.RegisterSkill("code-analysis", func(ctx SkillContext) (string, error) {
		return "Found 3 callers", nil
	})

	return s
}

func TestAgentCard(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	req := httptest.NewRequest("GET", "/.well-known/agent-card.json", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d", w.Code)
	}

	var card AgentCard
	if err := json.Unmarshal(w.Body.Bytes(), &card); err != nil {
		t.Fatal("invalid JSON:", err)
	}

	if card.Name != "gleann" {
		t.Errorf("expected name=gleann, got %s", card.Name)
	}
	if card.Version != "test-1.0" {
		t.Errorf("expected version=test-1.0, got %s", card.Version)
	}
	if len(card.Skills) != 8 {
		t.Errorf("expected 8 skills, got %d", len(card.Skills))
	}
	if len(card.SupportedInterfaces) != 1 {
		t.Fatalf("expected 1 interface, got %d", len(card.SupportedInterfaces))
	}
	if card.SupportedInterfaces[0].ProtocolBinding != "HTTP+JSON" {
		t.Errorf("expected HTTP+JSON binding, got %s", card.SupportedInterfaces[0].ProtocolBinding)
	}
}

func TestSendMessage_SearchRouting(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	reqBody := SendMessageRequest{
		Message: Message{
			MessageID: "msg-1",
			Role:      "ROLE_USER",
			Parts:     []Part{{Text: "Search for authentication patterns"}},
		},
	}
	body, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp SendMessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal("invalid JSON:", err)
	}
	if resp.Task == nil {
		t.Fatal("expected task in response")
	}
	if resp.Task.Status.State != TaskStateCompleted {
		t.Errorf("expected COMPLETED, got %s", resp.Task.Status.State)
	}
	if len(resp.Task.Artifacts) != 1 {
		t.Fatalf("expected 1 artifact, got %d", len(resp.Task.Artifacts))
	}
	if resp.Task.Artifacts[0].Parts[0].Text == "" {
		t.Error("expected non-empty artifact text")
	}
}

func TestSendMessage_MemoryRouting(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	reqBody := SendMessageRequest{
		Message: Message{
			MessageID: "msg-2",
			Role:      "ROLE_USER",
			Parts:     []Part{{Text: "Remember that the API uses JWT tokens"}},
		},
	}
	body, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	var resp SendMessageResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	if resp.Task == nil {
		t.Fatal("expected task")
	}
	if resp.Task.Status.State != TaskStateCompleted {
		t.Errorf("expected COMPLETED, got %s", resp.Task.Status.State)
	}
}

func TestSendMessage_ExplicitSkill(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	reqBody := SendMessageRequest{
		Message: Message{
			MessageID: "msg-3",
			Role:      "ROLE_USER",
			Parts:     []Part{{Text: "analyze this code"}},
		},
		Metadata: map[string]interface{}{
			"skill": "code-analysis",
		},
	}
	body, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	var resp SendMessageResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	if resp.Task == nil || resp.Task.Status.State != TaskStateCompleted {
		t.Fatal("expected completed task")
	}
	if resp.Task.Artifacts[0].Parts[0].Text != "Found 3 callers" {
		t.Errorf("unexpected artifact: %s", resp.Task.Artifacts[0].Parts[0].Text)
	}
}

func TestSendMessage_FailedHandler(t *testing.T) {
	card := DefaultAgentCard("test", "")
	s := NewServer(card)
	s.RegisterSkill("ask-rag", func(ctx SkillContext) (string, error) {
		return "", fmt.Errorf("LLM unavailable")
	})

	mux := http.NewServeMux()
	s.Mount(mux)

	reqBody := SendMessageRequest{
		Message: Message{
			MessageID: "msg-fail",
			Role:      "ROLE_USER",
			Parts:     []Part{{Text: "explain something"}},
		},
	}
	body, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	var resp SendMessageResponse
	json.Unmarshal(w.Body.Bytes(), &resp)

	if resp.Task == nil {
		t.Fatal("expected task even on failure")
	}
	if resp.Task.Status.State != TaskStateFailed {
		t.Errorf("expected FAILED, got %s", resp.Task.Status.State)
	}
}

func TestGetTask(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	// First, create a task.
	reqBody := SendMessageRequest{
		Message: Message{
			MessageID: "msg-get",
			Role:      "ROLE_USER",
			Parts:     []Part{{Text: "Search for tests"}},
		},
	}
	body, _ := json.Marshal(reqBody)
	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	var resp SendMessageResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	taskID := resp.Task.ID

	// Now GET the task.
	req2 := httptest.NewRequest("GET", "/a2a/v1/tasks/"+taskID, nil)
	w2 := httptest.NewRecorder()
	mux.ServeHTTP(w2, req2)

	if w2.Code != 200 {
		t.Fatalf("expected 200, got %d", w2.Code)
	}

	var task Task
	json.Unmarshal(w2.Body.Bytes(), &task)
	if task.ID != taskID {
		t.Errorf("expected task ID %s, got %s", taskID, task.ID)
	}
}

func TestGetTask_NotFound(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	req := httptest.NewRequest("GET", "/a2a/v1/tasks/nonexistent", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != 404 {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestSendMessage_EmptyBody(t *testing.T) {
	s := testServer()
	mux := http.NewServeMux()
	s.Mount(mux)

	req := httptest.NewRequest("POST", "/a2a/v1/message:send", bytes.NewReader([]byte("{}")))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestDefaultAgentCard(t *testing.T) {
	card := DefaultAgentCard("2.0.0", "http://myhost:9090")

	if card.Name != "gleann" {
		t.Errorf("expected name=gleann, got %s", card.Name)
	}
	if card.Version != "2.0.0" {
		t.Errorf("expected version=2.0.0, got %s", card.Version)
	}
	if card.SupportedInterfaces[0].URL != "http://myhost:9090/a2a/v1" {
		t.Errorf("unexpected URL: %s", card.SupportedInterfaces[0].URL)
	}
	if len(card.Skills) != 8 {
		t.Errorf("expected 8 skills, got %d", len(card.Skills))
	}
}

func TestRouteSkill_Keywords(t *testing.T) {
	s := testServer()

	tests := []struct {
		query    string
		expected string
	}{
		{"Search for auth patterns", "semantic-search"},
		{"Find something", "semantic-search"},
		{"How does this work?", "ask-rag"},
		{"Explain the system", "ask-rag"},
		{"Remember this fact", "memory-management"},
		{"What are the callers of main?", "code-analysis"},
		{"random text without keywords", "ask-rag"}, // default fallback
		// Regression: doc queries containing "memory" must NOT route to memory-management (issue #routing-memory)
		{"How does the gleann memory API work?", "ask-rag"},
		{"Explain memory management in the codebase", "ask-rag"},
		{"What is the vector memory store architecture?", "ask-rag"},
	}

	for _, tt := range tests {
		got := s.routeSkill(tt.query, nil)
		if got != tt.expected {
			t.Errorf("routeSkill(%q) = %s, want %s", tt.query, got, tt.expected)
		}
	}
}

func TestRouteSkill_ExpandedKeywords(t *testing.T) {
	s := testServer()

	tests := []struct {
		query    string
		expected string
	}{
		// Code analysis — expanded keywords
		{"who calls handlePayment?", "code-analysis"},
		{"what does this depends on?", "code-analysis"},
		{"show me the call graph", "code-analysis"},
		{"find references to UserService", "code-analysis"},
		// Memory management — expanded keywords
		{"store this note for later", "memory-management"},
		{"save this decision", "memory-management"},
		{"note: we use JWT", "memory-management"},
		{"forget that old approach", "memory-management"},
		// Semantic search — expanded keywords
		{"grep for authentication", "semantic-search"},
		{"locate the config file", "semantic-search"},
		{"where is the main entry point?", "semantic-search"},
		// Ask-RAG — Turkish keywords
		{"özetle bu kodu", "ask-rag"},
		{"nasıl çalışıyor?", "ask-rag"},
	}

	for _, tt := range tests {
		got := s.routeSkill(tt.query, nil)
		if got != tt.expected {
			t.Errorf("routeSkill(%q) = %s, want %s", tt.query, got, tt.expected)
		}
	}
}

func TestRouteSkill_ExplicitMetadata(t *testing.T) {
	s := testServer()

	// Explicit skill via metadata overrides keyword routing.
	tests := []struct {
		query    string
		skill    string
		expected string
	}{
		{"random query", "code-analysis", "code-analysis"},
		{"remember this", "semantic-search", "semantic-search"}, // override the memory keyword
		{"search for x", "ask-rag", "ask-rag"},                  // override the search keyword
	}

	for _, tt := range tests {
		meta := map[string]interface{}{"skill": tt.skill}
		got := s.routeSkill(tt.query, meta)
		if got != tt.expected {
			t.Errorf("routeSkill(%q, skill=%s) = %s, want %s", tt.query, tt.skill, got, tt.expected)
		}
	}
}

func TestRouteSkill_ScoringFallback(t *testing.T) {
	s := testServer()

	// Queries that don't hit any exact keyword but should route via scoring.
	// "callers" and "impact" are multi-word concepts — partial scoring should
	// still prefer code-analysis over ask-rag for code-flavoured queries.
	tests := []struct {
		query    string
		expected string
	}{
		// No exact keyword, but words contain code-analysis prefix chars
		{"sym structure", "code-analysis"},
		// No exact keyword — ask-rag has the most general coverage
		{"please synthesize", "ask-rag"},
	}

	for _, tt := range tests {
		got := s.routeSkill(tt.query, nil)
		if got != tt.expected {
			t.Errorf("routeSkill(%q) scoring fallback = %s, want %s", tt.query, got, tt.expected)
		}
	}
}

func TestSplitWords(t *testing.T) {
	tests := []struct {
		input string
		want  []string
	}{
		{"hello world", []string{"hello", "world"}},
		{"Who calls main?", []string{"who", "calls", "main"}},
		{"  spaces  between  ", []string{"spaces", "between"}},
		{"camelCase_and-hyphen", []string{"camelcase_and", "hyphen"}},
		{"", nil},
	}

	for _, tt := range tests {
		got := splitWords(tt.input)
		if len(got) != len(tt.want) {
			t.Errorf("splitWords(%q) = %v, want %v", tt.input, got, tt.want)
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("splitWords(%q)[%d] = %q, want %q", tt.input, i, got[i], tt.want[i])
			}
		}
	}
}

func TestExtractText(t *testing.T) {
	parts := []Part{
		{Text: "hello"},
		{Text: "world"},
		{MediaType: "image/png"}, // no text
	}
	got := extractText(parts)
	if got != "hello world" {
		t.Errorf("expected 'hello world', got %q", got)
	}
}

func TestRouteSkill_WholeWordsAndUnicodeCase(t *testing.T) {
	s := testServer()
	for query, want := range map[string]string{
		// A keyword inside a longer word does not count.
		"paragraph about sorting":            "ask-rag", // graph
		"show the parameters of the api":     "ask-rag", // ara
		"tell me about blockchain":           "ask-rag", // block
		"locate the paragraph on blockchain": "semantic-search",
		"what is multitasking":               "ask-rag",
		"grep the symbolic links":            "semantic-search", // symbol
		"why is the undependency check slow": "ask-rag",
		// Whole words, simple plurals and phrases do.
		"what symbols use Config":  "code-analysis",
		"the graph's nodes":        "code-analysis",
		"WHO  CALLS handlePayment": "code-analysis",
		"list memory blocks":       "memory-management",
		// Capitals outside ASCII, with the Turkish dotted and dotless i.
		"BAĞIMLILIK listesi":  "code-analysis",
		"HATIRLA: sunucu adı": "memory-management",
		"ÖZETLE":              "ask-rag",
		"BUL dosyayı":         "semantic-search",
	} {
		if got := s.routeSkill(query, nil); got != want {
			t.Errorf("routeSkill(%q) = %s, want %s", query, got, want)
		}
	}
}

func postMessage(t *testing.T, mux *http.ServeMux, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/a2a/v1/message:send", strings.NewReader(body))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func mountServer(s *Server) *http.ServeMux {
	mux := http.NewServeMux()
	s.Mount(mux)
	return mux
}

func errorStatus(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body %q: %v", w.Body.String(), err)
	}
	return e.Error.Status
}

func TestSendMessage_MalformedJSON(t *testing.T) {
	w := postMessage(t, mountServer(testServer()), `{"message":`)
	if w.Code != http.StatusBadRequest || errorStatus(t, w) != "INVALID_ARGUMENT" {
		t.Fatalf("malformed body: %d %s", w.Code, w.Body.String())
	}
}

func TestSendMessage_FileOnlyPartReachesHandler(t *testing.T) {
	s := NewServer(DefaultAgentCard("v", ""))
	var got SkillContext
	s.RegisterSkill("describe-image", func(ctx SkillContext) (string, error) {
		got = ctx
		return "a cat", nil
	})
	body, _ := json.Marshal(SendMessageRequest{Message: Message{
		MessageID: "m1", Role: "ROLE_USER",
		Parts: []Part{
			{File: &FilePart{Name: "cat.png", MimeType: "image/png", Bytes: "aGVsbG8="}},
			{File: &FilePart{Name: "empty.png"}}, // no bytes: ignored
		},
	}})
	w := postMessage(t, mountServer(s), string(body))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if len(got.Files) != 1 || got.Files[0].Name != "cat.png" || got.Query != "" {
		t.Fatalf("handler context = %+v", got)
	}
	var resp SendMessageResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	// With no keyword match and no ask-rag, the only registered skill runs.
	if resp.Task == nil || resp.Task.Status.State != TaskStateCompleted || resp.Task.Artifacts[0].Name != "describe-image-result" {
		t.Fatalf("response = %s", w.Body.String())
	}
}

func TestSendMessage_NoSkillsRegistered(t *testing.T) {
	s := NewServer(DefaultAgentCard("v", ""))
	w := postMessage(t, mountServer(s), `{"message":{"parts":[{"text":"hello"}]}}`)
	if w.Code != http.StatusBadRequest || errorStatus(t, w) != "UNSUPPORTED_OPERATION" {
		t.Fatalf("no skills: %d %s", w.Code, w.Body.String())
	}
}

func TestSendMessage_EvictsFinishedTasksPastLimit(t *testing.T) {
	s := testServer()
	mux := mountServer(s)
	body := []byte(`{"message":{"parts":[{"text":"search for x"}]}}`)
	for i := 0; i < 1001; i++ {
		req := httptest.NewRequest(http.MethodPost, "/a2a/v1/message:send", bytes.NewReader(body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, w.Code)
		}
	}
	s.mu.RLock()
	n := len(s.tasks)
	s.mu.RUnlock()
	if n > 500 {
		t.Fatalf("%d tasks kept after passing the 1000-task limit, want <= 500", n)
	}
}

func TestRouteSkill_ScoringSkipsUnregisteredSkills(t *testing.T) {
	s := NewServer(DefaultAgentCard("v", ""))
	s.RegisterSkill("semantic-search", func(SkillContext) (string, error) { return "", nil })
	// "callgraphs" scores for code-analysis by prefix, but that skill is not
	// registered; "searching" gives semantic-search a score.
	if got := s.routeSkill("callgraphs searching", nil); got != "semantic-search" {
		t.Fatalf("routeSkill = %q", got)
	}
}

// TestDefaultAgentCard_DefaultsIgnoreEnv: DefaultAgentCard uses the base URL
// it is given. GLEANN_A2A_BASE_URL is resolved (and normalised) by the
// caller, internal/server, together with the a2a_base_url config key.
func TestDefaultAgentCard_DefaultsIgnoreEnv(t *testing.T) {
	t.Setenv("GLEANN_A2A_BASE_URL", "https://agents.example/gleann")
	card := DefaultAgentCard("", "")
	if card.Version != "dev" {
		t.Errorf("version = %q, want dev", card.Version)
	}
	if len(card.SupportedInterfaces) != 1 || card.SupportedInterfaces[0].URL != "http://localhost:8080/a2a/v1" {
		t.Errorf("interfaces = %+v, want the default base URL", card.SupportedInterfaces)
	}
	card = DefaultAgentCard("", "https://given.example")
	if got := card.SupportedInterfaces[0].URL; got != "https://given.example/a2a/v1" {
		t.Errorf("url = %q, want the given base URL", got)
	}
}

func TestTaskFSMTransitions(t *testing.T) {
	t.Run("cancel from working", func(t *testing.T) {
		sm := NewTaskFSM(TaskStateSubmitted)
		if err := TaskFSMTransition(sm, TaskStateWorking); err != nil {
			t.Fatal(err)
		}
		if err := TaskFSMTransition(sm, TaskStateCanceled); err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if err := TaskFSMTransition(sm, TaskStateWorking); err == nil {
			t.Fatal("a canceled task is terminal")
		}
	})
	t.Run("input required", func(t *testing.T) {
		sm := NewTaskFSM(TaskStateWorking)
		if err := TaskFSMTransition(sm, TaskStateInputRequired); err != nil {
			t.Fatalf("require input: %v", err)
		}
		// The follow-up message resumes the task (it used to fire "start",
		// which INPUT_REQUIRED refuses).
		if err := TaskFSMTransition(sm, TaskStateWorking); err != nil {
			t.Fatalf("resume: %v", err)
		}
		if err := TaskFSMTransition(sm, TaskStateCompleted); err != nil {
			t.Fatalf("complete after resume: %v", err)
		}
		if err := TaskFSMTransition(sm, TaskStateWorking); err == nil {
			t.Fatal("a completed task is terminal")
		}
	})
	t.Run("unknown target", func(t *testing.T) {
		sm := NewTaskFSM(TaskStateSubmitted)
		err := TaskFSMTransition(sm, TaskStateSubmitted)
		if err == nil || !strings.Contains(err.Error(), "no trigger for target state") {
			t.Fatalf("err = %v", err)
		}
	})
}
