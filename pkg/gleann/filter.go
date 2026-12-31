// Package gleann provides metadata filtering for search results.
package gleann

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/modules/chunking"
)

// FilterOperator defines a metadata filter comparison operator.
type FilterOperator string

const (
	OpEqual        FilterOperator = "eq"
	OpNotEqual     FilterOperator = "ne"
	OpGreaterThan  FilterOperator = "gt"
	OpGreaterEqual FilterOperator = "gte"
	OpLessThan     FilterOperator = "lt"
	OpLessEqual    FilterOperator = "lte"
	OpIn           FilterOperator = "in"
	OpNotIn        FilterOperator = "nin"
	OpContains     FilterOperator = "contains"
	OpStartsWith   FilterOperator = "startswith"
	OpEndsWith     FilterOperator = "endswith"
	OpExists       FilterOperator = "exists"
)

// MetadataFilter represents a single filter condition.
type MetadataFilter struct {
	Field    string         `json:"field"`
	Operator FilterOperator `json:"operator"`
	Value    any            `json:"value"`
}

// validFilterOperators lists every operator evaluateFilter understands.
var validFilterOperators = map[FilterOperator]bool{
	OpEqual: true, OpNotEqual: true, OpGreaterThan: true, OpGreaterEqual: true,
	OpLessThan: true, OpLessEqual: true, OpIn: true, OpNotIn: true,
	OpContains: true, OpStartsWith: true, OpEndsWith: true, OpExists: true,
}

// Validate refuses a filter that could never match as the caller meant: no
// field, or an empty or unknown operator (which would silently match nothing).
func (f MetadataFilter) Validate() error {
	if f.Field == "" {
		return fmt.Errorf("metadata filter: field is required")
	}
	if !validFilterOperators[f.Operator] {
		return fmt.Errorf("metadata filter on %q: unknown or missing operator %q (use eq, ne, gt, gte, lt, lte, in, nin, contains, startswith, endswith or exists)", f.Field, string(f.Operator))
	}
	switch f.Operator {
	case OpIn, OpNotIn:
		switch f.Value.(type) {
		case []any, []string:
		default:
			return fmt.Errorf("metadata filter on %q: operator %q needs an array value, got %T", f.Field, string(f.Operator), f.Value)
		}
	case OpExists:
		if _, isBool := f.Value.(bool); f.Value != nil && !isBool {
			return fmt.Errorf("metadata filter on %q: operator %q takes a boolean (true when omitted), got %T", f.Field, string(f.Operator), f.Value)
		}
	case OpGreaterThan, OpGreaterEqual, OpLessThan, OpLessEqual:
		if n, ok := f.Value.(float64); ok && (math.IsNaN(n) || math.IsInf(n, 0)) {
			return fmt.Errorf("metadata filter on %q: operator %q needs a finite number", f.Field, string(f.Operator))
		}
	}
	return nil
}

// ValidateMetadataFilters validates each filter and names the first bad one.
func ValidateMetadataFilters(filters []MetadataFilter) error {
	for i, f := range filters {
		if err := f.Validate(); err != nil {
			return fmt.Errorf("metadata_filters[%d]: %w", i, err)
		}
	}
	return nil
}

// ParseFilterLogic returns how filters are combined, "and" or "or", in any
// case; "" is "and". Another word is an error: it was taken for "and".
func ParseFilterLogic(logic string) (string, error) {
	switch l := strings.ToLower(strings.TrimSpace(logic)); l {
	case "":
		return "and", nil
	case "and", "or":
		return l, nil
	}
	return "", fmt.Errorf("filter_logic must be and or or, got %q", logic)
}

// UnmarshalJSON rejects keys other than field, operator and value, so a typo
// such as "op" fails loudly instead of leaving the operator empty.
func (f *MetadataFilter) UnmarshalJSON(data []byte) error {
	type plain MetadataFilter
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p plain
	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("metadata filter: %w (keys are field, operator, value)", err)
	}
	*f = MetadataFilter(p)
	return nil
}

