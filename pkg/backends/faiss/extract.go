//go:build cgo && faiss

package faiss

/*
#cgo CFLAGS: -w
#include <faiss/c_api/Index_c.h>
*/
import "C"
import (
	"fmt"

	"github.com/tevfik/gleann/modules/hnsw"
)

// ExtractTopology extracts the HNSW graph structure from a FAISS index
// by serializing through the stable C API and parsing the wire format in Go,
// then combines it with the original embeddings to produce a GraphTopology
// that can be fed to hnsw.NewGraphFromTopology.
func ExtractTopology(index *C.FaissIndex, embeddings [][]float32, m int) (hnsw.GraphTopology, error) {
	data, err := serializeIndex(index)
	if err != nil {
		return hnsw.GraphTopology{}, fmt.Errorf("serialize FAISS index for topology extraction: %w", err)
	}
	return parseFAISSHNSWTopology(data, embeddings, m)
}
