package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestMCPUsageStatesCoreToolCount pins the help text to the real core profile:
// toolEnabledForProfile registers 12 essentials, and docs/mcp.md says 12.
func TestMCPUsageStatesCoreToolCount(t *testing.T) {
	src, err := os.ReadFile("cmd_mcp.go")
	if err != nil {
		t.Fatalf("read cmd_mcp.go: %v", err)
	}
	if !strings.Contains(string(src), "core (default, 12 essential tools)") {
		t.Errorf("--tools flag help does not state the 12-tool core count")
	}
	if strings.Contains(string(src), "~9") {
		t.Errorf("--tools flag help still contains the stale ~9 count")
	}

	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	printMCPUsage()
	if err := w.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}
	os.Stdout = old
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read usage: %v", err)
	}
	_ = r.Close()

	usage := string(out)
	if !strings.Contains(usage, "core (default, 12 tools)") {
		t.Errorf("usage text does not state the 12-tool core count:\n%s", usage)
	}
	if strings.Contains(usage, "~9") {
		t.Errorf("usage text still contains the stale ~9 count:\n%s", usage)
	}
}

func TestMergeMCPServerConfig_NewFile(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "sub", "mcp.json")

	err := MergeMCPServerConfig(cfgPath, "gleann", "/usr/local/bin/gleann", []string{"mcp"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read written file: %v", err)
	}

	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	servers, ok := root["mcpServers"].(map[string]any)
	if !ok {
		t.Fatalf("missing or invalid mcpServers map")
	}

	server, ok := servers["gleann"].(map[string]any)
	if !ok {
		t.Fatalf("missing gleann entry")
	}

	if server["command"] != "/usr/local/bin/gleann" {
		t.Errorf("expected /usr/local/bin/gleann, got %v", server["command"])
	}
}

func TestMergeMCPServerConfig_ExistingFile(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "mcp.json")

	initial := `{
  "customSetting": true,
  "mcpServers": {
    "other-server": {
      "command": "node",
      "args": ["server.js"]
    }
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	err := MergeMCPServerConfig(cfgPath, "gleann", "gleann", []string{"mcp"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read written file: %v", err)
	}

	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}

	if root["customSetting"] != true {
		t.Errorf("customSetting was overwritten or lost")
	}

	servers := root["mcpServers"].(map[string]any)
	if servers["other-server"] == nil {
		t.Errorf("other-server was removed")
	}
	if servers["gleann"] == nil {
		t.Errorf("gleann was not added")
	}
}

func TestMergeMCPServerConfig_CorruptedFileBackup(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "corrupted.json")

	badData := "not a valid json {{"
	if err := os.WriteFile(cfgPath, []byte(badData), 0o644); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	err := MergeMCPServerConfig(cfgPath, "gleann", "gleann", []string{"mcp"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Verify backup was created
	bakData, err := os.ReadFile(cfgPath + ".bak")
	if err != nil || string(bakData) != badData {
		t.Errorf("expected backup file with original corrupt data")
	}

	// Verify new file is valid json with gleann
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("failed to read file: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatalf("expected valid JSON after recovery: %v", err)
	}
	if root["mcpServers"] == nil {
		t.Errorf("expected mcpServers to be initialized")
	}
}

// VS Code reads "servers" with a "type" in .vscode/mcp.json; older versions of
// gleann wrote "mcpServers" there.
func TestMCPInstallVSCode_MigratesOldEntryAndKeepsUserKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".vscode", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	install := func(in string) (map[string]any, error) {
		t.Helper()
		if err := os.WriteFile(path, []byte(in), 0o644); err != nil {
			t.Fatal(err)
		}
		err := mergeVSCodeMCPConfig(path, "gleann", "/bin/gleann", []string{"mcp"})
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if err != nil && string(b) != in {
			t.Errorf("a refused file was changed: %s", b)
		}
		root := map[string]any{}
		_ = json.Unmarshal(b, &root)
		return root, err
	}
	want := func(in, out string) {
		t.Helper()
		got, err := install(in)
		if err != nil {
			t.Errorf("install into %s: %v", in, err)
			return
		}
		var exp map[string]any
		if err := json.Unmarshal([]byte(out), &exp); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, exp) {
			t.Errorf("install into %s\n got %v\nwant %v", in, got, exp)
		}
	}
	entry := `"gleann":{"type":"stdio","command":"/bin/gleann","args":["mcp"]}`
	want(``, `{"servers":{`+entry+`}}`)
	want(`{"mcpServers":{"gleann":{"command":"/old","args":["mcp"],"env":{"GLEANN_TAGS":"work"}}}}`,
		`{"servers":{"gleann":{"type":"stdio","command":"/bin/gleann","args":["mcp"],"env":{"GLEANN_TAGS":"work"}}}}`)
	want(`{"inputs":[{"id":"k"}],"servers":{"x":{"type":"http","url":"https://x.example"}},"mcpServers":{"mine":{"command":"m"},"gleann":{"command":"/old"}}}`,
		`{"inputs":[{"id":"k"}],"servers":{"x":{"type":"http","url":"https://x.example"},`+entry+`},"mcpServers":{"mine":{"command":"m"}}}`)
	want(`{"servers":{"gleann":{"type":"http","url":"http://127.0.0.1:8081/mcp","headers":{"a":"b"}}}}`, `{"servers":{`+entry+`}}`)

	// Comments and other shapes cannot be kept, so the file is left alone.
	for _, in := range []string{"{\n// mine\n\"servers\":{}}", `{"servers":[]}`, `[]`} {
		if _, err := install(in); err == nil {
			t.Errorf("install into %q succeeded", in)
		}
	}
}
