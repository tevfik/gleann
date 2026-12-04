package indexing

import (
	"github.com/tevfik/gleann/internal/testenv"
	"os"
	"testing"
)

// TestMain gives the whole package a private home directory. Builds use the
// embedding disk cache under $HOME/.gleann/cache/embeddings, and newEnv picks
// a fresh model name per test, so on a shared HOME every test run added
// entries that were never reused. NewCachedComputer scans that directory on
// every build, so the suite got slower with every run (with half a million
// entries a single build spent about two seconds in the scan under -race).
// The Go toolchain locations are pinned first so exact resolution (go list)
// keeps using the real module and build caches.
func TestMain(m *testing.M) {
	testenv.PinGoEnv()
	testenv.PinOllamaHost() // tests never default to localhost:11434
	home, err := os.MkdirTemp("", "gleann-indexing-home-")
	if err != nil {
		panic(err)
	}
	unsetGleannDirEnv()
	os.Setenv("HOME", home)
	os.Setenv("USERPROFILE", home)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// unsetGleannDirEnv removes the directory overrides the product code reads
// (grep os.Getenv("GLEANN_ ... _DIR)): a developer shell exporting one would
// send the tests to the real directory even with a private HOME. The list is
// explicit because child processes of the tests pass their own GLEANN_*_DIR
// variables through TestMain; the guard test fails on any directory override
// that is not listed here and points outside the private home.
func unsetGleannDirEnv() {
	for _, name := range []string{
		"GLEANN_CONFIG_DIR", "GLEANN_MEMORY_DIR", "GLEANN_MULTIMODAL_CACHE_DIR",
		"GLEANN_CONVERSATIONS_DIR", "GLEANN_INDEX_DIR", "GLEANN_PACKS_DIR", "GLEANN_AUTO_INDEX_DIRS",
	} {
		os.Unsetenv(name)
	}
}

func TestOllamaHostPinned(t *testing.T) { testenv.AssertPinned(t) }

func TestGoEnvPinned(t *testing.T) { testenv.AssertGoEnvPinned(t) }
