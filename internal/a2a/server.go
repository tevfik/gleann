// Package a2a implements the Agent-to-Agent (A2A) protocol for gleann.
// It exposes gleann's capabilities (search, RAG, memory, code graph) as
// discoverable agent skills via the A2A v1.0 HTTP+JSON binding.
//
// A2A complements MCP: MCP is for agent↔tool access, A2A is for agent↔agent
// collaboration. Together they let external systems use gleann as both a
// tool and a collaborating peer.
package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/qmuntal/stateless"
	"github.com/tevfik/gleann/internal/clientpin"
)

// ── A2A Data Model (HTTP+JSON binding, v1.0) ───────────────────

// AgentCard is the self-describing manifest published at
// /.well-known/agent-card.json. External agents use it to discover
// gleann's capabilities.
type AgentCard struct {
	Name                string            `json:"name"`
	Description         string            `json:"description"`
	Version             string            `json:"version"`
	SupportedInterfaces []AgentInterface  `json:"supportedInterfaces"`
	Capabilities        AgentCapabilities `json:"capabilities"`
	DefaultInputModes   []string          `json:"defaultInputModes"`
	DefaultOutputModes  []string          `json:"defaultOutputModes"`
	Skills              []AgentSkill      `json:"skills"`
	DocumentationURL    string            `json:"documentationUrl,omitempty"`
	IconURL             string            `json:"iconUrl,omitempty"`
	// SecuritySchemes/Security advertise how callers authenticate (A2A spec).
	SecuritySchemes map[string]SecurityScheme `json:"securitySchemes,omitempty"`
	Security        []map[string][]string     `json:"security,omitempty"`
}

// SecurityScheme is an OpenAPI-style security scheme (HTTP bearer here).
type SecurityScheme struct {
	Type        string `json:"type"`
	Scheme      string `json:"scheme,omitempty"`
	Description string `json:"description,omitempty"`
}

// AgentInterface declares a protocol binding endpoint.
type AgentInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
}

// AgentCapabilities declares optional features.
type AgentCapabilities struct {
	Streaming         bool `json:"streaming"`
	PushNotifications bool `json:"pushNotifications"`
}

// AgentSkill describes a specific capability.
type AgentSkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
	InputModes  []string `json:"inputModes,omitempty"`
	OutputModes []string `json:"outputModes,omitempty"`
}

// ── Task lifecycle ─────────────────────────────────────────────

// TaskState represents the A2A task lifecycle states.
type TaskState string

const (
	TaskStateSubmitted     TaskState = "TASK_STATE_SUBMITTED"
	TaskStateWorking       TaskState = "TASK_STATE_WORKING"
	TaskStateCompleted     TaskState = "TASK_STATE_COMPLETED"
	TaskStateFailed        TaskState = "TASK_STATE_FAILED"
	TaskStateCanceled      TaskState = "TASK_STATE_CANCELED"
	TaskStateInputRequired TaskState = "TASK_STATE_INPUT_REQUIRED"
)

