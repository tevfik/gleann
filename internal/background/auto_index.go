package background

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/tevfik/gleann/pkg/walker"
)

// AutoIndexConfig configures the background auto-indexer.
type AutoIndexConfig struct {
	IndexDir string            // Root directory for indexes
	Indexes  map[string]string // name → docs directory
	Debounce time.Duration     // Debounce interval (default: 5s)
	// ExcludeDirs are gleann data directories (config, memory, conversations,
	// caches, ...) in addition to IndexDir. Whatever of them lies inside a
	// watched directory is never watched and its events are dropped, so the
	// files gleann itself writes cannot trigger a sync of their own source.
	ExcludeDirs []string
	// OnChange performs the actual index sync for one batch of changed files
	// (the server wires it to indexing.SyncChanged). When nil, the task keeps
	// the legacy status-only behaviour: it reports progress without syncing.
	OnChange func(ctx context.Context, indexName string, files []string) error
	// IsBusy reports whether an OnChange error only means "the index is locked
	// right now" (another process or an in-process build holds it). The batch
	// is then kept: the task ends (it does not hold a background worker while
	// it waits) and the batch is resubmitted by a timer after an exponential
	// backoff; any other error fails the task. nil: no error is a busy error.
	IsBusy func(err error) bool
	// BusyBackoff is the first retry delay after a busy result (default 5s);
	// it doubles after every further busy result up to BusyBackoffMax
	// (default 5m) and starts over with the next batch.
	BusyBackoff    time.Duration
	BusyBackoffMax time.Duration
}

// AutoIndexer watches indexed directories and triggers re-index
// via the background task manager when files change.
//
// Attribution: a changed file belongs to EVERY watched index whose directory
// really contains it (compared on a path boundary after Clean and
// EvalSymlinks), so nested watched directories both see a file inside the
// inner one. That is what a CLI build or sync of each index would do: the
// outer index walks into the inner directory as well. Each index applies its
// own ignore rules (.gitignore, .gleannignore, the walker defaults) rooted at
// its own directory.
type AutoIndexer struct {
	manager *Manager
	config  AutoIndexConfig
	watcher *fsnotify.Watcher
	mu      sync.Mutex
	ctx     context.Context            // lifetime given to Start; handed to OnChange
	started bool                       // Start ran (guards duplicate loops)
	pending map[string]map[string]bool // index name → set of changed files
	entries map[string]*watchEntry     // index name → what is watched for it
	flights map[string]*flight         // index name → its one queued/running sync task
	busy    map[string]*busyState      // index name → retry state after a busy result
	wg      sync.WaitGroup             // started sync task bodies (Wait)
	stopCh  chan struct{}
	stopped bool
}

// watchEntry is the directory watched for one index.
type watchEntry struct {
	absDir  string          // as given, made absolute: the path syncs are told about
	realDir string          // absDir with symlinks resolved: the path events carry
	exclude []string        // canonical dirs strictly inside realDir that are ignored
	ignore  *ignoreSet      // .gitignore / .gleannignore / walker defaults of realDir
	dirs    map[string]bool // directories registered with fsnotify for this index
	lost    bool            // realDir was missing, moved or deleted: its watch is gone
}

// flight is the single sync task of one index. While it exists no second task
// is created for the index: changes that arrive meanwhile stay pending and the
// flight (when busy-retrying) or the next tick after it ends picks them up.
type flight struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{} // closed when the task body ended
	started bool          // the task body began (guarded by AutoIndexer.mu)
}

// busyState is the retry state of an index whose last sync found it locked or
// failed. The batch itself waits in pending; this only says when to try again.
type busyState struct {
	until     time.Time     // flushPending skips the index before this instant
	next      time.Duration // the delay after the next busy result
	needTimer bool          // the flight just ended: arm the retry timer
	timer     *time.Timer
	lastErr   string // the failure that was logged last
}

