package main

import (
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

// removeMCPServerFromJSON removes only serverName from the top-level mapKey
// object in path, deleting the file only if no other servers or top-level keys
// remain. User-owned entries are preserved.
func removeMCPServerFromJSON(path, mapKey, serverName string) {
	if sym, target, _ := isSymlink(path); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return
	}
	rawMap, ok := root[mapKey]
	if !ok {
		return
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(rawMap, &servers); err != nil {
		return
	}
	if _, exists := servers[serverName]; !exists {
		return
	}
	delete(servers, serverName)
	if len(servers) == 0 {
		delete(root, mapKey)
	} else {
		b, err := json.Marshal(servers)
		if err != nil {
			return
		}
		root[mapKey] = b
	}
	if len(root) == 0 {
		_ = os.Remove(path)
		return
	}
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(path, append(out, '\n'), 0o644)
}

// writeJSONIfAbsent writes content to path only if the file does not already exist.
func writeJSONIfAbsent(path, content string) error {
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("  (already exists: %s)\n", filepath.Base(path))
		return nil
	}
	return os.WriteFile(path, []byte(content), 0o644)
}
