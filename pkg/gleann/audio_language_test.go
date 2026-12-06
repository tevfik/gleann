package gleann

import "testing"

func TestParseAudioLanguage(t *testing.T) {
	for in, want := range map[string]string{"": "", "  ": "", "auto": "", "AUTO": "", "tr": "tr", " TR ": "tr", "pt-br": "pt-br", "yue": "yue",
		"tr,en": "tr,en", " TR , en,tr ": "tr,en", "en,tr": "en,tr", "tr,auto": "", "tr,tr": "tr"} {
		got, err := ParseAudioLanguage(in)
		if err != nil || got != want {
			t.Errorf("ParseAudioLanguage(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"t r", "tr;x", "../x", "türkçe", "waytoolonglanguage", "1", "tr,", ",tr", "tr,,en", "tr,e n", "tr,x1"} {
		if got, err := ParseAudioLanguage(bad); err == nil {
			t.Errorf("ParseAudioLanguage(%q) = %q, want an error", bad, got)
		}
	}
}

func TestResolveAudioLanguage(t *testing.T) {
	t.Setenv(AudioLanguageEnv, "")
	if got := ResolveAudioLanguage("tr"); got != "tr" {
		t.Errorf("config only: %q", got)
	}
	if got := ResolveAudioLanguage(""); got != "" {
		t.Errorf("unset: %q", got)
	}
	if got := ResolveAudioLanguage("bad value"); got != "" {
		t.Errorf("invalid config is ignored: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "de")
	if got := ResolveAudioLanguage("tr"); got != "de" {
		t.Errorf("environment beats config: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "auto")
	if got := ResolveAudioLanguage("tr"); got != "" {
		t.Errorf("environment auto beats config: %q", got)
	}
	t.Setenv(AudioLanguageEnv, "not a code")
	if got := ResolveAudioLanguage("tr"); got != "tr" {
		t.Errorf("invalid environment falls back to config: %q", got)
	}
}