// ignoreSet evaluates the CLI's ignore rules (the same walker.Matcher the
// index build and sync use) for one watched root. It is safe for concurrent
// use; reset makes the next call reload the ignore files.
type ignoreSet struct {
	mu   sync.Mutex
	root string
	m    *walker.Matcher
}

// ignored reports whether the path rel (relative to the root) is ignored. A
// walk prunes an ignored directory, so every ancestor directory is tested too:
// "out/x.md" is ignored by a "out/" rule although the file itself matches no
// pattern.
func (s *ignoreSet) ignored(rel string, isDir bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = walker.NewMatcher(s.root, false, nil)
	}
	rel = filepath.ToSlash(rel)
	parts := strings.Split(rel, "/")
	for i := 1; i < len(parts); i++ {
		if s.m.ShouldIgnore(strings.Join(parts[:i], "/"), true) {
			return true
		}
	}
	return s.m.ShouldIgnore(rel, isDir)
}

func (s *ignoreSet) reset() {
	s.mu.Lock()
	s.m = nil
	s.mu.Unlock()
}

// canonicalDir returns an absolute, cleaned path with symlinks resolved. Of a
// path that does not exist yet, the part that does is resolved.
func canonicalDir(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return canonicalLeaf(abs)
}

// canonicalLeaf is canonicalDir for an event path: only the directory part is
// resolved, never the last element. A symlinked file inside a watched
// directory stays inside it (a build reads it through its link name). A path
// whose directory no longer exists (a deleted or moved subtree) resolves its
// nearest existing ancestor and re-appends the rest, so it still lands in the
// same canonical form as the watched roots (symlinks, macOS /private/var,
// Windows 8.3 names). The match itself is filepath.Rel, which compares
// case-insensitively on Windows.
func canonicalLeaf(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		abs = p
	}
	abs = filepath.Clean(abs)
	dir, tail := filepath.Dir(abs), filepath.Base(abs)
	for {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, tail)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs
		}
		tail = filepath.Join(filepath.Base(dir), tail)
		dir = parent
	}
}

// within reports whether p is root or lies inside it, comparing on a path
// boundary ("/r/docs2" is not inside "/r/docs"), and returns p relative to
// root ("." for root itself).
func within(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

// NewAutoIndexer creates an auto-indexer that submits re-index tasks
// to the background manager when watched files change.
func NewAutoIndexer(manager *Manager, config AutoIndexConfig) (*AutoIndexer, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, fmt.Errorf("create watcher: %w", err)
	}
	if config.Debounce <= 0 {
		config.Debounce = 5 * time.Second
	}
	if config.BusyBackoff <= 0 {
		config.BusyBackoff = 5 * time.Second
	}
	if config.BusyBackoffMax <= 0 {
		config.BusyBackoffMax = 5 * time.Minute
	}
	if config.BusyBackoffMax < config.BusyBackoff {
		config.BusyBackoffMax = config.BusyBackoff
	}
	if config.Indexes == nil {
		config.Indexes = make(map[string]string)
	}
	a := &AutoIndexer{
		manager: manager,
		config:  config,
		watcher: w,
		pending: make(map[string]map[string]bool),
		entries: make(map[string]*watchEntry),
		flights: make(map[string]*flight),
		busy:    make(map[string]*busyState),
		stopCh:  make(chan struct{}),
	}
	for name, dir := range config.Indexes {
		a.entries[name] = a.newEntry(dir)
	}
	return a, nil
}

// newEntry resolves dir and the data directories that must be ignored.
func (a *AutoIndexer) newEntry(dir string) *watchEntry {
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	abs = filepath.Clean(abs)
	real := canonicalDir(abs)
	e := &watchEntry{
		absDir:  abs,
		realDir: real,
		ignore:  &ignoreSet{root: real},
		dirs:    make(map[string]bool),
	}
	excl := append([]string{a.config.IndexDir}, a.config.ExcludeDirs...)
	for _, x := range excl {
		if x == "" {
			continue
		}
		cx := canonicalDir(x)
		// Only a directory strictly inside the watched one is carved out: a
		// watched directory that itself lives under a data directory is the
		// user's explicit choice.
		if rel, ok := within(real, cx); ok && rel != "." {
			e.exclude = append(e.exclude, cx)
		}
	}
	return e
}

