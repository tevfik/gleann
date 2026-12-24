// Package modelmarks keeps the control marks of chat models inside retrieved text from being read as marks.
package modelmarks

import "strings"

// All are the control marks of the usual chat models, as their tokenizers know them. An LLM server that reads the
// finished prompt as one text takes these characters for a mark wherever they stand, inside a retrieved passage too.
// A new model's marks are added here; each starts with "<" and has no other "<".
var All = strings.Fields(`
	<|im_start|> <|im_end|> <|im_sep|> <|endoftext|> <think> </think> <tool_call> </tool_call> <tool_response> </tool_response>
	<|image_pad|> <|video_pad|> <|vision_pad|> <|vision_start|> <|vision_end|> <|object_ref_start|> <|object_ref_end|>
	<|box_start|> <|box_end|> <|quad_start|> <|quad_end|> <|fim_prefix|> <|fim_middle|> <|fim_suffix|> <|fim_pad|>
	<|repo_name|> <|file_sep|> <|audio_start|> <|audio_end|> <|audio_pad|> <tts_pad> <tts_text_bos>
	<tts_text_bos_single> <tts_text_eod>
	<|turn> <turn|> <|channel> <channel|> <|think|> <|tool> <tool|> <|tool_call> <tool_call|> <|tool_response>
	<tool_response|> <|"|> <|image> <|image|> <image|> <|video|> <|audio> <|audio|> <audio|> <bos> <eos> <pad> <unk> <mask>
	<start_of_turn> <end_of_turn>
	<|pad|> <|begin_of_text|> <|end_of_text|> <|start_header_id|> <|end_header_id|> <|eot_id|> <|eom_id|> <|python_tag|>
	<|start|> <|end|> <|message|> <|channel|> <|constrain|> <|call|> <|return|> <|startoftext|>
	<|system|> <|user|> <|assistant|> <|observation|> <s> </s>
`)

var replacer = func() *strings.Replacer {
	pairs := make([]string, 0, 2*len(All))
	for _, m := range All {
		pairs = append(pairs, m, "< "+m[1:])
	}
	return strings.NewReplacer(pairs...)
}()

// Plain writes a space after the "<" of every mark, so the model reads it as text ("< |im_end|>").
// Text without a mark comes back unchanged.
func Plain(text string) string { return replacer.Replace(text) }