// Task is the core unit of work in A2A.
type Task struct {
	ID        string     `json:"id"`
	ContextID string     `json:"contextId,omitempty"`
	Status    TaskStatus `json:"status"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
	History   []Message  `json:"history,omitempty"`

	// fsm governs lifecycle transitions (not serialized).
	fsm *stateless.StateMachine `json:"-"`

	seq  uint64 // order in which tasks were stored
	size int    // bytes of text the store keeps for it
}

// TaskStatus holds the current state and optional status message.
type TaskStatus struct {
	State     TaskState `json:"state"`
	Message   *Message  `json:"message,omitempty"`
	Timestamp string    `json:"timestamp,omitempty"`
}

// Message is a communication turn between client and agent.
type Message struct {
	MessageID string `json:"messageId"`
	Role      string `json:"role"` // "ROLE_USER" or "ROLE_AGENT"
	Parts     []Part `json:"parts"`
}

// Part is the smallest unit of content.
type Part struct {
	Text      string `json:"text,omitempty"`
	MediaType string `json:"mediaType,omitempty"`
	// File is a base64-encoded file attachment (A2A FilePart).
	File *FilePart `json:"file,omitempty"`
}

// FilePart represents an inline file attachment.
type FilePart struct {
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
	Bytes    string `json:"bytes,omitempty"` // base64-encoded data
}

// Artifact is a task output.
type Artifact struct {
	ArtifactID string `json:"artifactId"`
	Name       string `json:"name,omitempty"`
	Parts      []Part `json:"parts"`
}

// ── Request/Response ───────────────────────────────────────────

// SendMessageRequest is the input for POST /message:send.
type SendMessageRequest struct {
	Message  Message                `json:"message"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// SendMessageResponse wraps either a Task or a Message.
type SendMessageResponse struct {
	Task    *Task    `json:"task,omitempty"`
	Message *Message `json:"message,omitempty"`
}

// ErrorResponse is the A2A error envelope (HTTP+JSON binding).
type ErrorResponse struct {
	Error struct {
		Code    int    `json:"code"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"error"`
}

// ── Server ─────────────────────────────────────────────────────

// SkillHandler processes an A2A message for a specific skill.
// It receives the user's text and returns an artifact text.
type SkillHandler func(ctx SkillContext) (string, error)

// SkillContext carries information for a skill handler invocation.
type SkillContext struct {
	Context  context.Context
	Query    string
	Metadata map[string]interface{}
	Files    []FilePart // Attached media files from A2A message parts
	// Scope is the caller's authenticated token scope ("query" or "admin"),
	// taken from the request context by the HTTP front end. Empty means
	// unknown; handlers must treat it as unprivileged.
	Scope string
	// ClientTarget is the caller's tenant/index pinning header
	// (X-Gleann-Target or X-Gleann-Index, ?target= or ?index=). When non-empty, handlers must confine
	// index and memory access to this target.
	ClientTarget string
}

// Server implements the A2A HTTP+JSON protocol binding.
type Server struct {
	card     AgentCard
	handlers map[string]SkillHandler // skill ID → handler
	tasks    map[string]*Task
	seq      uint64
	bytes    int // sum of the sizes of tasks
	mu       sync.RWMutex
}

// maxTaskBytes bounds the text (messages and results) of the stored tasks.
var maxTaskBytes = 32 << 20

// NewServer creates an A2A server with the given agent card.
func NewServer(card AgentCard) *Server {
	return &Server{
		card:     card,
		handlers: make(map[string]SkillHandler),
		tasks:    make(map[string]*Task),
	}
}

// RegisterSkill associates a handler with a skill ID.
func (s *Server) RegisterSkill(skillID string, handler SkillHandler) {
	s.handlers[skillID] = handler
}

// Mount registers A2A HTTP handlers on the given mux.
func (s *Server) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/agent-card.json", s.handleAgentCard)
	mux.HandleFunc("POST /a2a/v1/message:send", s.handleSendMessage)
	mux.HandleFunc("GET /a2a/v1/tasks/{id}", s.handleGetTask)
}

// handleAgentCard serves the agent discovery document.
func (s *Server) handleAgentCard(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	json.NewEncoder(w).Encode(s.card)
}

// handleSendMessage processes an incoming A2A message.
func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request) {
	var req SendMessageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeA2AError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid request body: "+err.Error())
		return
	}

	// Extract text and file parts from message.
	query := extractText(req.Message.Parts)
	var files []FilePart
	for _, p := range req.Message.Parts {
		if p.File != nil && p.File.Bytes != "" {
			files = append(files, *p.File)
		}
	}
	if query == "" && len(files) == 0 {
		writeA2AError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "message must contain at least one text or file part")
		return
	}

	// Route to the best matching skill.
	skillID := s.routeSkill(query, req.Metadata)
	handler, ok := s.handlers[skillID]
	if !ok {
		writeA2AError(w, http.StatusBadRequest, "UNSUPPORTED_OPERATION", fmt.Sprintf("no handler for skill %q", skillID))
		return
	}

	// Every place a request names its target in must agree; none is ignored.
	clientTarget, err := clientpin.FromRequest(r).Name()
	if err != nil {
		writeA2AError(w, http.StatusForbidden, "PERMISSION_DENIED", err.Error())
		return
	}

	// Create task with FSM-validated lifecycle.
	now := time.Now().UTC().Format(time.RFC3339)
	task := &Task{
		ID:        uuid.New().String(),
		ContextID: uuid.New().String(),
		Status: TaskStatus{
			State:     TaskStateSubmitted,
			Timestamp: now,
		},
		History: []Message{withoutFileBytes(req.Message)},
		fsm:     NewTaskFSM(TaskStateSubmitted),
	}

	// SUBMITTED → WORKING (FSM-validated).
	if err := TaskFSMTransition(task.fsm, TaskStateWorking); err != nil {
		writeA2AError(w, http.StatusInternalServerError, "INTERNAL", "task fsm: "+err.Error())
		return
	}
	task.Status = TaskStatus{
		State:     TaskStateWorking,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}

	// Execute synchronously (blocking mode — default per spec).
	result, err := handler(SkillContext{
		Context:      r.Context(),
		Query:        query,
		Metadata:     req.Metadata,
		Files:        files,
		Scope:        ScopeFromContext(r.Context()),
		ClientTarget: clientTarget,
	})

	if err != nil {
		// WORKING → FAILED (FSM-validated).
		_ = TaskFSMTransition(task.fsm, TaskStateFailed)
		task.Status = TaskStatus{
			State:     TaskStateFailed,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			Message: &Message{
				MessageID: uuid.New().String(),
				Role:      "ROLE_AGENT",
				Parts:     []Part{{Text: err.Error()}},
			},
		}
	} else {
		// WORKING → COMPLETED (FSM-validated).
		_ = TaskFSMTransition(task.fsm, TaskStateCompleted)
		task.Status = TaskStatus{
			State:     TaskStateCompleted,
			Timestamp: time.Now().UTC().Format(time.RFC3339),
		}
		task.Artifacts = []Artifact{{
			ArtifactID: uuid.New().String(),
			Name:       skillID + "-result",
			Parts:      []Part{{Text: result, MediaType: "text/plain"}},
		}}
	}

	// Store task for later retrieval.
	s.storeTask(task)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(SendMessageResponse{Task: task})
}

