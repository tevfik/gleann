package gleann

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// PluginTool is an external program a plugin needs, as its `deps --json`
// reports it: ffmpeg for the sound plugin, poppler for the docs plugin.
type PluginTool struct {
	Name      string   `json:"name"`
	OK        bool     `json:"ok"`
	NeededFor string   `json:"needed_for"`
	Install   []string `json:"install"` // command that installs it; empty: unknown here
}

// Hint is the command to run, or what to do when it is not known.
func (t PluginTool) Hint() string {
	if len(t.Install) == 0 {
		return "install " + t.Name + " with your package manager"
	}
	return strings.Join(t.Install, " ")
}

// MissingPluginTools asks a plugin binary which external programs it lacks.
// Plugins without the `deps` command report nothing.
func MissingPluginTools(binary string) []PluginTool {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "deps", "--json")
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output() // exits with 1 when a program is missing
	var rep struct {
		Tools []PluginTool `json:"tools"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &rep) != nil {
		return nil
	}
	var missing []PluginTool
	for _, t := range rep.Tools {
		if !t.OK && t.Name != "" {
			missing = append(missing, t)
		}
	}
	return missing
}

// PluginBinary returns the program a registered plugin runs, or "" when it is
// not registered, is only a URL, or is run by an interpreter.
func PluginBinary(reg *PluginRegistry, name string) string {
	if reg == nil {
		return ""
	}
	for _, p := range reg.Plugins {
		if p.Name == name && len(p.Command) > 0 && strings.HasPrefix(filepath.Base(p.Command[0]), name) {
			return p.Command[0]
		}
	}
	return ""
}

// setupFailure describes a failed setup command by its last line of output,
// which names the cause; the exit status alone does not.
func setupFailure(err error, out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return err.Error()
	}
	if r := []rune(last); len(r) > 200 {
		last = string(r[:200]) + "…"
	}
	return fmt.Sprintf("%v: %s", err, last)
}