// MetadataFilterEngine evaluates filters against metadata.
type MetadataFilterEngine struct {
	Filters []MetadataFilter
	Logic   string // "and" or "or" (default: "and")
	// must are conditions that hold whatever Logic is: the dates of a search whose
	// own filters are combined with "or". With "and" they are among Filters.
	must []MetadataFilter
}

// searchFilters is the engine for the filters and the dates of a search, or nil for a
// search without either.
func searchFilters(opts SearchConfig) *MetadataFilterEngine {
	dates := dateFilters(opts)
	if len(opts.MetadataFilters) == 0 && len(dates) == 0 {
		return nil
	}
	e := &MetadataFilterEngine{Filters: opts.MetadataFilters, Logic: "and"}
	if opts.FilterLogic == "or" && len(opts.MetadataFilters) > 0 {
		e.Logic, e.must = "or", dates
	} else {
		e.Filters = append(slices.Clone(opts.MetadataFilters), dates...)
	}
	return e
}

// NewMetadataFilterEngine creates a new filter engine.
func NewMetadataFilterEngine(filters []MetadataFilter) *MetadataFilterEngine {
	return &MetadataFilterEngine{
		Filters: filters,
		Logic:   "and",
	}
}

// Match evaluates all filters against the given metadata.
func (e *MetadataFilterEngine) Match(metadata map[string]any) bool {
	for _, f := range e.must {
		if !evaluateFilter(f, metadata) {
			return false
		}
	}
	if len(e.Filters) == 0 {
		return true
	}

	for _, f := range e.Filters {
		result := evaluateFilter(f, metadata)
		if e.Logic == "or" {
			if result {
				return true
			}
		} else {
			// "and" logic
			if !result {
				return false
			}
		}
	}

	return e.Logic != "or"
}

// FilterResults filters search results based on metadata filters.
func (e *MetadataFilterEngine) FilterResults(results []SearchResult) []SearchResult {
	if len(e.Filters) == 0 && len(e.must) == 0 {
		return results
	}
	var filtered []SearchResult
	for _, r := range results {
		if e.Match(r.Metadata) {
			filtered = append(filtered, r)
		}
	}
	return filtered
}

// resolveMetadataField resolves metadata value with support for common aliases (type<->kind, source<->file, ext).
//
// ext and extension are derived fields: an empty extension (a stored "" or a
// path without one, such as "Makefile") means the passage has none, so
// "ext exists" is false for it and "ext exists false" keeps it. Other fields
// keep the plain rule: a present key exists, whatever its value.
func resolveMetadataField(field string, metadata map[string]any) (any, bool) {
	if field == "ext" || field == "extension" {
		return resolveExt(metadata)
	}
	if val, ok := metadata[field]; ok {
		return val, true
	}
	switch field {
	case "type":
		if val, ok := metadata["kind"]; ok {
			return val, true
		}
	case "kind":
		if val, ok := metadata["type"]; ok {
			return val, true
		}
	case "source":
		if val, ok := metadata["file"]; ok {
			return val, true
		}
	case "file":
		if val, ok := metadata["source"]; ok {
			return val, true
		}
	}
	return nil, false
}

// resolveExt returns the passage extension: the "ext" or "extension" key, else
// the one derived from the file or source path with chunking.FileExt, the
// definition indexing stores ("1.10" has ".10"; "Makefile" has none). The
// value is lower-cased. An empty extension is absent.
func resolveExt(metadata map[string]any) (any, bool) {
	for _, key := range []string{"ext", "extension"} {
		if val, ok := metadata[key]; ok {
			if str, isStr := val.(string); isStr {
				if str == "" {
					continue
				}
				return strings.ToLower(str), true
			}
			return val, true
		}
	}
	for _, key := range []string{"file", "source"} {
		if pathVal, ok := metadata[key].(string); ok && pathVal != "" {
			if ext := chunking.FileExt(pathVal); ext != "" {
				return ext, true
			}
		}
	}
	return nil, false
}