// handleGetTask returns a previously created task.
func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.RLock()
	task, ok := s.tasks[id]
	s.mu.RUnlock()

	if !ok {
		writeA2AError(w, http.StatusNotFound, "TASK_NOT_FOUND", fmt.Sprintf("task %q not found", id))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(task)
}

// ── Helpers ────────────────────────────────────────────────────

// routeSkill selects the best skill based on message text and metadata.
// If metadata contains "skill", use it directly. Otherwise, use keyword matching.
func (s *Server) routeSkill(query string, metadata map[string]interface{}) string {
	// Explicit skill selection via metadata.
	if metadata != nil {
		if skill, ok := metadata["skill"].(string); ok {
			return skill
		}
	}

	// Keyword-based routing — check in priority order (most specific first).
	type skillMatch struct {
		id       string
		keywords []string
	}
	priorities := []skillMatch{
		{"code-analysis", []string{"callers", "callees", "impact", "dependency", "graph", "bağımlılık", "who calls", "call graph", "depends on", "references", "symbol"}},
		{"memory-management", []string{"remember", "forget", "recall", "hatırla", "unut", "bellek", "store this", "note this", "save this", "block"}}, // "memory"/"store"/"note" alone are too broad, match doc queries
		{"semantic-search", []string{"search", "find", "ara", "bul", "look for", "grep", "locate", "where is", "similar to"}},
		{"ask-rag", []string{"ask", "explain", "how", "why", "what", "describe", "sor", "anlat", "nasıl", "neden", "tell me", "summarize", "özetle"}},
	}

	words := splitWords(query)

	// Phase 1: a keyword as whole words.
	for _, sm := range priorities {
		for _, kw := range sm.keywords {
			if containsWords(words, splitWords(kw)) {
				if _, ok := s.handlers[sm.id]; ok {
					return sm.id
				}
			}
		}
	}

	// Phase 2: scoring-based fallback — count keyword overlap per skill.
	bestID := ""
	bestScore := 0
	for _, sm := range priorities {
		if _, ok := s.handlers[sm.id]; !ok {
			continue
		}
		score := 0
		for _, kw := range sm.keywords {
			// Partial match: any word in query starts with keyword prefix.
			prefix := []rune(foldCase(kw))
			if len(prefix) > 3 {
				prefix = prefix[:3]
			}
			for _, word := range words {
				if len([]rune(word)) >= 3 && strings.HasPrefix(word, string(prefix)) {
					score++
				}
			}
		}
		if score > bestScore {
			bestScore = score
			bestID = sm.id
		}
	}
	if bestID != "" {
		return bestID
	}

	// Default to ask-rag if registered.
	if _, ok := s.handlers["ask-rag"]; ok {
		return "ask-rag"
	}

	// Return first registered handler.
	for id := range s.handlers {
		return id
	}
	return ""
}

