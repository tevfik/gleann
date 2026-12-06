package gleann

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseAudioLanguage(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ": "", "auto": "", "AUTO": "", "tr": "tr", " TR ": "tr", "yue": "yue",
		"tr,en": "tr,en", " TR , en,tr ": "tr,en", "en,tr": "en,tr", "tr,auto": "", "tr,tr": "tr"} {
		got, err := ParseAudioLanguage(in)
		if err != nil || got != want {
			t.Errorf("ParseAudioLanguage(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"t r", "tr;x", "../x", "türkçe", "waytoolonglanguage", "1", "tr,", ",tr", "tr,,en", "tr,e n", "tr,x1", "pt-br", "t", "tr,pt-br", "english"} {
		if got, err := ParseAudioLanguage(bad); err == nil {
			t.Errorf("ParseAudioLanguage(%q) = %q, want an error", bad, got)
		}
	}
}

func TestResolveAudioLanguage(t *testing.T) {
	t.Setenv(AudioLanguageEnv, "")
	if got := ResolveAudioLanguage("tr", nil); got != "tr" {
		t.Errorf("config only: %q", got)
	}
	if got := ResolveAudioLanguage("", nil); got != "" {
		t.Errorf("unset: %q", got)
	}
	if got := ResolveAudioLanguage("bad value", nil); got != "" {
		t.Errorf("invalid config is ignored: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "de")
	if got := ResolveAudioLanguage("tr", nil); got != "de" {
		t.Errorf("environment beats config: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "auto")
	if got := ResolveAudioLanguage("tr", nil); got != "" {
		t.Errorf("environment auto beats config: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "not a code")
	if got := ResolveAudioLanguage("tr", nil); got != "tr" {
		t.Errorf("invalid environment falls back to config: %q", got)
	}
}

func TestInvalidAudioLanguageEnvWarnsAndConfigApplies(t *testing.T) {
	t.Setenv(AudioLanguageEnv, "not a code")
	var warned []string
	warn := func(f string, a ...any) { warned = append(warned, fmt.Sprintf(f, a...)) }
	if got := ResolveAudioLanguage("tr", warn); got != "tr" {
		t.Errorf("config applies when the variable is invalid: %q", got)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], AudioLanguageEnv) {
		t.Errorf("warnings: %v", warned)
	}
	if AudioLanguageEnvActive() {
		t.Error("an invalid variable must not count as overriding")
	}
	t.Setenv(AudioLanguageEnv, "en")
	warned = nil
	if got := ResolveAudioLanguage("tr", warn); got != "en" || len(warned) != 0 || !AudioLanguageEnvActive() {
		t.Errorf("valid variable: %q %v", got, warned)
	}
}