// excluded reports whether canon is one of the entry's data directories or
// inside one.
func (e *watchEntry) excluded(canon string) bool {
	for _, x := range e.exclude {
		if _, ok := within(x, canon); ok {
			return true
		}
	}
	return false
}

// Watch adds a directory to the auto-index watcher for the given index name.
func (a *AutoIndexer) Watch(indexName, docsDir string) error {
	e := a.newEntry(docsDir)
	a.mu.Lock()
	if a.entries == nil {
		a.entries = make(map[string]*watchEntry)
	}
	if a.config.Indexes == nil {
		a.config.Indexes = make(map[string]string)
	}
	if old := a.entries[indexName]; old != nil {
		// Re-watching (possibly another directory): release the old watches.
		delete(a.entries, indexName)
		a.removeUnusedWatchesLocked(old)
	}
	a.config.Indexes[indexName] = docsDir
	a.entries[indexName] = e
	if _, err := os.Stat(e.realDir); os.IsNotExist(err) {
		e.lost = true // not mounted yet: rearmLost watches it when it appears
	}
	a.mu.Unlock()

	return a.addDirRecursive(e, e.realDir, false)
}

// markLost notes that a watched root was moved or deleted. Its watch ended with
// it, also when a directory with the same name is back a moment later.
func (a *AutoIndexer) markLost(path string) {
	canon := canonicalLeaf(path)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.entries {
		if e.realDir == canon {
			e.lost = true
		}
	}
}

// rearmLost watches the lost roots that exist again and has their indexes
// synced as a whole: what changed in the meantime sent no events.
func (a *AutoIndexer) rearmLost() {
	a.mu.Lock()
	back := make(map[string]*watchEntry)
	for name, e := range a.entries {
		if e.lost {
			if fi, err := os.Stat(e.absDir); err == nil && fi.IsDir() {
				if canonicalDir(e.absDir) != e.realDir {
					// It came back as a symlink, or as one to another place.
					old := e
					e = a.newEntry(old.absDir)
					a.entries[name] = e
					a.removeUnusedWatchesLocked(old)
				}
				e.lost = false
				e.ignore.reset()
				back[name] = e
			}
		}
	}
	a.mu.Unlock()
	for name, e := range back {
		if err := a.addDirRecursive(e, e.realDir, false); err != nil {
			log.Printf("auto-index: watching %s: %v", e.realDir, err)
		}
		a.mu.Lock()
		if a.entries[name] == e {
			a.clearBusyLocked(name) // it may have failed while it was gone
			a.queueLocked(name, e.absDir)
		}
		a.mu.Unlock()
	}
}

// Unwatch removes a directory from the auto-index watcher for the given index
// name. It drops the batch still waiting for the next tick, stops retrying a
// busy batch and removes the directory watches no other index uses, so no
// sync starts after it returns. A sync attempt that is already running is not
// interrupted (use UnwatchAndWait to cancel it).
func (a *AutoIndexer) Unwatch(indexName string) {
	a.mu.Lock()
	a.unwatchLocked(indexName)
	a.mu.Unlock()
}

// UnwatchAndWait is Unwatch that also cancels a sync of the index already in
// progress and waits (bounded by ctx) until it has returned. Deleting an index
// calls it before taking the index lock.
func (a *AutoIndexer) UnwatchAndWait(ctx context.Context, indexName string) error {
	a.mu.Lock()
	f := a.unwatchLocked(indexName)
	if f != nil {
		f.cancel()
	}
	a.mu.Unlock()
	if f == nil {
		return nil
	}
	select {
	case <-f.done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for the auto-sync of %q to stop: %w", indexName, ctx.Err())
	}
}

