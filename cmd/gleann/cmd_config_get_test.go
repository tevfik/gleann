package main

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestCLIConfigGet(t *testing.T) {
	e := newCLIEnv(t)
	for _, kv := range [][2]string{{"llm_model", "m1"}, {"top_k", "7"}, {"openai_api_key", "sk-secretsecret"}} {
		wantExit(t, e.run("config", "set", kv[0], kv[1]), 0)
	}
	for key, want := range map[string]string{
		"llm_model": "m1", "LLM-Model": "m1", "top_k": "7", "backend": gleann.DefaultConfig().Backend, "api-key": "sk-…",
	} {
		r := e.run("config", "get", key)
		wantExit(t, r, 0)
		if strings.TrimSpace(r.Out) != want {
			t.Errorf("config get %s = %q, want %q", key, r.Out, want)
		}
	}
	r := e.run("config", "get", "system_prompt")
	wantExit(t, r, 0)
	if r.Out != "" || !strings.Contains(r.Err, "not set") {
		t.Errorf("unset key: %q, %q", r.Out, r.Err)
	}
	r = e.run("config", "get", "llm_modle")
	wantExit(t, r, 1)
	mustContain(t, "typo", r.Err, "did you mean llm_model?")
	wantExit(t, e.run("config", "get"), 1)
}
