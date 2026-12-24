package tui

import (
	"fmt"
	"os"

	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
)

// transcript keeps a chat in the conversation store, where /history,
// `gleann chat --list`, `gleann ask --continue`, the REST API and the web UI
// find it. It is saved after every answer, so that a closed terminal loses
// nothing. A nil transcript saves nothing.
type transcript struct {
	conv    *conversations.Conversation // nil until the first answer
	savedID string                      // the conversation written last
	err     error                       // of the last save
}

// begin makes the following answers part of conv, or of a new conversation
// when conv is nil. What was saved before stays in the store.
func (t *transcript) begin(conv *conversations.Conversation) {
	if t != nil {
		t.conv = conv
	}
}

// save writes the history of the chat. indexes is the scope it now searches.
func (t *transcript) save(chat *gleann.LeannChat, indexes []string, model string) {
	if t == nil || len(chat.History()) == 0 {
		return
	}
	var msgs []conversations.Message
	if t.conv == nil {
		t.conv = &conversations.Conversation{}
	} else {
		// The UI takes the system prompt of a resumed conversation out of the history.
		for _, m := range t.conv.Messages {
			if m.Role == "system" {
				msgs = append(msgs, m)
			}
		}
	}
	for _, m := range chat.History() {
		if m.Role != "system" {
			msgs = append(msgs, conversations.Message{Role: m.Role, Content: m.Content})
		}
	}
	t.conv.Messages, t.conv.Indexes, t.conv.Model = msgs, indexes, model
	if t.err = conversations.DefaultStore().Save(t.conv); t.err == nil {
		t.savedID = t.conv.ID
	}
}

// report tells on exit where the chat is, or that it could not be saved.
func (t *transcript) report() {
	switch {
	case t == nil:
	case t.err != nil:
		fmt.Fprintf(os.Stderr, "Warning: could not save the chat: %v\n", t.err)
	case t.savedID != "":
		id := conversations.ShortID(t.savedID)
		fmt.Printf("\nChat saved as %s. Resume it with /history in a chat, or: gleann ask --continue %s --interactive\n", id, id)
	}
}
