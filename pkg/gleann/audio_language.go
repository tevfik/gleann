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
// such as "tr", "en" or "pt-br" (lower case), a comma list of codes such as
// "tr,en" (the plugin picks the most probable one by detection), or "" for the
// plugin's own choice. "auto" means the same as "", also inside a list. In a
// list every code is checked, duplicates are dropped and the order is kept;
// the result is the codes joined by commas without spaces. Anything else is an
// error.
func ParseAudioLanguage(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", nil
	}
	var codes []string
	seen := map[string]bool{}
	for _, c := range strings.Split(s, ",") {
		c = strings.TrimSpace(c)
		if c == "auto" {
			return "", nil
		}
		if err := checkLanguageCode(c, s); err != nil {
			return "", err
		}
		if !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	return strings.Join(codes, ","), nil
}

func checkLanguageCode(c, whole string) error {
	bad := c == "" || len(c) > 12
	for _, r := range c {
		if (r < 'a' || r > 'z') && r != '-' {
			bad = true
		}
	}
	if bad {
		return fmt.Errorf("invalid language %q: use a language code such as tr or en, a list such as tr,en, or auto", whole)
	}
	return nil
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
