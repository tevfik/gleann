package main

import (
	"fmt"
	"github.com/tevfik/gleann/internal/testenv"
	"os"
	"testing"
)

// TestMain gives the package's tests a throwaway home directory, so they never
// read or write the developer's real ~/.gleann (indexes, config, memory) and
// never talk to a running `gleann serve`.
func TestMain(m *testing.M) {
	testenv.PinGoEnv() // keep the module and build cache: subprocess `go build` must not start cold
	home, err := os.MkdirTemp("", "gleann-cmd-test-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "creating test home: %v\n", err)
		os.Exit(1)
	}
	for k, v := range map[string]string{
		"HOME":               home,
		"USERPROFILE":        home,
		"GLEANN_REMOTE_ADDR": "off",
	} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintf(os.Stderr, "setting %s: %v\n", k, err)
			os.Exit(1)
		}
	}
	// A developer's exported locations would win over the temporary HOME.
	for _, k := range []string{
		"GLEANN_AUTO_INDEX_DIRS", "GLEANN_CONFIG_DIR", "GLEANN_CONVERSATIONS_DIR", "GLEANN_DATA_DIR",
		"GLEANN_HOME", "GLEANN_INDEX", "GLEANN_INDEX_DIR", "GLEANN_MEMORY_DB", "GLEANN_MEMORY_DIR",
		"GLEANN_MULTIMODAL_CACHE_DIR", "GLEANN_PACKS_DIR",
	} {
		if err := os.Unsetenv(k); err != nil {
			fmt.Fprintf(os.Stderr, "clearing %s: %v\n", k, err)
			os.Exit(1)
		}
	}
	testenv.PinOllamaHost() // tests never default to localhost:11434
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func TestOllamaHostPinned(t *testing.T) { testenv.AssertPinned(t) }

func TestGoEnvPinned(t *testing.T) { testenv.AssertGoEnvPinned(t) }
