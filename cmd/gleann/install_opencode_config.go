package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func patchOpenCodeJSON(path string) error {
	return patchOpenCodeJSONWithMode(path, true)
}

func patchOpenCodeJSONWithMode(path string, defaultCodemodeFalse bool) error {
	if mcpURLFlag != "" {
		return patchOpenCodeRemoteMCPServer(path, "gleann", mcpURLFlag, defaultCodemodeFalse)
	}
	return patchOpenCodeMCPServer(path, "gleann", resolveInstalledGleannBin(), []string{"mcp", "--clean-names"}, defaultCodemodeFalse)
}

func patchOpenCodeRemoteMCPServer(path, serverName, mcpURL string, defaultCodemodeFalse bool) error {
	if serverName == "" {
		serverName = "gleann"
	}
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}
	var config map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("invalid JSON in %s: %w", path, err)
		}
		if config == nil { // the file holds only null
			config = make(map[string]interface{})
		}
	} else {
		config = map[string]interface{}{
			"$schema": "https://opencode.ai/config.json",
		}
	}
	mcpSection, _ := config["mcp"].(map[string]interface{})
	if mcpSection == nil {
		mcpSection = make(map[string]interface{})
	}
	servers, _ := mcpSection["servers"].(map[string]interface{})
	if servers == nil {
		servers = make(map[string]interface{})
	}
	moveLegacyMCPEntry(mcpSection, servers, serverName)

	entry := map[string]interface{}{
		"type": "remote",
		"url":  mcpURL,
	}
	if prev, ok := servers[serverName].(map[string]interface{}); ok {
		if headers, ok := prev["headers"]; ok {
			entry["headers"] = headers
		}
		if cm, ok := prev["codemode"]; ok {
			entry["codemode"] = cm
		}
	}
	if defaultCodemodeFalse {
		if _, hasCM := entry["codemode"]; !hasCM {
			entry["codemode"] = false
		}
	}
	hasAuth := false
	if hdrs, ok := entry["headers"].(map[string]interface{}); ok {
		for k := range hdrs {
			if strings.EqualFold(k, "Authorization") {
				hasAuth = true
				break
			}
		}
	}
	if !hasAuth {
		fmt.Printf("  Tip: if the remote server requires auth, add \"headers\": {\"Authorization\": \"Bearer <token>\"} (token from: gleann token show)\n")
	}
	servers[serverName] = entry
	mcpSection["servers"] = servers
	config["mcp"] = mcpSection

	out, err := marshalKeepingOrder(data, config)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

