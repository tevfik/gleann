// Package testenv holds the process-wide environment pins that every test
// binary applies from its TestMain, so no test can reach a real service by
// accident.
package testenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DeadOllamaHost is an address nothing listens on (port 1). Tests that need an
// Ollama use an httptest fake and set OLLAMA_HOST themselves.
const DeadOllamaHost = "http://127.0.0.1:1"

// PinOllamaHost sets OLLAMA_HOST to DeadOllamaHost unless it is already set to
// something other than the default Ollama port. Without it a test that
// resolves the Ollama host falls through to localhost:11434, which on a
// developer machine is a real Ollama that may start downloading models.
func PinOllamaHost() {
	if h := os.Getenv("OLLAMA_HOST"); h != "" && !UsesDefaultOllamaPort(h) {
		return
	}
	_ = os.Setenv("OLLAMA_HOST", DeadOllamaHost)
}

// UsesDefaultOllamaPort reports whether host names Ollama's default port 11434
// or no port at all (which Ollama's client resolves to 11434).
func UsesDefaultOllamaPort(host string) bool {
	h := strings.TrimRight(strings.TrimSpace(host), "/")
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if strings.HasSuffix(h, ":11434") {
		return true
	}
	// No port: a bare name, or a bracketed or bare IPv6 address.
	if strings.HasPrefix(h, "[") {
		return strings.HasSuffix(h, "]")
	}
	return !strings.Contains(h, ":") || strings.Count(h, ":") > 1
}

// TB is the part of testing.TB the guard needs.
type TB interface {
	Helper()
	Errorf(format string, args ...any)
}

// AssertPinned fails when a test starts with OLLAMA_HOST unset or pointing at
// the default Ollama port: such a test would reach a real Ollama on a
// developer machine. Each package calls it from one guard test.
func AssertPinned(t TB) {
	t.Helper()
	if h := os.Getenv("OLLAMA_HOST"); h == "" || UsesDefaultOllamaPort(h) {
		t.Errorf("OLLAMA_HOST is %q: TestMain must pin it with testenv.PinOllamaHost so tests never default to localhost:11434", h)
	}
}

// PinGoEnv exports GOMODCACHE, GOCACHE and GOPATH as the real toolchain
// resolves them. Call it from TestMain BEFORE HOME/USERPROFILE are pointed at
// a throw-away directory: Go derives all three from the profile directory, so
// a test that runs `go build` or `go list` in a subprocess would otherwise
// start from an empty module and build cache, re-downloading every module
// (flaky on CI, slow everywhere).
//
// Sharing these caches does not weaken the isolation of gleann data: they hold
// only downloaded modules and compiled objects, never ~/.gleann or ~/.config.
// GOENV is left alone on purpose so a developer's go env file is not read from
// the temp HOME. A variable the environment already sets is kept as is. When
// go is not on PATH or `go env` fails, nothing is exported and tests go on.
func PinGoEnv() {
	if _, err := exec.LookPath("go"); err != nil {
		return
	}
	names := []string{"GOMODCACHE", "GOCACHE", "GOPATH"}
	out, err := exec.Command("go", append([]string{"env"}, names...)...).Output()
	if err != nil {
		return
	}
	vals := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(vals) != len(names) {
		return
	}
	for i, n := range names {
		if os.Getenv(n) != "" {
			continue
		}
		if v := strings.TrimSpace(vals[i]); v != "" && v != "off" {
			_ = os.Setenv(n, v)
		}
	}
}

// AssertGoEnvPinned fails when go is available but GOMODCACHE is unset or lives
// under the (temporary) HOME the test process runs with, which would make
// subprocess `go build` start from an empty cache. Each package that swaps HOME
// calls it from one guard test.
func AssertGoEnvPinned(t TB) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		return
	}
	if err := exec.Command("go", "env", "GOMODCACHE").Run(); err != nil {
		return
	}
	mc := os.Getenv("GOMODCACHE")
	if mc == "" {
		t.Errorf("GOMODCACHE is unset: TestMain must call testenv.PinGoEnv before swapping HOME")
		return
	}
	home := os.Getenv("HOME")
	if home == "" {
		return
	}
	if rel, err := filepath.Rel(home, mc); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Errorf("GOMODCACHE %q is under the temp HOME %q: call testenv.PinGoEnv before swapping HOME", mc, home)
	}
}