// unwatchLocked removes every trace of indexName and returns its running
// flight (nil when none has started).
func (a *AutoIndexer) unwatchLocked(indexName string) *flight {
	delete(a.config.Indexes, indexName)
	delete(a.pending, indexName)
	a.clearBusyLocked(indexName)
	if e := a.entries[indexName]; e != nil {
		delete(a.entries, indexName)
		a.removeUnusedWatchesLocked(e)
	}
	f := a.flights[indexName]
	if f == nil {
		return nil
	}
	if !f.started {
		// Still queued: its body will see the cancelled context and do
		// nothing; a later re-enable must not wait for it.
		f.cancel()
		delete(a.flights, indexName)
		return nil
	}
	return f
}

// removeUnusedWatchesLocked unregisters the directories of e that no other
// watched index still needs.
func (a *AutoIndexer) removeUnusedWatchesLocked(e *watchEntry) {
	for d := range e.dirs {
		used := false
		for _, other := range a.entries {
			if other.dirs[d] {
				used = true
				break
			}
		}
		if !used && a.watcher != nil {
			_ = a.watcher.Remove(d)
		}
	}
}

// addDirRecursive registers root and its subdirectories with fsnotify for
// entry e, skipping what the CLI build would not read (.gitignore,
// .gleannignore, walker defaults) and the gleann data directories. With
// record set (a directory that appeared while watching) the files already
// inside are recorded as changed, since they produce no event of their own.
func (a *AutoIndexer) addDirRecursive(e *watchEntry, root string, record bool) error {
	return filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip inaccessible paths
		}
		rel, ok := within(e.realDir, path)
		if !ok {
			return nil
		}
		if !info.IsDir() {
			if record {
				a.recordChange(path)
			}
			return nil
		}
		if rel != "." && (e.excluded(path) || e.ignore.ignored(rel, true)) {
			return filepath.SkipDir
		}
		if err := a.watcher.Add(path); err != nil {
			return err
		}
		a.mu.Lock()
		if e.dirs != nil {
			e.dirs[path] = true
		}
		a.mu.Unlock()
		return nil
	})
}

// Start begins watching for file changes and submitting auto-index tasks.
// ctx bounds the sync work handed to OnChange (the server passes its lifetime
// context, so Stop cancels a running sync). Calling Start twice is a no-op.
func (a *AutoIndexer) Start(ctx context.Context) {
	a.mu.Lock()
	if a.started {
		a.mu.Unlock()
		return
	}
	a.started = true
	a.ctx = ctx
	a.mu.Unlock()
	go a.eventLoop(ctx)
	go a.debounceLoop(ctx)
}

// eventLoop reads fsnotify events and accumulates changed files.
func (a *AutoIndexer) eventLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case event, ok := <-a.watcher.Events:
			if !ok {
				return
			}
			if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
				// Dynamically add new directories.
				if event.Has(fsnotify.Create) {
					if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
						a.addNewDir(event.Name)
						continue
					}
				}
				if event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
					a.markLost(event.Name)
					a.forgetTree(event.Name)
				}
				a.recordChange(event.Name)
			}
		case err, ok := <-a.watcher.Errors:
			if !ok {
				return
			}
			log.Printf("auto-index watcher error: %v", err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				a.rescan()
			}
		}
	}
}

// forgetTree ends the watches of a directory that was moved away and of those
// below it. They would follow the directories to their new place and go on
// reporting the old paths. The new name arrives as a Create event.
func (a *AutoIndexer) forgetTree(path string) {
	canon := canonicalLeaf(path)
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.entries {
		if rel, ok := within(canon, e.realDir); ok && rel != "." {
			e.lost = true // it moved with a directory another index watches
		} else if !e.dirs[canon] {
			continue
		}
		for d := range e.dirs {
			if _, ok := within(canon, d); ok {
				_ = a.watcher.Remove(d) // the watch of canon itself may be gone already
				delete(e.dirs, d)
			}
		}
	}
}

