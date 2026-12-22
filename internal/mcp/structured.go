package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"reflect"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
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
	mcpErrTimeout           = "timeout"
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
func structuredError(err error, what string) *mcp.CallToolResult {
	if err == nil {
		return newStructuredError(mcpErrInternal, what, 0)
	}
	msg := err.Error()
	if what != "" {
		msg = what + ": " + msg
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
	case errors.Is(err, context.DeadlineExceeded):
		code = mcpErrTimeout
	}
	return newStructuredError(code, msg, retry)
}

// structuredJSONResult returns structured content with a JSON text fallback.
func structuredJSONResult(v any) *mcp.CallToolResult {
	return mcp.NewToolResultStructuredOnly(v)
}

// withOutputSchema advertises T as the tool's output schema. It replaces
// mcp.WithOutputSchema, whose generated schema promises both less and more than
// gleann does: it closes every object with additionalProperties:false (so a
// client holding a cached schema would reject a result with a new field),
// declares every slice and pointer nullable, and drops the date-time format.
func withOutputSchema[T any]() mcp.ToolOption {
	return func(t *mcp.Tool) {
		schema, err := jsonschema.For[T](&jsonschema.ForOptions{
			TypeSchemas: map[reflect.Type]*jsonschema.Schema{
				reflect.TypeFor[time.Time](): {Type: "string", Format: "date-time"},
			},
		})
		if err != nil {
			// T is fixed at compile time, so this is a programming error.
			panic(fmt.Sprintf("output schema of tool %s: %v", t.Name, err))
		}
		relaxOutputSchema(schema, false)
		raw, err := json.Marshal(schema)
		if err != nil {
			panic(fmt.Sprintf("output schema of tool %s: %v", t.Name, err))
		}
		var out mcp.ToolOutputSchema
		if err := json.Unmarshal(raw, &out); err != nil {
			panic(fmt.Sprintf("output schema of tool %s: %v", t.Name, err))
		}
		// Decoding records the struct field order; keep properties sorted.
		out.PropertyOrder = nil
		t.OutputSchema = out
	}
}

// relaxOutputSchema aligns an inferred schema with the payloads gleann sends:
// objects may gain fields, lists are never null, and an optional field is left
// out rather than null. Only a required pointer (nullable) can be null.
func relaxOutputSchema(s *jsonschema.Schema, nullable bool) {
	if s == nil {
		return
	}
	if len(s.Types) == 2 && s.Types[0] == "null" && (!nullable || s.Types[1] == "array") {
		s.Type, s.Types = s.Types[1], nil
	}
	if ap := s.AdditionalProperties; ap != nil {
		if ap.Type == "" && ap.Types == nil {
			s.AdditionalProperties = nil // "nothing else" or "anything"
		} else {
			relaxOutputSchema(ap, false)
		}
	}
	relaxOutputSchema(s.Items, false)
	for name, prop := range s.Properties {
		relaxOutputSchema(prop, slices.Contains(s.Required, name))
	}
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
