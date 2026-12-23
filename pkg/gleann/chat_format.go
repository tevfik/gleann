package gleann

import "strings"

// chatFormat is the way a local chat model marks the turns of a conversation.
// A model that is given another one's marks reads them as text, and ends its
// answers with them instead of stopping.
type chatFormat int

const (
	formatChatML chatFormat = iota // Qwen, SmolLM and most others
	formatLlama3
	formatGemma
)

// detectChatFormat picks the format whose marks are tokens of the model.
func detectChatFormat(isToken func(string) bool) chatFormat {
	switch {
	case isToken("<|im_start|>"):
		return formatChatML
	case isToken("<|start_header_id|>"):
		return formatLlama3
	case isToken("<start_of_turn>"):
		return formatGemma
	}
	return formatChatML
}

// chatMarks takes the turn marks out of a message: a document about chat models
// would otherwise end the turn it is quoted in.
var chatMarks = strings.NewReplacer(
	"<|im_start|>", "<im_start>", "<|im_end|>", "<im_end>",
	"<|begin_of_text|>", "<begin_of_text>", "<|end_of_text|>", "<end_of_text>",
	"<|start_header_id|>", "<start_header_id>", "<|end_header_id|>", "<end_header_id>",
	"<|eot_id|>", "<eot_id>", "<|endoftext|>", "<endoftext>",
	"<start_of_turn>", "< start_of_turn >", "<end_of_turn>", "< end_of_turn >",
)

// prompt renders the conversation up to the point where the model answers.
func (f chatFormat) prompt(messages []ChatMessage) string {
	var sb strings.Builder
	switch f {
	case formatLlama3:
		sb.WriteString("<|begin_of_text|>")
	case formatGemma:
		sb.WriteString("<bos>")
	}
	system := ""
	for _, m := range messages {
		text := chatMarks.Replace(m.Content)
		if text == "" {
			continue
		}
		role := m.Role
		if role == "" {
			role = "user"
		}
		switch f {
		case formatLlama3:
			sb.WriteString("<|start_header_id|>" + role + "<|end_header_id|>\n\n" + text + "<|eot_id|>")
		case formatGemma:
			// Gemma knows no system role: its text opens the first user turn.
			if role == "system" {
				system += text + "\n\n"
				continue
			}
			if role == "assistant" {
				role = "model"
			} else {
				text, system = system+text, ""
			}
			sb.WriteString("<start_of_turn>" + role + "\n" + text + "<end_of_turn>\n")
		default:
			sb.WriteString("<|im_start|>" + role + "\n" + text + "<|im_end|>\n")
		}
	}
	switch f {
	case formatLlama3:
		sb.WriteString("<|start_header_id|>assistant<|end_header_id|>\n\n")
	case formatGemma:
		sb.WriteString("<start_of_turn>model\n")
	default:
		sb.WriteString("<|im_start|>assistant\n")
	}
	return sb.String()
}