// rescan makes up for events the system dropped because too many came at once:
// every watched directory is watched anew and synced as a whole.
func (a *AutoIndexer) rescan() {
	a.mu.Lock()
	entries := maps.Clone(a.entries)
	a.mu.Unlock()
	for _, e := range entries {
		// A rename among the lost events leaves watches with old paths.
		a.forgetTree(e.realDir)
	}
	for name, e := range entries {
		if err := a.addDirRecursive(e, e.realDir, false); err != nil {
			log.Printf("auto-index: watching %s: %v", e.realDir, err)
		}
		a.Resync(name)
	}
}

// addNewDir watches a directory that appeared (and records the files already
// in it) for every index whose directory contains it.
func (a *AutoIndexer) addNewDir(path string) {
	canon := canonicalLeaf(path)
	a.mu.Lock()
	var targets []*watchEntry
	for _, e := range a.entries {
		if rel, ok := within(e.realDir, canon); ok && rel != "." && !e.excluded(canon) && !e.ignore.ignored(rel, true) {
			targets = append(targets, e)
		}
	}
	a.mu.Unlock()
	for _, e := range targets {
		if err := a.addDirRecursive(e, canon, true); err != nil {
			log.Printf("auto-index: watching %s: %v", canon, err)
		}
	}
}

// recordChange maps a changed file path back to its index names: every
// watched index whose directory contains it (see AutoIndexer), unless that
// index ignores it. The recorded path is expressed under the directory as it
// was given to Watch, which is the root the sync resolves paths against.
func (a *AutoIndexer) recordChange(path string) {
	canon := canonicalLeaf(path)
	isDir := false
	if info, err := os.Lstat(canon); err == nil {
		isDir = info.IsDir()
	}
	base := filepath.Base(canon)

	a.mu.Lock()
	defer a.mu.Unlock()

	for name, e := range a.entries {
		rel, ok := within(e.realDir, canon)
		if !ok || rel == "." {
			continue
		}
		if base == ".gitignore" || base == ".gleannignore" {
			// The rules changed: reload them. The file itself is not content.
			e.ignore.reset()
			continue
		}
		if e.excluded(canon) || e.ignore.ignored(rel, isDir) {
			continue
		}
		if a.pending == nil {
			a.pending = make(map[string]map[string]bool)
		}
		if a.pending[name] == nil {
			a.pending[name] = make(map[string]bool)
		}
		a.pending[name][filepath.Join(e.absDir, rel)] = true
	}
}

// debounceLoop periodically checks for pending changes and submits tasks.
func (a *AutoIndexer) debounceLoop(ctx context.Context) {
	ticker := time.NewTicker(a.config.Debounce)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stopCh:
			return
		case <-ticker.C:
			a.rearmLost()
			a.flushPending()
		}
	}
}

// flushPending submits one auto-index task for every index that has pending
// changes and no task of its own yet. An index with a queued or running task
// keeps its pending set: that task (or the next tick after it ended) takes it.
func (a *AutoIndexer) flushPending() {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return
	}
	now := time.Now()
	base := a.ctx
	if base == nil {
		base = context.Background()
	}
	type launch struct {
		name string
		f    *flight
	}
	var launches []launch
	for name, files := range a.pending {
		if len(files) == 0 || a.flights[name] != nil {
			continue
		}
		if st := a.busy[name]; st != nil && now.Before(st.until) {
			continue // backing off after a busy result; the retry timer resubmits
		}
		fctx, cancel := context.WithCancel(base)
		f := &flight{ctx: fctx, cancel: cancel, done: make(chan struct{})}
		if a.flights == nil {
			a.flights = make(map[string]*flight)
		}
		a.flights[name] = f
		launches = append(launches, launch{name, f})
	}
	a.mu.Unlock()

	for _, l := range launches {
		name, f := l.name, l.f
		a.manager.SubmitFor(name, TaskTypeAutoIndex, func(progress func(float64, string)) error {
			return a.runFlight(name, f, progress)
		})
	}
}

