package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Machine-readable error codes used by the structured MCP tools. Clients can
// branch on these instead of parsing English error text.
const (
	mcpErrInvalidArgument   = "invalid_argument"
	mcpErrNotFound          = "not_found"
	mcpErrAlreadyExists     = "already_exists"
	mcpErrBusy              = "busy"
	mcpErrUnauthorized      = "unauthorized"
	mcpErrUnsupportedFormat = "unsupported_format"
	mcpErrExtractFailed     = "extract_failed"
	mcpErrInternal          = "internal"
)

// mcpErrorPayload is the structured error object returned with IsError=true.
type mcpErrorPayload struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	RetryAfterS int    `json:"retry_after_s,omitempty"`
}

type mcpErrorEnvelope struct {
	Error mcpErrorPayload `json:"error"`
}

// newStructuredError builds a tool error with structuredContent and a human
// readable text fallback.
func newStructuredError(code, message string, retryAfterS int) *mcp.CallToolResult {
	return &mcp.CallToolResult{
		IsError: true,
		Content: []mcp.Content{mcp.NewTextContent(message)},
		StructuredContent: mcpErrorEnvelope{Error: mcpErrorPayload{
			Code: code, Message: message, RetryAfterS: retryAfterS,
		}},
	}
}

// structuredError maps a Go error to a machine-readable tool result.
func structuredError(err error, context string) *mcp.CallToolResult {
	if err == nil {
		return newStructuredError(mcpErrInternal, context, 0)
	}
	msg := err.Error()
	if context != "" {
		msg = context + ": " + msg
	}
	code := mcpErrInternal
	retry := 0
	switch {
	case errors.Is(err, gleann.ErrIndexNotFound), errors.Is(err, fs.ErrNotExist):
		code = mcpErrNotFound
	case errors.Is(err, gleann.ErrOldStoreFormat):
		code = mcpErrUnsupportedFormat
	case errors.Is(err, indexing.ErrIndexExists):
		code = mcpErrAlreadyExists
	case gleann.IsStoreBusy(err):
		code = mcpErrBusy
		retry = 5
	}
	return newStructuredError(code, msg, retry)
}

// structuredJSONResult returns structured content with a JSON text fallback.
func structuredJSONResult(v any) *mcp.CallToolResult {
	return mcp.NewToolResultStructuredOnly(v)
}

// jsonText renders v for human-readable text fallbacks.
func jsonText(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}

// jsonInt reads an integer JSON argument. JSON numbers decode as float64;
// non-integral values are rejected rather than silently truncated.
func jsonInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	}
	return 0, false
}

// parseListingArgs validates offset/limit with the same bounds as the REST
// listing endpoints. A missing limit is returned as 0 (the store default).
func parseListingArgs(args map[string]any) (limit, offset int, err error) {
	if v, ok := args["limit"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n < 1 || n > gleann.MaxPassageListLimit {
			return 0, 0, fmt.Errorf("limit must be an integer between 1 and %d", gleann.MaxPassageListLimit)
		}
		limit = n
	}
	if v, ok := args["offset"]; ok && v != nil {
		n, ok := jsonInt(v)
		if !ok || n < 0 {
			return 0, 0, errors.New("offset must be a non-negative integer")
		}
		offset = n
	}
	return limit, offset, nil
}
