package mcp

import (
	"os"
	"slices"
	"strings"
)

// coreProfileTools is the tool set of the default "core" profile, in the order
// documentation and agent templates list it. isToolEnabled must agree with it;
// TestMCP_DefaultProfileToolsMatchServer fails when they drift apart.
var coreProfileTools = []string{
	"gleann_search",
	"gleann_read",
	"gleann_doc_info",
	"gleann_def",
	"gleann_graph_neighbors",
	"gleann_impact",
	"gleann_sync",
	"memory_remember",
	"memory_failure_add",
	"memory_context",
	"memory_search",
	"memory_forget",
}

// DefaultProfileTools returns the names of the tools an agent sees from
// `gleann mcp` with the default profile. The graph tools are always part of
// it: every index can hold a code graph (RFC 004).
func DefaultProfileTools() []string {
	return append([]string(nil), coreProfileTools...)
}

// isToolEnabled checks whether a tool belongs to the active tools profile.
func (s *Server) isToolEnabled(name string) bool {
	return toolEnabledForProfile(s.toolsProfile, name)
}

// effectiveToolsProfile resolves the configured tools profile, falling back to
// GLEANN_TOOLS and then to "core". It runs before the SDK server (and therefore
// the initialize instructions) is built.
func effectiveToolsProfile(profile string) string {
	if p := strings.TrimSpace(profile); p != "" {
		return p
	}
	if env := strings.TrimSpace(os.Getenv("GLEANN_TOOLS")); env != "" {
		return env
	}
	return "core"
}

// unknownProfileTools lists the entries of a custom tool list that name no
// tool, so a misspelled one is not simply absent.
func unknownProfileTools(profile string) []string {
	profile = strings.ToLower(strings.TrimSpace(profile))
	if slices.Contains([]string{"", "core", "full", "all"}, profile) {
		return nil
	}
	var unknown []string
	for _, p := range strings.Split(profile, ",") {
		p = strings.TrimSpace(p)
		if p != "" && !slices.ContainsFunc(allToolNames(), func(name string) bool { return toolEnabledForProfile(p, name) }) {
			unknown = append(unknown, p)
		}
	}
	return unknown
}

// toolEnabledForProfile reports whether name is registered for profile. An
// empty profile means the default "core" set.
func toolEnabledForProfile(profile, name string) bool {
	profile = strings.TrimSpace(strings.ToLower(profile))
	if profile == "full" || profile == "all" {
		return true
	}
	if profile == "" || profile == "core" {
		switch name {
		case "gleann_search", "gleann_read", "gleann_def", "gleann_graph_neighbors", "gleann_impact",
			"memory_remember", "memory_failure_add", "memory_context", "memory_search", "memory_forget", "gleann_sync",
			"gleann_doc_info":
			return true
		default:
			return false
		}
	}
	// Custom comma-separated list of tool names
	parts := strings.Split(profile, ",")
	clean := strings.TrimPrefix(name, "gleann_")
	clean = strings.TrimPrefix(clean, "memory_")
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == name || p == clean || p == "gleann_"+p || p == "memory_"+p {
			return true
		}
		// Aliases
		if p == "symbol" && (name == "gleann_graph_neighbors" || name == "gleann_navigate_symbol") {
			return true
		}
		if p == "recall" && (name == "memory_context" || name == "memory_search") {
			return true
		}
	}
	return false
}