// begin marks the flight started; false means it was cancelled while queued
// (Unwatch, delete, Stop), in which case nothing may run.
func (a *AutoIndexer) begin(name string, f *flight) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if f.ctx.Err() != nil || a.stopped {
		if a.flights[name] == f {
			delete(a.flights, name)
		}
		f.cancel()
		close(f.done)
		return false
	}
	f.started = true
	a.wg.Add(1)
	return true
}

func (a *AutoIndexer) end(name string, f *flight) {
	a.mu.Lock()
	if a.flights[name] == f {
		delete(a.flights, name)
	}
	// Arm the retry only now that the flight is gone, so the timer can never
	// fire into a flush that still sees this flight and skips the index.
	if st := a.busy[name]; st != nil && st.needTimer {
		st.needTimer = false
		if !a.stopped {
			st.timer = time.AfterFunc(time.Until(st.until), a.flushPending)
		}
	}
	a.mu.Unlock()
	f.cancel()
	close(f.done)
	a.wg.Done()
}

// takePending removes and returns the sorted pending paths of an index.
func (a *AutoIndexer) takePending(name string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	files := a.pending[name]
	delete(a.pending, name)
	paths := make([]string, 0, len(files))
	for f := range files {
		paths = append(paths, f)
	}
	sort.Strings(paths)
	return paths
}

func (a *AutoIndexer) isBusy(err error) bool {
	return a.config.IsBusy != nil && a.config.IsBusy(err)
}

// nextBackoff doubles cur, capped at max.
func nextBackoff(cur, max time.Duration) time.Duration {
	if cur *= 2; cur > max || cur <= 0 {
		return max
	}
	return cur
}

// runFlight is the body of an index's auto-index task. It hands the exact
// changed paths (sorted) to OnChange. A busy result puts the batch back into
// pending and ends the task: it must not sleep on a background worker, because
// model downloads and the syncs of other indexes share the same few workers.
// A timer resubmits the batch after BusyBackoff, doubling up to BusyBackoffMax
// on every further busy result; a sync that works starts the delay over. A
// failed sync is retried in the same way, and its task reports the failure.
// Cancellation (Unwatch, delete, Stop) ends the task without failing it.
func (a *AutoIndexer) runFlight(name string, f *flight, progress func(float64, string)) error {
	if !a.begin(name, f) {
		progress(1.0, fmt.Sprintf("Auto-index %q skipped (stopped)", name))
		return nil
	}
	defer a.end(name, f)

	files := a.takePending(name)
	if len(files) == 0 {
		a.clearBusy(name)
		progress(1.0, fmt.Sprintf("Auto-index %q: nothing to sync", name))
		return nil
	}
	progress(0.1, fmt.Sprintf("Auto-reindex %q: %d file(s) changed", name, len(files)))
	if a.config.OnChange == nil {
		// Legacy status-only behaviour: no sync callback is wired,
		// so the task only reports that changes were seen.
		progress(0.5, fmt.Sprintf("Queued rebuild for %q", name))
		progress(1.0, fmt.Sprintf("Auto-index triggered for %q (%d files)", name, len(files)))
		return nil
	}
	if f.ctx.Err() != nil {
		progress(1.0, fmt.Sprintf("Auto-index %q skipped (shutting down)", name))
		return nil
	}
	progress(0.5, fmt.Sprintf("Syncing %q (%d file(s))", name, len(files)))
	err := a.config.OnChange(f.ctx, name, files)
	switch {
	case err == nil:
		a.clearBusy(name)
		progress(1.0, fmt.Sprintf("Auto-index synced %q (%d file(s))", name, len(files)))
		return nil
	case f.ctx.Err() != nil:
		a.clearBusy(name)
		progress(1.0, fmt.Sprintf("Auto-index %q cancelled", name))
		return nil
	case a.isBusy(err):
		delay, ok := a.requeueBusy(name, files)
		if !ok {
			progress(1.0, fmt.Sprintf("Auto-index %q dropped (no longer watched)", name))
			return nil
		}
		progress(1.0, fmt.Sprintf("Auto-index %q busy, will retry in %s (%d file(s))", name, delay, len(files)))
		return nil
	default:
		// An embedding server that restarts, a plugin that is down: the batch
		// is kept, or these files would stay stale until they change again.
		err = fmt.Errorf("auto-sync index %q: %w", name, err)
		delay, ok := a.requeueBusy(name, files)
		if !ok {
			return err
		}
		a.logFailure(name, delay, err)
		return fmt.Errorf("%w (will retry in %s)", err, delay)
	}
}

