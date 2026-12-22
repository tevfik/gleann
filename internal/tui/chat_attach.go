package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// handleAttachCommand adds a file or directory to the session context.
func (m *ChatModel) handleAttachCommand(args string) string {
	if args == "" || args == "--list" {
		if len(m.attachedFiles) == 0 {
			return "No files attached.\n\n" +
				"**Usage:** `/attach <file-or-dir>` — add to session context\n" +
				"`/attach --list` — list attached files\n" +
				"`/attach --clear` — remove all\n" +
				"`/detach <path>` — remove one"
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("📎 Attached files (%d):\n", len(m.attachedFiles)))
		for _, f := range m.attachedFiles {
			sb.WriteString(fmt.Sprintf("  • %s\n", f))
		}
		return sb.String()
	}

	if args == "--clear" {
		count := len(m.attachedFiles)
		m.attachedFiles = nil
		return fmt.Sprintf("🗑 Cleared %d attached file(s).", count)
	}

	absPath := args
	if !filepath.IsAbs(args) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, args)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Path not found: %s", err)
	}

	// Check for duplicates.
	for _, f := range m.attachedFiles {
		if f == absPath {
			return fmt.Sprintf("⚠ Already attached: %s", absPath)
		}
	}

	m.attachedFiles = append(m.attachedFiles, absPath)

	if info.IsDir() {
		// Count files in directory.
		count := 0
		_ = filepath.Walk(absPath, func(_ string, fi os.FileInfo, _ error) error {
			if fi != nil && !fi.IsDir() {
				count++
			}
			return nil
		})
		return fmt.Sprintf("📎 Attached directory `%s` (%d files). Content will be included as context.", filepath.Base(absPath), count)
	}

	return fmt.Sprintf("📎 Attached `%s` (%d KB). Content will be included as context.",
		filepath.Base(absPath), info.Size()/1024)
}

// handleDetachCommand removes a file from the session context.
func (m *ChatModel) handleDetachCommand(path string) string {
	if path == "" {
		return "Usage: /detach <path>"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	for i, f := range m.attachedFiles {
		if f == absPath || filepath.Base(f) == path {
			m.attachedFiles = append(m.attachedFiles[:i], m.attachedFiles[i+1:]...)
			return fmt.Sprintf("🗑 Detached: %s", filepath.Base(f))
		}
	}
	return fmt.Sprintf("⚠ Not found in attached files: %s", path)
}

// attachedFilesContext renders attached files/dirs (≤512KB each) as prompt context.
func attachedFilesContext(attachedFiles []string) string {
	if len(attachedFiles) == 0 {
		return ""
	}
	var extraCtx strings.Builder
	extraCtx.WriteString("\n\n--- Attached Files Context ---\n")
	for _, f := range attachedFiles {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		if info.IsDir() {
			_ = filepath.Walk(f, func(path string, fi os.FileInfo, _ error) error {
				if fi == nil || fi.IsDir() || fi.Size() > 512*1024 {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return nil
				}
				rel, _ := filepath.Rel(f, path)
				extraCtx.WriteString(fmt.Sprintf("\n=== %s ===\n%s\n", rel, string(data)))
				return nil
			})
		} else if info.Size() <= 512*1024 {
			data, err := os.ReadFile(f)
			if err == nil {
				extraCtx.WriteString(fmt.Sprintf("\n=== %s ===\n%s\n", filepath.Base(f), string(data)))
			}
		}
	}
	return extraCtx.String()
}
