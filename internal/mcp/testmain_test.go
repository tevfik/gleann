package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/testenv"
	"github.com/tevfik/gleann/pkg/memory"
)

func TestMain(m *testing.M) {
	testenv.PinGoEnv() // before HOME changes: subprocess `go` keeps the module and build cache
	tmpDir, err := os.MkdirTemp("", "gleann_mcp_test_*")
	if err != nil {
		panic(err)
	}

	origRemote := os.Getenv("GLEANN_REMOTE_ADDR")
	origMemDir := os.Getenv("GLEANN_MEMORY_DIR")
	origHome := os.Getenv("HOME")

	_ = os.Setenv("GLEANN_REMOTE_ADDR", "off")
	_ = os.Setenv("GLEANN_MEMORY_DIR", filepath.Join(tmpDir, "memory"))
	_ = os.Setenv("HOME", tmpDir)

	memory.ResetRemoteForTesting()
	testenv.PinOllamaHost() // tests never default to localhost:11434

	code := m.Run()

	if origRemote != "" {
		_ = os.Setenv("GLEANN_REMOTE_ADDR", origRemote)
	} else {
		_ = os.Unsetenv("GLEANN_REMOTE_ADDR")
	}
	if origMemDir != "" {
		_ = os.Setenv("GLEANN_MEMORY_DIR", origMemDir)
	} else {
		_ = os.Unsetenv("GLEANN_MEMORY_DIR")
	}
	if origHome != "" {
		_ = os.Setenv("HOME", origHome)
	}
	memory.ResetRemoteForTesting()

	// os.Exit skips deferred calls, so remove the temp dir explicitly.
	_ = os.RemoveAll(tmpDir)
	os.Exit(code)
}

func TestOllamaHostPinned(t *testing.T) { testenv.AssertPinned(t) }

func TestGoEnvPinned(t *testing.T) { testenv.AssertGoEnvPinned(t) }