// lowerExtValue lower-cases the string values of an ext/extension filter, since
// the passage extension itself is lower-cased (see resolveExt). Every surface
// (REST, MCP, CLI, library) evaluates through evaluateFilter, and the SQL
// pre-selection and metadata index do not compile ext, so they agree.
func lowerExtValue(f MetadataFilter) MetadataFilter {
	if f.Field != "ext" && f.Field != "extension" {
		return f
	}
	switch v := f.Value.(type) {
	case string:
		f.Value = strings.ToLower(v)
	case []string:
		out := make([]string, len(v))
		for i, s := range v {
			out[i] = strings.ToLower(s)
		}
		f.Value = out
	case []any:
		out := make([]any, len(v))
		for i, it := range v {
			if s, ok := it.(string); ok {
				it = strings.ToLower(s)
			}
			out[i] = it
		}
		f.Value = out
	}
	return f
}

// existsWanted is the boolean an exists filter asks for. An omitted value
// (nil) means true, as the REST/OpenAPI contract and the CLI say; an explicit
// false means false. Every evaluator (engine, SQL pre-selection, metadata
// index) reads it through here.
func existsWanted(f MetadataFilter) bool {
	if f.Value == nil {
		return true
	}
	want, _ := f.Value.(bool)
	return want
}

// evaluateFilter evaluates a single filter condition.
func evaluateFilter(f MetadataFilter, metadata map[string]any) bool {
	f = lowerExtValue(f)
	value, exists := resolveMetadataField(f.Field, metadata)

	// Handle exists operator.
	if f.Operator == OpExists {
		return exists == existsWanted(f)
	}

	if !exists {
		return false
	}

	switch f.Operator {
	case opInTime:
		return inTime(metadata, f.Value)
	case OpEqual:
		return compareEqual(value, f.Value)
	case OpNotEqual:
		return !compareEqual(value, f.Value)
	case OpGreaterThan:
		return compareOrdered(value, f.Value) > 0
	case OpGreaterEqual:
		return compareOrdered(value, f.Value) >= 0
	case OpLessThan:
		return compareOrdered(value, f.Value) < 0
	case OpLessEqual:
		return compareOrdered(value, f.Value) <= 0
	case OpIn:
		return compareIn(value, f.Value)
	case OpNotIn:
		return !compareIn(value, f.Value)
	case OpContains:
		return strings.Contains(fmt.Sprint(value), fmt.Sprint(f.Value))
	case OpStartsWith:
		return strings.HasPrefix(fmt.Sprint(value), fmt.Sprint(f.Value))
	case OpEndsWith:
		return strings.HasSuffix(fmt.Sprint(value), fmt.Sprint(f.Value))
	default:
		return false
	}
}

// compareEqual compares two values for equality.
func compareEqual(a, b any) bool {
	return fmt.Sprint(a) == fmt.Sprint(b)
}

// compareOrdered compares two values for gt, gte, lt and lte: as numbers when both
// are numbers, else as text, byte by byte. That orders dates written as 2026-12-15,
// which the numbers alone did not: both sides of "2026-12-15 > 2026-01-31" read 2026.
// Returns -1, 0, or 1 (like strcmp).
func compareOrdered(a, b any) int {
	fa, aok := asNumber(a)
	fb, bok := asNumber(b)
	if aok && bok {
		return cmp.Compare(fa, fb)
	}
	return strings.Compare(fmt.Sprint(a), fmt.Sprint(b))
}

// asNumber is v as a number: a number, or text that is one as a whole.
func asNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}

// compareIn checks if value is in the list.
func compareIn(value, list any) bool {
	target := fmt.Sprint(value)
	switch v := list.(type) {
	case []any:
		for _, item := range v {
			if fmt.Sprint(item) == target {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if item == target {
				return true
			}
		}
	}
	return false
}

// WithMetadataFilter adds metadata filtering to search.
func WithMetadataFilter(filters ...MetadataFilter) SearchOption {
	return func(c *SearchConfig) {
		c.MetadataFilters = filters
	}
}

// WithFilterLogic sets the filter logic ("and" or "or").
func WithFilterLogic(logic string) SearchOption {
	return func(c *SearchConfig) {
		c.FilterLogic = logic
	}
}