func patchOpenCodeMCPServer(path, serverName, binPath string, args []string, defaultCodemodeFalse bool) error {
	if serverName == "" {
		serverName = "gleann"
	}
	if binPath == "" {
		binPath = resolveInstalledGleannBin()
	}
	if len(args) == 0 {
		args = []string{"mcp", "--clean-names"}
	}
	sym, target, _ := isSymlink(path)
	if sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", path, target)
		return nil
	}

	// Read or initialise config.
	var config map[string]interface{}
	data, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(data, &config); err != nil {
			return fmt.Errorf("invalid JSON in %s: %w", path, err)
		}
		if config == nil { // the file holds only null
			config = make(map[string]interface{})
		}
	} else {
		// New file — start with $schema
		config = map[string]interface{}{
			"$schema": "https://opencode.ai/config.json",
		}
	}

	// changed records edits that must be saved even when the entry itself is
	// already right.
	changed := false

	// Clean up any legacy gleann entry under "plugins" from old installs.
	if serverName == "gleann" {
		if plugins, ok := config["plugins"].(map[string]interface{}); ok {
			_, changed = plugins["gleann"]
			delete(plugins, "gleann")
			if len(plugins) == 0 {
				delete(config, "plugins")
			} else {
				config["plugins"] = plugins
			}
		}
	}

	// Ensure mcp key exists.
	mcpSection, _ := config["mcp"].(map[string]interface{})
	if mcpSection == nil {
		mcpSection = make(map[string]interface{})
	}

	// In OpenCode V2, servers are defined under mcp.servers.<name>.
	servers, _ := mcpSection["servers"].(map[string]interface{})
	if servers == nil {
		servers = make(map[string]interface{})
	}
	if moveLegacyMCPEntry(mcpSection, servers, serverName) {
		changed = true
	}

	// Check if already registered.
	if existing, exists := servers[serverName]; exists {
		// Switching back from remote (--mcp-url) to local stdio must replace the
		// entry cleanly rather than appending "command" onto a remote object.
		if exMap, ok := existing.(map[string]interface{}); ok && exMap["type"] == "remote" {
			cmdSlice := make([]interface{}, 0, 1+len(args))
			cmdSlice = append(cmdSlice, binPath)
			for _, a := range args {
				cmdSlice = append(cmdSlice, a)
			}
			entry := map[string]interface{}{
				"type":    "local",
				"command": cmdSlice,
			}
			if cm, ok := exMap["codemode"]; ok {
				entry["codemode"] = cm
			} else if defaultCodemodeFalse {
				entry["codemode"] = false
			}
			servers[serverName] = entry
			mcpSection["servers"] = servers
			config["mcp"] = mcpSection
			out, err := marshalKeepingOrder(data, config)
			if err != nil {
				return err
			}
			return os.WriteFile(path, append(out, '\n'), 0o644)
		}
		// Ensure --clean-names is in command args, and heal any stale ephemeral runtime paths.
		if exMap, ok := existing.(map[string]interface{}); ok {
			cmdList, _ := exMap["command"].([]interface{})
			hasClean := false
			updatedCmd := changed
			if len(cmdList) == 0 { // nothing to run: register the default command
				cmdList = append(cmdList, binPath)
				for _, a := range args {
					cmdList = append(cmdList, a)
				}
				updatedCmd = true
			}
			for i, arg := range cmdList {
				if str, ok := arg.(string); ok && i == 0 {
					if isStaleBinPath(str) && str != binPath {
						cmdList[0] = binPath
						updatedCmd = true
					}
				}
				if arg == "--clean-names" {
					hasClean = true
				}
			}
			if !hasClean {
				cmdList = append(cmdList, "--clean-names")
				updatedCmd = true
			}
			// OpenCode V2 MCP servers connect automatically and use "disabled" rather than "enabled".
			if enabled, hasEnabled := exMap["enabled"]; hasEnabled {
				if enabled == false { // keep a server the user switched off
					exMap["disabled"] = true
				}
				delete(exMap, "enabled")
				updatedCmd = true
			}
			// Default project installs to direct native tools (codemode: false) for
			// higher tool adoption and lower latency, while preserving any explicit user setting.
			if defaultCodemodeFalse {
				if _, hasCodemode := exMap["codemode"]; !hasCodemode {
					exMap["codemode"] = false
					updatedCmd = true
				}
			}
			if updatedCmd {
				exMap["command"] = cmdList
				servers[serverName] = exMap
				mcpSection["servers"] = servers
				config["mcp"] = mcpSection
				out, err := marshalKeepingOrder(data, config)
				if err != nil {
					return err
				}
				if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
					return err
				}
			}
		}
		mcpSection["servers"] = servers
		config["mcp"] = mcpSection
		fmt.Printf("  (gleann mcp already in %s)\n", filepath.Base(path))
		return nil
	}

	cmdSlice := make([]interface{}, 0, 1+len(args))
	cmdSlice = append(cmdSlice, binPath)
	for _, a := range args {
		cmdSlice = append(cmdSlice, a)
	}
	entry := map[string]interface{}{
		"type":    "local",
		"command": cmdSlice,
	}
	if defaultCodemodeFalse {
		entry["codemode"] = false
	}
	servers[serverName] = entry
	mcpSection["servers"] = servers
	config["mcp"] = mcpSection

	out, err := marshalKeepingOrder(data, config)
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(out, '\n'), 0o644)
}

// moveLegacyMCPEntry moves an OpenCode V1 entry (mcp.<name>) with all its keys
// to the V2 place (mcp.servers.<name>), where an existing entry wins. It
// reports whether there was one.
func moveLegacyMCPEntry(mcpSection, servers map[string]interface{}, name string) bool {
	legacy, ok := mcpSection[name]
	if !ok {
		return false
	}
	delete(mcpSection, name)
	if entry, isMap := legacy.(map[string]interface{}); isMap && servers[name] == nil {
		servers[name] = entry
	}
	return true
}

func removeOpenCodeMCPEntry(ocConfigPath string) {
	if sym, target, _ := isSymlink(ocConfigPath); sym && !followSymlinkFlag {
		fmt.Printf("  ⚠ Skipped %s (points to symlink %s; use --follow-symlink to modify)\n", ocConfigPath, target)
		return
	}
	data, err := os.ReadFile(ocConfigPath)
	if err != nil {
		return
	}
	var config map[string]interface{}
	if json.Unmarshal(data, &config) != nil {
		return
	}
	mcpSection, ok := config["mcp"].(map[string]interface{})
	if !ok {
		return
	}
	delete(mcpSection, "gleann")
	if servers, ok := mcpSection["servers"].(map[string]interface{}); ok {
		delete(servers, "gleann")
		if len(servers) == 0 {
			delete(mcpSection, "servers")
		}
	}
	if len(mcpSection) == 0 {
		delete(config, "mcp")
	} else {
		config["mcp"] = mcpSection
	}
	if out, err := marshalKeepingOrder(data, config); err == nil {
		_ = os.WriteFile(ocConfigPath, append(out, '\n'), 0o644)
	}
}
