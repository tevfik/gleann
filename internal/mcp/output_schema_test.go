package mcp

import (
	"encoding/json"
	"testing"
)

// The output schemas are a contract with clients that may cache them and
// validate results: they must allow new fields, and must not call a value
// nullable that gleann never sends as null.
func TestOutputSchemasDescribePayloads(t *testing.T) {
	srv := parityTestServer(t)
	nullable := map[string]bool{"gleann_passages.passages.vec_slot": true}
	seen := 0
	var walk func(path string, node map[string]any)
	walk = func(path string, node map[string]any) {
		if node["additionalProperties"] == false {
			t.Errorf("%s: additionalProperties is false", path)
		}
		if _, union := node["type"].([]any); union != nullable[path] {
			t.Errorf("%s: type = %v", path, node["type"])
		}
		if items, ok := node["items"].(map[string]any); ok {
			walk(path, items)
		}
		props, _ := node["properties"].(map[string]any)
		for name, p := range props {
			walk(path+"."+name, p.(map[string]any))
		}
	}
	for name, st := range srv.mcpServer.ListTools() {
		raw, err := json.Marshal(st.Tool)
		if err != nil {
			t.Fatal(err)
		}
		var tool struct {
			OutputSchema map[string]any `json:"outputSchema"`
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			t.Fatal(err)
		}
		if tool.OutputSchema == nil {
			continue
		}
		seen++
		walk(name, tool.OutputSchema)
		if name == "gleann_list" {
			idx := tool.OutputSchema["properties"].(map[string]any)["indexes"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
			if f := idx["created_at"].(map[string]any)["format"]; f != "date-time" {
				t.Errorf("created_at format = %v, want date-time", f)
			}
		}
	}
	if seen != 8 {
		t.Errorf("tools with an output schema = %d, want 8", seen)
	}
}
