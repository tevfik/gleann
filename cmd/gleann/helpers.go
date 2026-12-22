package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/internal/pathpolicy"
)

// PluginDoc holds a plugin result for deferred graph indexing.
type PluginDoc = indexing.PluginDoc

// formatSize formats a byte count as a human-readable string.
func formatSize(bytes int64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case bytes >= GB:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(GB))
	case bytes >= MB:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(MB))
	case bytes >= KB:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(KB))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// resolveInstalledGleannBin returns a persistent, reliable binary path for gleann,
// explicitly avoiding ephemeral extraction paths like ~/.gleann/runtime or /tmp.
func resolveInstalledGleannBin() string {
	home, _ := os.UserHomeDir()
	if _, err := os.Stat("/usr/local/bin/gleann"); err == nil {
		return "/usr/local/bin/gleann"
	} else if home != "" {
		userBin := filepath.Join(home, ".local", "bin", "gleann")
		if _, err := os.Stat(userBin); err == nil {
			return userBin
		}
	}

	if pathBin, err := exec.LookPath("gleann"); err == nil {
		return pathBin
	}

	if exe, err := os.Executable(); err == nil && !isEphemeralPath(exe) {
		return exe
	}

	return "gleann"
}

// isEphemeralPath reports whether path is in gleann's own extraction directory
// or in a temporary directory, so it may be gone after a restart. Only the
// directories themselves count: "tmp" elsewhere in a path means nothing.
func isEphemeralPath(path string) bool {
	if strings.Contains(filepath.ToSlash(path), ".gleann/runtime") {
		return true
	}
	if !filepath.IsAbs(path) {
		return false
	}
	path = filepath.Clean(path)
	for _, dir := range []string{os.TempDir(), "/tmp", "/var/tmp", "/private/tmp"} {
		if pathpolicy.Within(filepath.Clean(dir), path) {
			return true
		}
	}
	return false
}

// isStaleBinPath reports whether a registered command must be replaced: it is
// ephemeral, or an absolute path to a file that no longer exists.
func isStaleBinPath(path string) bool {
	if isEphemeralPath(path) {
		return true
	}
	if !filepath.IsAbs(path) {
		return false
	}
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}
