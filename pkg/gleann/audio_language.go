package gleann

import (
	"fmt"
	"os"
	"strings"
)

// AudioLanguageEnv names the environment variable that sets the language of
// audio transcription. It beats the audio_language config key.
const AudioLanguageEnv = "GLEANN_AUDIO_LANGUAGE"

// ParseAudioLanguage checks and normalises an audio language: a language code
// such as "tr", "en" or "pt-br" (lower case), or "" for the transcription
// plugin's own choice. "auto" means the same as "". Anything else is an error.
func ParseAudioLanguage(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "auto" {
		return "", nil
	}
	if len(s) > 12 {
		return "", fmt.Errorf("invalid language %q: use a language code such as tr or en, or auto", s)
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && c != '-' {
			return "", fmt.Errorf("invalid language %q: use a language code such as tr or en, or auto", s)
		}
	}
	return s, nil
}

// ResolveAudioLanguage returns the language to send to the audio
// transcription plugin: GLEANN_AUDIO_LANGUAGE when it is set and valid, else
// the audio_language config value (cfg) when valid, else "" (the plugin
// detects the language itself). Invalid values are ignored, like the other
// plugin settings.
func ResolveAudioLanguage(cfg string) string {
	if v, ok := os.LookupEnv(AudioLanguageEnv); ok && strings.TrimSpace(v) != "" {
		if l, err := ParseAudioLanguage(v); err == nil {
			return l
		}
	}
	l, _ := ParseAudioLanguage(cfg)
	return l
}
