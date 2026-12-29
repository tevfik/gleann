// Package main defaults — centralized constants for the gleann CLI.
package main

const (
	// DefaultEmbeddingModel is the default embedding model.
	DefaultEmbeddingModel = "bge-m3"

	// DefaultLLMModel is the default LLM model for ask/chat commands.
	// Must match pkg/gleann.DefaultModelName — update both together.
	DefaultLLMModel = "llama3.2:3b"

	// DefaultProvider is the default embedding provider.
	DefaultProvider = "ollama"

	// DefaultLLMProvider is the default LLM provider.
	DefaultLLMProvider = "ollama"
)
