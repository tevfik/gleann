package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
)

// ── Commands ───────────────────────────────────────────────────

// waitForToken waits for the next token from the channel.
func waitForToken(ch <-chan string) tea.Cmd {
	return func() tea.Msg {
		token, ok := <-ch
		if !ok {
			// Channel closed, streaming done.
			return streamDoneMsg{}
		}
		if strings.HasPrefix(token, "\x00ERROR:") {
			return streamErrorMsg{err: fmt.Errorf("%s", token[7:])}
		}
		return streamTokenMsg{token: token}
	}
}

// errAnswerCancelled ends an answer that esc stopped.
var errAnswerCancelled = errors.New("answer cancelled")

// endAnswer forgets the answer that just ended.
func (m *ChatModel) endAnswer() {
	m.streamChan = nil
	if m.cancelAnswer != nil {
		m.cancelAnswer() // releases its context
		m.cancelAnswer = nil
	}
}

// askLLMStreamWithMedia performs streaming RAG, optionally with attached media.
func (m ChatModel) askLLMStreamWithMedia(ctx context.Context, question string, images []string) tea.Cmd {
	chat := m.chat
	topK := m.topK
	rerank := m.rerankEnabled
	memMgr := m.memoryMgr
	gate := m.memNotice
	attachedFiles := m.attachedFiles

	return func() tea.Msg {
		// Refresh the current repository's memory context before each query.
		var notice string
		if err := memory.InjectRepoContextErr(chat, memMgr); gate.report(err) {
			notice = "⚠ Memory not injected: " + err.Error()
		}

		// Build context from attached files.
		question += attachedFilesContext(attachedFiles)

		tokenChan := make(chan string, 100)

		go func() {
			defer close(tokenChan)
			var err error
			if len(images) > 0 {
				_, err = chat.AskStreamWithImages(ctx, question, images,
					func(token string) {
						tokenChan <- token
					},
					gleann.WithTopK(topK),
					gleann.WithReranker(rerank))
			} else {
				_, err = chat.AskStream(ctx, question,
					func(token string) {
						tokenChan <- token
					},
					gleann.WithTopK(topK),
					gleann.WithReranker(rerank))
			}
			if ctx.Err() != nil {
				err = errAnswerCancelled
			}
			if err != nil {
				tokenChan <- "\x00ERROR:" + err.Error()
			}
		}()

		return streamStartMsg{tokenChan: tokenChan, notice: notice}
	}
}
