//go:build !(cgo && faiss)

package gleann

// defaultBackend returns "auto" when FAISS is not available: no graph to build for
// small indexes, HNSW for large ones (docs/plans/020).
func defaultBackend() string {
	return "auto"
}
