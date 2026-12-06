package gleann

import (
	"fmt"
	"os"
	"strings"
)

// AudioLanguageEnv names the environment variable that sets the language of
// audio transcription. It beats the audio_language config key.
const AudioLanguageEnv = "GLEANN_AUDIO_LANGUAGE"

// ParseAudioLanguage checks and normalises an audio language: an ISO 639 code
// of two or three letters such as "tr", "en" or "yue" (lower case; region
// forms such as "pt-br" are not accepted), a comma list of codes such as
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
		if !validLanguageCode(c) {
			return "", fmt.Errorf("invalid language %q: use a two or three letter language code such as tr or en, a list such as tr,en, or auto", s)
		}
		if !seen[c] {
			seen[c] = true
			codes = append(codes, c)
		}
	}
	return strings.Join(codes, ","), nil
}

func validLanguageCode(c string) bool {
	if len(c) < 2 || len(c) > 3 {
		return false
	}
	for _, r := range c {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// audioLanguageEnvValue returns the language from GLEANN_AUDIO_LANGUAGE and
// whether the variable is set to a usable value (an empty variable is unset).
// bad is non-empty when it is set but invalid.
func audioLanguageEnvValue() (lang string, ok bool, bad string) {
	v, set := os.LookupEnv(AudioLanguageEnv)
	if !set || strings.TrimSpace(v) == "" {
		return "", false, ""
	}
	l, err := ParseAudioLanguage(v)
	if err != nil {
		return "", false, v
	}
	return l, true, ""
}

// AudioLanguageEnvActive reports whether GLEANN_AUDIO_LANGUAGE is set to a
// valid value, so that it overrides the config key.
func AudioLanguageEnvActive() bool {
	_, ok, _ := audioLanguageEnvValue()
	return ok
}

// ResolveAudioLanguage returns the language to send to the audio
// transcription plugin: GLEANN_AUDIO_LANGUAGE when it is set and valid, else
// the audio_language config value (cfg) when valid, else "" (the plugin
// detects the language itself). When the variable is set but invalid, warn (if
// not nil) is called once with a message and the config value applies.
func ResolveAudioLanguage(cfg string, warn func(format string, a ...any)) string {
	l, ok, bad := audioLanguageEnvValue()
	if ok {
		return l
	}
	if bad != "" && warn != nil {
		warn("Warning: %s=%q is not a language code (use two or three letters such as tr or en, a list such as tr,en, or auto); it is ignored\n", AudioLanguageEnv, bad)
	}
	l, _ = ParseAudioLanguage(cfg)
	return l
}
