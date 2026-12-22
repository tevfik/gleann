// Package server — request body size limit middleware.
//
// Without an explicit limit, a malicious client can stream gigabytes
// into json.Decode and exhaust process memory. Most gleann endpoints
// accept compact JSON payloads; the default cap of 16 MiB is more than
// enough for build requests with thousands of small items.
//
// Override with GLEANN_MAX_BODY_BYTES (set to 0 to disable).
package server

import (
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
)

const (
	defaultMaxBodyBytes         = 16 << 20 // 16 MiB
	defaultMaxUploadBytes int64 = 2 << 30  // 2 GiB: recordings and scans are large, and uploads spill to disk
	uploadFramingOverhead       = 1 << 20  // 1 MiB allowance for multipart headers/boundaries
	defaultMCPUploadBytes int64 = 64 << 20 // decoded gleann_index_file limit; keep equal to internal/mcp
)

var (
	maxBodyOnce sync.Once
	maxBodyVal  int64
)

func maxBodyBytes() int64 {
	maxBodyOnce.Do(func() {
		maxBodyVal = defaultMaxBodyBytes
		if v := os.Getenv("GLEANN_MAX_BODY_BYTES"); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				maxBodyVal = n
			}
		}
	})
	return maxBodyVal
}

func maxUploadBytes() int64 {
	if v := strings.TrimSpace(os.Getenv("GLEANN_MAX_UPLOAD_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return defaultMaxUploadBytes
}

// mcpBodyBytes is the body cap of POST /mcp: room for one gleann_index_file
// call at its limit (GLEANN_MCP_MAX_UPLOAD_BYTES decoded, sent as base64 inside
// JSON), or the general cap when that is larger.
func mcpBodyBytes(general int64) int64 {
	upload := defaultMCPUploadBytes
	if v := strings.TrimSpace(os.Getenv("GLEANN_MCP_MAX_UPLOAD_BYTES")); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			upload = n
		}
	}
	if upload > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return max(general, (upload+2)/3*4+uploadFramingOverhead)
}

// bodyLimitMiddleware enforces a per-request body cap for methods that
// typically carry payloads (POST, PUT, PATCH). Routes that enforce their own
// higher limits (/upload and pass-through /v1/chat/completions) are exempted
// here so their 413 / 64 MiB handling remains reachable.
func bodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if (strings.HasPrefix(p, "/api/indexes/") && strings.HasSuffix(p, "/upload")) ||
			strings.HasSuffix(p, "/chat/completions") {
			next.ServeHTTP(w, r)
			return
		}
		limit := maxBodyBytes()
		if limit > 0 && (p == "/mcp" || strings.HasPrefix(p, "/mcp/")) {
			limit = mcpBodyBytes(limit)
		}
		if limit > 0 && r.Body != nil {
			switch r.Method {
			case http.MethodPost, http.MethodPut, http.MethodPatch:
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
		}
		next.ServeHTTP(w, r)
	})
}