// containsWords reports whether the words of a keyword appear next to each
// other in words. The last one may carry a plural "s" ("symbol", "symbols").
func containsWords(words, keyword []string) bool {
	n := len(keyword)
	if n == 0 {
		return false
	}
	for i := 0; i+n <= len(words); i++ {
		last := words[i+n-1]
		if slices.Equal(words[i:i+n-1], keyword[:n-1]) &&
			(last == keyword[n-1] || last == keyword[n-1]+"s") {
			return true
		}
	}
	return false
}

// foldCase lower-cases s for matching. The dotless ı becomes i, because the
// lower case of a capital I depends on the language ("HATIRLA", "hatırla").
func foldCase(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "ı", "i")
}

// extractText concatenates all text parts from a message.
func extractText(parts []Part) string {
	var text string
	for _, p := range parts {
		if p.Text != "" {
			if text != "" {
				text += " "
			}
			text += p.Text
		}
	}
	return text
}

// splitWords splits a query into case-folded words of letters, digits and "_".
func splitWords(s string) []string {
	return strings.FieldsFunc(foldCase(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && r != '_'
	})
}

// storeTask keeps a finished task for GET /tasks/{id}: the last 1000 of them
// and at most maxTaskBytes of text. The newest task is always kept.
func (s *Server) storeTask(task *Task) {
	task.size = taskSize(task)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	task.seq = s.seq
	s.tasks[task.ID] = task
	s.bytes += task.size
	if len(s.tasks) > 1000 {
		s.evictOldTasks()
	}
	if s.bytes > maxTaskBytes {
		s.evictWhile(func() bool { return s.bytes > maxTaskBytes && len(s.tasks) > 1 })
	}
}

// withoutFileBytes copies a message without the content of its attachments:
// the client has them, and a task must not keep them in memory.
func withoutFileBytes(m Message) Message {
	m.Parts = slices.Clone(m.Parts)
	for i, p := range m.Parts {
		if p.File != nil {
			f := *p.File
			f.Bytes = ""
			m.Parts[i].File = &f
		}
	}
	return m
}

func taskSize(t *Task) int {
	n := 0
	count := func(parts []Part) {
		for _, p := range parts {
			n += len(p.Text) + len(p.MediaType)
			if p.File != nil {
				n += len(p.File.Name) + len(p.File.MimeType) + len(p.File.Bytes)
			}
		}
	}
	for _, m := range t.History {
		n += len(m.MessageID) + len(m.Role)
		count(m.Parts)
	}
	for _, a := range t.Artifacts {
		count(a.Parts)
	}
	if t.Status.Message != nil {
		count(t.Status.Message.Parts)
	}
	return n
}

// evictOldTasks removes the oldest finished tasks until 500 remain.
// Must be called with s.mu held.
func (s *Server) evictOldTasks() {
	s.evictWhile(func() bool { return len(s.tasks) > 500 })
}

// evictWhile removes finished tasks, oldest first, while more says so.
func (s *Server) evictWhile(more func() bool) {
	var done []*Task
	ids := make(map[*Task]string, len(s.tasks))
	for id, t := range s.tasks {
		if t.Status.State == TaskStateCompleted || t.Status.State == TaskStateFailed {
			done = append(done, t)
			ids[t] = id
		}
	}
	sort.Slice(done, func(i, j int) bool {
		if a, b := done[i].Status.Timestamp, done[j].Status.Timestamp; a != b {
			return a < b
		}
		return done[i].seq < done[j].seq
	})
	for _, t := range done {
		if !more() {
			return
		}
		s.bytes -= t.size
		delete(s.tasks, ids[t])
	}
}

func writeA2AError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(ErrorResponse{
		Error: struct {
			Code    int    `json:"code"`
			Status  string `json:"status"`
			Message string `json:"message"`
		}{
			Code:    status,
			Status:  code,
			Message: msg,
		},
	})
}