// logFailure logs a failed sync that is retried, once per reason: the retries
// of a server that stays down would fill the log.
func (a *AutoIndexer) logFailure(name string, delay time.Duration, err error) {
	a.mu.Lock()
	st := a.busy[name]
	known := st == nil || st.lastErr == err.Error()
	if st != nil {
		st.lastErr = err.Error()
	}
	a.mu.Unlock()
	if !known {
		log.Printf("%v; will retry in %s", err, delay)
	}
}

// Resync has the whole index synced with its watched directory, for the
// changes no event was seen for (made before the watch began).
func (a *AutoIndexer) Resync(name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	e := a.entries[name]
	if e == nil || e.lost {
		return // a lost directory is synced as a whole when it is back
	}
	a.queueLocked(name, e.absDir)
}

func (a *AutoIndexer) queueLocked(name, path string) {
	if a.pending[name] == nil {
		a.pending[name] = make(map[string]bool)
	}
	a.pending[name][path] = true
}

// clearBusy forgets the retry state of an index (its sync ended in anything
// but busy), so the next busy result starts from BusyBackoff again.
func (a *AutoIndexer) clearBusy(name string) {
	a.mu.Lock()
	a.clearBusyLocked(name)
	a.mu.Unlock()
}

func (a *AutoIndexer) clearBusyLocked(name string) {
	if st := a.busy[name]; st != nil {
		if st.timer != nil {
			st.timer.Stop()
		}
		delete(a.busy, name)
	}
}

// requeueBusy puts a busy or failed batch back into pending, merging with
// changes that arrived since it was taken so nothing is lost or duplicated, and schedules
// the retry. It returns the delay before the retry; ok is false (and the batch
// is dropped) when the index is no longer watched.
func (a *AutoIndexer) requeueBusy(name string, files []string) (time.Duration, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.entries[name]; !ok {
		return 0, false
	}
	if a.pending[name] == nil {
		a.pending[name] = make(map[string]bool)
	}
	for _, f := range files {
		a.pending[name][f] = true
	}
	st := a.busy[name]
	if st == nil {
		st = &busyState{next: a.config.BusyBackoff}
		a.busy[name] = st
	}
	delay := st.next
	st.next = nextBackoff(delay, a.config.BusyBackoffMax)
	st.until = time.Now().Add(delay)
	st.needTimer = true
	return delay, true
}

// WatchedDir returns the directory watched for indexName ("" when unwatched).
func (a *AutoIndexer) WatchedDir(indexName string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.config.Indexes[indexName]
}

// WatchedIndexes returns the list of index names being watched.
func (a *AutoIndexer) WatchedIndexes() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	names := make([]string, 0, len(a.config.Indexes))
	for name := range a.config.Indexes {
		names = append(names, name)
	}
	return names
}

// Stop shuts down the auto-indexer: no new task starts, the directory watches
// close and every queued or running sync is cancelled. It does not wait for a
// running sync to return; Wait does.
func (a *AutoIndexer) Stop() {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return
	}
	a.stopped = true
	for _, f := range a.flights {
		f.cancel()
	}
	for name := range a.busy {
		a.clearBusyLocked(name)
	}
	a.mu.Unlock()
	close(a.stopCh)
	a.watcher.Close()
}

// Wait blocks until every sync task that started has returned, or ctx ends.
// Call it after Stop (which cancels them) and before closing what a sync
// writes to, so shutdown never races a sync that is still writing.
func (a *AutoIndexer) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("waiting for auto-index syncs: %w", ctx.Err())
	}
}
