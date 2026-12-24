package vault

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	roots    []string                   // the directories given to AddDirectory
	OnChange func(event fsnotify.Event) // Optional callback for external actions
	// IncludeSubmodules also watches Git submodules. Set it before AddDirectory.
	IncludeSubmodules bool
	// ExcludeDirs are directories gleann itself writes to (indexes, settings).
	// Inside a watched directory they are left out, or every update of the index
	// would cause the next one. Set it before AddDirectory.
	ExcludeDirs []string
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
	dir = filepath.Clean(dir)
	w.mu.Lock()
	if !slices.Contains(w.roots, dir) {
		w.roots = append(w.roots, dir)
	}
	w.mu.Unlock()
	return w.addTree(dir, dir)
}

// rootOf returns the directory given to AddDirectory that contains path.
func (w *Watcher) rootOf(path string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, root := range w.roots {
		if isBelow(root, path) {
			return root
		}
	}
	return path
}

// isBelow reports whether path is dir or inside it.
func isBelow(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// excluded reports whether info is one of ExcludeDirs.
func (w *Watcher) excluded(info os.FileInfo) bool {
	return slices.ContainsFunc(w.ExcludeDirs, func(dir string) bool {
		fi, err := os.Stat(dir)
		return err == nil && os.SameFile(fi, info)
	})
}

// addTree watches dir and the directories below it, except those the ignore
// files of root exclude.
func (w *Watcher) addTree(root, dir string) error {
	matcher := walker.NewMatcher(root, w.IncludeSubmodules, nil)
	// Walk does not enter a directory that is given as a symlink.
	walkRoot := dir
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			walkRoot = real
		}
	}
	return filepath.Walk(walkRoot, func(path string, info os.FileInfo, err error) error {
		if walkRoot != dir {
			if rel, relErr := filepath.Rel(walkRoot, path); relErr == nil {
				path = filepath.Join(dir, rel)
			}
		}
		if err != nil {
			if path == root {
				return err
			}
			// One directory that is gone again or may not be read must not
			// leave the others unwatched.
			if !os.IsNotExist(err) {
				log.Printf("vault watcher: not watching %s: %v", path, err)
			}
			return nil
		}
		if info.IsDir() {
			rel, _ := filepath.Rel(root, path)
			if path != root && (matcher.ShouldIgnore(rel, true) || w.excluded(info)) {
				return filepath.SkipDir
			}
			if err := w.watcher.Add(path); err != nil {
				if path != root && (os.IsNotExist(err) || os.IsPermission(err)) {
					return filepath.SkipDir // Walk reports the reason, if there is one
				}
				return err
			}
			w.mu.Lock()
			w.paths[path] = true
			w.mu.Unlock()
		}
		return nil
	})
}

// forgetTree ends the watches of a directory that was moved away and of those
// below it. They would follow the directories to their new place and go on
// reporting the old paths.
func (w *Watcher) forgetTree(dir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.paths[dir] {
		return
	}
	for p := range w.paths {
		if isBelow(dir, p) {
			_ = w.watcher.Remove(p) // the watch of dir itself may be gone already
			delete(w.paths, p)
		}
	}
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
				w.handle(ctx, event)
			case err, ok := <-w.watcher.Errors:
				if !ok {
					return
				}
				log.Printf("vault watcher error: %v", err)
				if errors.Is(err, fsnotify.ErrEventOverflow) {
					w.rescan()
				}
			}
		}
	}()
}

// handle processes one event.
func (w *Watcher) handle(ctx context.Context, event fsnotify.Event) {
	// A directory that is gone or moved; when it was renamed, the new name
	// arrives as a Create event.
	if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
		w.forgetTree(event.Name)
	}

	// Trigger callback for file removals so incremental indexing
	// can clean up stale passages.
	changed := event.Has(fsnotify.Remove)

	// Handle file modifications/creations -> re-hash and upsert
	// On some operating systems, Rename doesn't explicitly trigger Create immediately for the new path
	// We also watch Rename and Chmod just in case.
	if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Rename) || event.Has(fsnotify.Chmod) {
		info, err := os.Stat(event.Name)
		if err == nil && info.Mode().IsRegular() {
			changed = true
			if _, err = w.tracker.UpsertFile(ctx, event.Name); err != nil {
				log.Printf("vault watcher: error upserting %s: %v", event.Name, err)
				// The file changed whether the tracker can note it or not (its
				// database may be locked by another process for a while), but
				// one that cannot be read is of no use to an index.
				f, err := os.Open(event.Name)
				if err == nil {
					f.Close()
				}
				changed = err == nil
			}
		} else if err == nil && info.IsDir() && w.excluded(info) {
			return
		} else if err == nil && info.IsDir() {
			// Dynamically watch newly created directories
			if err := w.addTree(w.rootOf(event.Name), event.Name); err != nil {
				log.Printf("vault watcher: watching %s: %v", event.Name, err)
			}
			changed = true
		} else if os.IsNotExist(err) && event.Has(fsnotify.Rename) {
			// Old path moved away or out of the watched root: notify
			// incremental indexing while keeping the hash in tracker
			// so a paired Create can restore rename identity.
			changed = true
		}
	}

	// Trigger callback if defined and hash was meaningfully updated
	if changed && w.OnChange != nil {
		w.OnChange(event)
	}

	// NOTE: Renames typically trigger Rename on old path and Create on new path.
	// By not deleting immediately on Rename/Remove, the hash persists.
	// Once Create happens, the hash is recomputed and pointed to the new path, restoring the link smoothly!
}

// rescan makes up for events the system dropped because too many came at once:
// directories created meanwhile are watched, and OnChange hears of every
// directory given to AddDirectory as a whole.
func (w *Watcher) rescan() {
	w.mu.Lock()
	roots := slices.Clone(w.roots)
	w.mu.Unlock()
	for _, root := range roots {
		// A rename among the lost events leaves watches with old paths.
		w.forgetTree(root)
		if err := w.addTree(root, root); err != nil {
			log.Printf("vault watcher: watching %s: %v", root, err)
		}
		if w.OnChange != nil {
			w.OnChange(fsnotify.Event{Name: root, Op: fsnotify.Write})
		}
	}
}

// Close the watcher.
func (w *Watcher) Close() error {
	return w.watcher.Close()
}
