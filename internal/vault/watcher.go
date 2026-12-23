package vault

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
	"github.com/tevfik/gleann/pkg/walker"
)

// Watcher provides near-real-time filesystem updates to the Tracker.
// It watches directories and re-hashes/updates files on modification.
type Watcher struct {
	tracker  *Tracker
	watcher  *fsnotify.Watcher
	mu       sync.Mutex
	paths    map[string]bool
	OnChange func(event fsnotify.Event) // Optional callback for external actions
}

// NewWatcher initializes a new Watcher bound to a Tracker.
func NewWatcher(tracker *Tracker) (*Watcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	return &Watcher{
		tracker: tracker,
		watcher: w,
		paths:   make(map[string]bool),
	}, nil
}

// AddDirectory recursively adds directories to be watched, skipping ignored directories (vendor, node_modules, gitignored, etc.).
func (w *Watcher) AddDirectory(dir string) error {
	matcher := walker.NewMatcher(dir, false, nil)
	// Walk does not enter a directory that is given as a symlink.
	root := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			root = real
		}
	}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if root != dir {
			if rel, relErr := filepath.Rel(root, path); relErr == nil {
				path = filepath.Join(dir, rel)
			}
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			rel, _ := filepath.Rel(dir, path)
			if path != dir && matcher.ShouldIgnore(rel, true) {
				return filepath.SkipDir
			}
			if err := w.watcher.Add(path); err != nil {
				return err
			}
			w.mu.Lock()
			w.paths[path] = true
			w.mu.Unlock()
		}
		return nil
	})
	return err
}

// Start watching events and updating the tracker in the background.
func (w *Watcher) Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-w.watcher.Events:
				if !ok {
					return
				}

				changed := false
				// Handle file modifications/creations -> re-hash and upsert
				// On some operating systems, Rename doesn't explicitly trigger Create immediately for the new path
				// We also watch Rename and Chmod just in case.
				if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Rename) || event.Has(fsnotify.Chmod) {
					info, err := os.Stat(event.Name)
					if err == nil && info.Mode().IsRegular() {
						_, err = w.tracker.UpsertFile(ctx, event.Name)
						if err != nil {
							log.Printf("vault watcher: error upserting %s: %v", event.Name, err)
						} else {
							changed = true
						}
					} else if err == nil && info.IsDir() {
						// Dynamically watch newly created directories
						_ = w.AddDirectory(event.Name)
						changed = true
					} else if os.IsNotExist(err) && event.Has(fsnotify.Rename) {
						// Old path moved away or out of the watched root: notify
						// incremental indexing while keeping the hash in tracker
						// so a paired Create can restore rename identity.
						changed = true
					}
				}

				// Trigger callback for file removals so incremental indexing
				// can clean up stale passages.
				if event.Has(fsnotify.Remove) {
					changed = true
				}

				// Trigger callback if defined and hash was meaningfully updated
				if changed && w.OnChange != nil {
					w.OnChange(event)
				}

				// NOTE: Renames typically trigger Rename on old path and Create on new path.
				// By not deleting immediately on Rename/Remove, the hash persists.
				// Once Create happens, the hash is recomputed and pointed to the new path, restoring the link smoothly!

			case err, ok := <-w.watcher.Errors:
				if !ok {
					return
				}
				log.Printf("vault watcher error: %v", err)
			}
		}
	}()
}

// Close the watcher.
func (w *Watcher) Close() error {
	return w.watcher.Close()
}
