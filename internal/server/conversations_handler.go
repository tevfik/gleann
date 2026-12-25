package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
)

// conversationFilter returns which conversations the request may use (nil:
// all). A restricted client gets those whose indexes are all accessible to it;
// one that names no index belongs to nobody in particular and stays hidden.
func (s *Server) conversationFilter(r *http.Request) func(*conversations.Conversation) bool {
	if !clientRestricted(r) {
		return nil
	}
	allowed := map[string]bool{}
	return func(c *conversations.Conversation) bool {
		for _, n := range c.Indexes {
			ok, known := allowed[n]
			if !known {
				ok = gleann.ValidateName(n) == nil && s.checkIndexAccess(r, n) == nil
				allowed[n] = ok
			}
			if !ok {
				return false
			}
		}
		return len(c.Indexes) > 0
	}
}

// listConversations returns the conversations the request may use.
func (s *Server) listConversations(r *http.Request) ([]conversations.Conversation, error) {
	convs, err := conversations.DefaultStore().List()
	if keep := s.conversationFilter(r); err == nil && keep != nil {
		convs = slices.DeleteFunc(convs, func(c conversations.Conversation) bool { return !keep(&c) })
	}
	return convs, err
}

// getConversation reads the conversation with exactly this ID, for the routes
// that change one: a prefix or a title could name another than meant. One the
// client may not use is reported like one that does not exist.
func (s *Server) getConversation(r *http.Request, id string) (*conversations.Conversation, bool) {
	conv, err := conversations.DefaultStore().Get(id)
	if err != nil {
		return nil, false
	}
	keep := s.conversationFilter(r)
	return conv, keep == nil || keep(conv)
}

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	convs, err := s.listConversations(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversations: "+err.Error())
		return
	}

	type convSummary struct {
		ID        string `json:"id"`
		ShortID   string `json:"short_id"`
		Title     string `json:"title"`
		Model     string `json:"model"`
		Indexes   string `json:"indexes"`
		Messages  int    `json:"message_count"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}

	items := []convSummary{} // [] in JSON, not null
	for _, c := range convs {
		items = append(items, convSummary{
			ID:        c.ID,
			ShortID:   conversations.ShortID(c.ID),
			Title:     c.Title,
			Model:     c.Model,
			Indexes:   c.IndexLabel(),
			Messages:  c.MessageCount(),
			CreatedAt: c.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			UpdatedAt: c.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"conversations": items,
		"count":         len(items),
	})
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	conv, err := conversations.DefaultStore().LoadWhere(id, s.conversationFilter(r))
	if errors.Is(err, conversations.ErrAmbiguous) {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "conversation not found: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, conv)
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	conv, ok := s.getConversation(r, id)
	if !ok {
		writeError(w, http.StatusNotFound, "conversation not found: "+id)
		return
	}
	if err := conversations.DefaultStore().Delete(conv.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete conversation: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status": "deleted",
		"id":     id,
	})
}

// handleClearConversations clears the chat history: all of it, or what a
// restricted client may use.
func (s *Server) handleClearConversations(w http.ResponseWriter, r *http.Request) {
	store := conversations.DefaultStore()
	convs, err := s.listConversations(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	count := 0
	for _, c := range convs {
		if store.Delete(c.ID) == nil {
			count++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "count": count})
}

type updateConversationRequest struct {
	Title string `json:"title"`
}

// handleUpdateConversation updates a conversation's title.
func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	var req updateConversationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	conv, ok := s.getConversation(r, id)
	if !ok {
		writeError(w, http.StatusNotFound, "conversation not found: "+id)
		return
	}

	conv.Title = req.Title
	if err := conversations.DefaultStore().Save(conv); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save conversation: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, conv)
}