// DefaultAgentCard creates a standard agent card for gleann. baseURL is used
// as given; the caller resolves it (internal/server applies
// GLEANN_A2A_BASE_URL, the a2a_base_url config key and the bound address).
func DefaultAgentCard(version, baseURL string) AgentCard {
	if baseURL == "" {
		baseURL = "http://localhost:8080"
	}
	if version == "" {
		version = "dev"
	}

	return AgentCard{
		SecuritySchemes: map[string]SecurityScheme{
			"gleannBearer": {Type: "http", Scheme: "bearer", Description: "gleann API token (gleann token create)"},
		},
		Security:    []map[string][]string{{"gleannBearer": {}}},
		Name:        "gleann",
		Description: "Local-first semantic search, RAG, and persistent memory engine with code graph analysis. Indexes documents and code, answers questions with retrieved context, manages hierarchical long-term memory, and analyzes code dependencies.",
		Version:     version,
		SupportedInterfaces: []AgentInterface{
			{
				URL:             baseURL + "/a2a/v1",
				ProtocolBinding: "HTTP+JSON",
				ProtocolVersion: "1.0",
			},
		},
		Capabilities: AgentCapabilities{
			Streaming:         false,
			PushNotifications: false,
		},
		DefaultInputModes:  []string{"text/plain", "application/json"},
		DefaultOutputModes: []string{"text/plain", "application/json"},
		Skills: []AgentSkill{
			{
				ID:          "semantic-search",
				Name:        "Semantic Search",
				Description: "Search across indexed documents using hybrid vector + BM25 search with reranking",
				Tags:        []string{"search", "rag", "semantic", "vector", "hybrid"},
				Examples: []string{
					"Search for 'error handling patterns' in my codebase",
					"Find documents about authentication",
				},
			},
			{
				ID:          "ask-rag",
				Name:        "RAG Question Answering",
				Description: "Answer questions using retrieved context from indexed documents with memory-augmented generation",
				Tags:        []string{"rag", "qa", "llm", "memory", "generation"},
				Examples: []string{
					"How does the authentication module work?",
					"Explain the data flow in the payment system",
				},
			},
			{
				ID:          "code-analysis",
				Name:        "Code Graph Analysis",
				Description: "Analyze code dependencies, find callers/callees, and assess impact of changes using AST-based knowledge graphs",
				Tags:        []string{"code", "graph", "dependencies", "impact", "ast"},
				Examples: []string{
					"What functions call handleAuth?",
					"Show the impact of changing the User struct",
				},
			},
			{
				ID:          "memory-management",
				Name:        "Persistent Memory",
				Description: "Store, retrieve, search, and manage long-term memory blocks with hierarchical tiers, scoping, and character limits. Retrieval and search work with a query token; storing blocks requires an admin token",
				Tags:        []string{"memory", "context", "persistence", "knowledge", "blocks"},
				Examples: []string{
					"Remember that the API uses JWT tokens",
					"What do you know about the deployment process?",
				},
			},
			{
				ID:          "code-communities",
				Name:        "Code Community Detection",
				Description: "Run Louvain community detection on the code graph to discover tightly-connected groups of symbols, god nodes, and surprising cross-community edges",
				Tags:        []string{"code", "graph", "community", "louvain", "modularity"},
				Examples: []string{
					"Detect communities in the code graph",
					"Find god nodes in my codebase",
				},
			},
			{
				ID:          "repo-map",
				Name:        "Repository Map",
				Description: "Generate a compact PageRank-ranked text map of the repository suitable for LLM context injection",
				Tags:        []string{"code", "graph", "map", "pagerank", "context"},
				Examples: []string{
					"Generate a repo map for my project",
					"Show the most important symbols in the codebase",
				},
			},
			{
				ID:          "risk-analysis",
				Name:        "Change Risk Analysis",
				Description: "Compute change risk scores using PageRank centrality, coupling, and blast radius. Identifies critical/high/medium/low risk symbols and files",
				Tags:        []string{"code", "risk", "graph", "centrality", "blast-radius"},
				Examples: []string{
					"Which files are highest risk to change?",
					"Show risk analysis for my codebase",
				},
			},
			{
				ID:          "multimodal-analyze",
				Name:        "Multimodal Analysis",
				Description: "Analyze PDF documents, images, and video files using vision-capable LLMs. Extracts text, diagrams, and content descriptions. Attached files work with a query token; analyzing a server-local file path requires an admin token",
				Tags:        []string{"multimodal", "pdf", "video", "image", "vision"},
				Examples: []string{
					"Analyze this PDF document",
					"What's in this architecture diagram?",
				},
			},
		},
	}
}
