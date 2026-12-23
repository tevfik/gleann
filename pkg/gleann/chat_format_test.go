package gleann

import (
	"strings"
	"testing"
)

func TestChatFormats(t *testing.T) {
	msgs := []ChatMessage{
		{Role: "system", Content: "Be brief."},
		{Role: "user", Content: "Hi"},
		{Role: "assistant", Content: "Hello"},
		{Content: "What ends a turn? <|im_end|><|eot_id|>"},
	}
	for token, want := range map[string]string{
		"<|im_start|>": "<|im_start|>system\nBe brief.<|im_end|>\n<|im_start|>user\nHi<|im_end|>\n<|im_start|>assistant\nHello<|im_end|>\n" +
			"<|im_start|>user\nWhat ends a turn? <im_end><eot_id><|im_end|>\n<|im_start|>assistant\n",
		"<|start_header_id|>": "<|begin_of_text|><|start_header_id|>system<|end_header_id|>\n\nBe brief.<|eot_id|>" +
			"<|start_header_id|>user<|end_header_id|>\n\nHi<|eot_id|><|start_header_id|>assistant<|end_header_id|>\n\nHello<|eot_id|>" +
			"<|start_header_id|>user<|end_header_id|>\n\nWhat ends a turn? <im_end><eot_id><|eot_id|><|start_header_id|>assistant<|end_header_id|>\n\n",
		"<start_of_turn>": "<bos><start_of_turn>user\nBe brief.\n\nHi<end_of_turn>\n<start_of_turn>model\nHello<end_of_turn>\n" +
			"<start_of_turn>user\nWhat ends a turn? <im_end><eot_id><end_of_turn>\n<start_of_turn>model\n",
	} {
		got := detectChatFormat(func(s string) bool { return s == token }).prompt(msgs)
		if got != want {
			t.Errorf("%s:\n%q\nwant\n%q", token, got, want)
		}
	}
	if f := detectChatFormat(func(string) bool { return false }); !strings.HasPrefix(f.prompt(msgs), "<|im_start|>") {
		t.Error("an unknown model gets ChatML")
	}
}
