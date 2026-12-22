package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func isSymlink(path string) (bool, string, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, "", nil
		}
		return false, "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(path)
		return true, target, err
	}
	return false, "", nil
}

// appendOrCreateFile appends content to a file, creating it if absent.
// It avoids duplicate sections by checking for the sentinel. Status lines
// (including the symlink-skip warning) go to stdout, as `gleann install`
// and friends have always printed them.
func appendOrCreateFile(path, content, sentinel string) error {
	return appendOrCreateFileTo(os.Stdout, os.Stdout, path, content, sentinel)
}

// appendOrCreateFileTo is appendOrCreateFile with explicit status sinks:
// info receives the informational "already configured" notice, warn the
// symlink-skip warning. Callers running under --quiet pass io.Discard for
// info and os.Stderr for warn, so the warning survives on stderr while
// informational stdout stays empty.
func appendOrCreateFileTo(info, warn io.Writer, path, content, sentinel string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Fprintf(warn, "  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	existing, err := os.ReadFile(path)
	if err == nil && strings.Contains(string(existing), sentinel) {
		fmt.Fprintf(info, "  (already configured in %s)\n", filepath.Base(path))
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(content)
	return err
}

// removeSection removes the gleann section from a file identified by start/end sentinels.
func removeSection(path, startSentinel, endSentinel string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil // file doesn't exist — nothing to do
	}
	s := string(data)
	start := strings.Index(s, startSentinel)
	if start < 0 {
		return nil // not present
	}
	end := strings.Index(s[start:], endSentinel)
	if end < 0 {
		// Remove from start to end of file.
		s = s[:start]
	} else {
		s = s[:start] + s[start+end+len(endSentinel):]
	}
	return writeAfterSectionRemoval(path, s)
}

// readJSONObject reads the JSON object in path. A missing file, or one that
// holds only null, gives an empty object. Numbers keep their written form. Any
// other content (invalid JSON, comments, an array) is an error, so callers
// never rewrite a file they could not read completely.
func readJSONObject(path string) ([]byte, map[string]interface{}, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, map[string]interface{}{}, nil
		}
		return nil, nil, err
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(data, &obj); err != nil {
		return nil, nil, fmt.Errorf("invalid JSON in %s (left unchanged): %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	obj = nil
	if err := dec.Decode(&obj); err != nil {
		return nil, nil, fmt.Errorf("invalid JSON in %s (left unchanged): %w", path, err)
	}
	if obj == nil {
		obj = map[string]interface{}{}
	}
	return data, obj, nil
}

// jsonChildObject returns the object under key, or a new one when the key is
// absent or null. A value of another type belongs to the user and is an error.
func jsonChildObject(path string, obj map[string]interface{}, key string) (map[string]interface{}, error) {
	switch v := obj[key].(type) {
	case nil:
		return map[string]interface{}{}, nil
	case map[string]interface{}:
		return v, nil
	default:
		return nil, fmt.Errorf("%q in %s is not a JSON object (left unchanged)", key, path)
	}
}

// writeJSONObject writes obj to path in the key order of original.
func writeJSONObject(path string, original []byte, obj map[string]interface{}) error {
	out, err := marshalKeepingOrder(original, obj)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

// writeJSONOrRemove writes obj to path, or deletes the file when gleann's
// entry was all it held. A symlink (reached only with --follow-symlink) is
// never deleted.
func writeJSONOrRemove(path string, original []byte, obj map[string]interface{}) error {
	if sym, _, _ := isSymlink(path); len(obj) == 0 && !sym {
		return os.Remove(path)
	}
	return writeJSONObject(path, original, obj)
}

// gleannMCPServersJSON is the MCP config file of the editors that use the
// common "mcpServers" layout.
const gleannMCPServersJSON = `{
  "mcpServers": {
    "gleann": {
      "command": "gleann",
      "args": ["mcp"]
    }
  }
}
`

// addMCPServer registers gleann under "mcpServers" in path. Other servers and
// unknown keys are kept, and so is a gleann entry that is already there.
func addMCPServer(path string) error {
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	data, root, err := readJSONObject(path)
	if err != nil {
		return err
	}
	if data == nil {
		return os.WriteFile(path, []byte(gleannMCPServersJSON), 0o644)
	}
	servers, err := jsonChildObject(path, root, "mcpServers")
	if err != nil {
		return err
	}
	if _, exists := servers["gleann"]; exists {
		fmt.Printf("  (gleann already registered in %s)\n", filepath.Base(path))
		return nil
	}
	servers["gleann"] = map[string]interface{}{"command": "gleann", "args": []interface{}{"mcp"}}
	root["mcpServers"] = servers
	return writeJSONObject(path, data, root)
}

// removeMCPServerFromJSON removes only serverName from the top-level mapKey
// object in path, deleting the file only if no other servers or top-level keys
// remain. User-owned entries and their order are preserved.
func removeMCPServerFromJSON(path, mapKey, serverName string) {
	if skipSymlink(os.Stdout, path) {
		return
	}
	data, root, err := readJSONObject(path)
	if err != nil {
		return
	}
	servers, ok := root[mapKey].(map[string]interface{})
	if !ok {
		return
	}
	if _, exists := servers[serverName]; !exists {
		return
	}
	delete(servers, serverName)
	if len(servers) == 0 {
		delete(root, mapKey)
	}
	_ = writeJSONOrRemove(path, data, root)
}

// writeFileUnlessSymlink writes a file gleann owns completely, creating its
// directory. A symlink is left alone unless --follow-symlink is given.
func writeFileUnlessSymlink(path string, content []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	return os.WriteFile(path, content, 0o644)
}

// removeFileUnlessSymlink deletes a file gleann owns completely, with the same
// symlink rule. A missing file is not an error.
func removeFileUnlessSymlink(path string) error {
	if skipSymlink(os.Stdout, path) {
		return nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
