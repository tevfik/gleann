package tui

// BootstrapWithAPIKey is Bootstrap with only the host, key and dual models,
// replacing an existing configuration without asking (the pre-v1.21.1
// behaviour, kept for library callers).
//
// Usage from CLI:
//
//	gleann setup --bootstrap              # apply defaults, detect Ollama
//	gleann setup --bootstrap --host URL   # use specific Ollama host
//	gleann setup --bootstrap --code-model M1 --doc-model M2
//	gleann setup --bootstrap --host URL --ollama-api-key KEY
func BootstrapWithAPIKey(ollamaHost, ollamaAPIKey string, dualModels ...string) (*OnboardResult, error) {
	opts := BootstrapOptions{OllamaHost: ollamaHost, OllamaAPIKey: ollamaAPIKey}
	if len(dualModels) > 0 {
		opts.CodeModel = dualModels[0]
	}
	if len(dualModels) > 1 {
		opts.DocModel = dualModels[1]
	}
	return bootstrap(opts, nil)
}
