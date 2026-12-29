package embedding

// cacheKey produces a hex-encoded SHA-256 hash of model+text.
func cacheKey(model, text string) string {
	return cacheKeySalted(model, "", text)
}
