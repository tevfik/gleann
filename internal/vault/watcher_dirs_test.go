package vault

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"go.etcd.io/bbolt"
)

// eventLog collects the names OnChange was called with.
type eventLog struct {
	mu    sync.Mutex
	names []string
}

func (l *eventLog) add(e fsnotify.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = append(l.names, e.Name)
}

func (l *eventLog) has(name string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.names, name)
}

func (l *eventLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := ""
	for _, n := range l.names {
		b += n + "\n"
	}
	return b
}

func startWatcher(t *testing.T, dir string, opt func(*Watcher)) (*Watcher, *eventLog) {
	t.Helper()
	tracker, err := NewOnDemandTracker(filepath.Join(t.TempDir(), "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewWatcher(tracker)
	if err != nil {
		t.Fatal(err)
	}
	log := &eventLog{}
	w.OnChange = log.add
	if opt != nil {
		opt(w)
	}
	if err := w.AddDirectory(dir); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.Start(ctx)
	t.Cleanup(func() { cancel(); w.Close(); tracker.Close() })
	return w, log
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Errorf("%s: not seen", what)
}

func write(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("text of "+path), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *Watcher) watches(dir string) bool {
	return slices.Contains(w.watcher.WatchList(), dir)
}

// Below a renamed directory, changes are reported under the new path.
func TestWatcherFollowsRenamedTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not rename a directory while one below it is watched")
	}
	dir := t.TempDir()
	write(t, filepath.Join(dir, "old", "deep", "a.md"))
	w, log := startWatcher(t, dir, nil)

	renamed := filepath.Join(dir, "new")
	if err := os.Rename(filepath.Join(dir, "old"), renamed); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "rename", func() bool { return log.has(renamed) && w.watches(filepath.Join(renamed, "deep")) })
	file := filepath.Join(renamed, "deep", "b.md")
	write(t, file)
	waitUntil(t, file, func() bool { return log.has(file) })
	if t.Failed() {
		t.Logf("events:\n%s\nwatches: %v", log, w.watcher.WatchList())
	}
}

// A directory that appears later follows the ignore rules of the watched one.
func TestWatcherIgnoresNewIgnoredDirectories(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("gen/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, _ := startWatcher(t, dir, nil)
	for _, d := range []string{"gen", "node_modules", "src"} { // src last: the others were handled before it
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	waitUntil(t, "src", func() bool { return w.watches(filepath.Join(dir, "src")) })
	for _, d := range []string{"gen", "node_modules"} {
		if w.watches(filepath.Join(dir, d)) {
			t.Errorf("ignored directory %s is watched", d)
		}
	}
}

func TestWatcherIncludeSubmodules(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "lib", "a.md"))
	if err := os.WriteFile(filepath.Join(dir, ".gitmodules"), []byte("[submodule \"lib\"]\n\tpath = lib\n\turl = https://example.com/lib\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, include := range []bool{false, true} {
		w, _ := startWatcher(t, dir, func(w *Watcher) { w.IncludeSubmodules = include })
		if got := w.watches(filepath.Join(dir, "lib")); got != include {
			t.Errorf("IncludeSubmodules %v: submodule watched = %v", include, got)
		}
	}
}

// When the system drops events, everything is reported as changed.
func TestWatcherRescansAfterOverflow(t *testing.T) {
	dir := t.TempDir()
	w, log := startWatcher(t, dir, nil)
	// A directory whose Create event is lost: remove its watch once it is there.
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "sub", func() bool { return w.watches(sub) })
	if err := w.watcher.Remove(sub); err != nil {
		t.Fatal(err)
	}
	w.watcher.Errors <- fsnotify.ErrEventOverflow
	waitUntil(t, "the whole directory", func() bool { return log.has(dir) })
	waitUntil(t, "watch of sub", func() bool { return w.watches(sub) })
}

// A change counts also when the tracker cannot record it.
func TestWatcherReportsChangeWithLockedTracker(t *testing.T) {
	dir := t.TempDir()
	w, log := startWatcher(t, dir, nil)
	db, err := bbolt.Open(w.tracker.path, 0o644, nil) // as another process would
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	file := filepath.Join(dir, "a.md")
	write(t, file)
	waitUntil(t, file, func() bool { return log.has(file) })
}

// A directory that cannot be read does not keep the others from being watched.
func TestWatcherSkipsUnreadableDirectory(t *testing.T) {
	if os.Getuid() <= 0 {
		t.Skip("needs file permissions")
	}
	dir := t.TempDir()
	locked := filepath.Join(dir, "locked")
	write(t, filepath.Join(dir, "z", "a.md"))
	if err := os.Mkdir(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	w, _ := startWatcher(t, dir, nil)
	if !w.watches(filepath.Join(dir, "z")) {
		t.Errorf("watches = %v", w.watcher.WatchList())
	}
}

// What gleann writes inside the watched directory is not a change of it.
func TestWatcherExcludesOwnDirectories(t *testing.T) {
	dir := t.TempDir()
	early, late := filepath.Join(dir, "indexes"), filepath.Join(dir, "data")
	write(t, filepath.Join(early, "w", "w.meta.json"))
	w, log := startWatcher(t, dir, func(w *Watcher) { w.ExcludeDirs = []string{early, late} })
	write(t, filepath.Join(late, "vault", "x.db"))
	write(t, filepath.Join(early, "w", "w.meta.json"))
	last := filepath.Join(dir, "a.md")
	write(t, last)
	waitUntil(t, last, func() bool { return log.has(last) })
	for _, d := range []string{early, late} {
		if w.watches(d) || log.has(d) {
			t.Errorf("%s is watched; events:\n%s", d, log)
		}
	}
}
