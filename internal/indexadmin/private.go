package indexadmin

import (
	"os"
	"path/filepath"

	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/memory"
)

// configEntries are the names gleann writes in its config directory (patterns
// of filepath.Match; backups carry a suffix).
var configEntries = []string{
	"auth", "bin", "cache", "chatsessions", "config.json*", "conversations", "indexes", "lib", "logs", "memory",
	"models", "plugins", "plugins.json*", "roles", "runtime", "screenshots", "server.*", "sound.json*", "vault",
}

// PrivatePaths lists what a client may never have gleann read or index:
// settings and tokens, the indexes, memory, conversations and caches. The
// default ~/.gleann belongs to gleann as a whole. A directory named by
// GLEANN_CONFIG_DIR may hold other things too (a container's data volume, a
// project), so there only gleann's own entries are private.
func PrivatePaths(indexDir string) []string {
	paths := []string{indexDir, filepath.Dir(memory.DefaultStorePath()),
		os.Getenv("GLEANN_CONVERSATIONS_DIR"), os.Getenv("GLEANN_MULTIMODAL_CACHE_DIR")}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, ".gleann"))
	}
	dir, err := configpath.GetConfigDir()
	if err != nil || dir == "" || os.Getenv("GLEANN_CONFIG_DIR") == "" {
		return paths
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return paths
	}
	for _, e := range entries {
		for _, pat := range configEntries {
			if ok, _ := filepath.Match(pat, e.Name()); ok {
				paths = append(paths, filepath.Join(dir, e.Name()))
				break
			}
		}
	}
	return paths
}
