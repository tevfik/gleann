package vault

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.etcd.io/bbolt"
	bolterrors "go.etcd.io/bbolt/errors"

	"github.com/tevfik/gleann/pkg/configpath"
)

var (
	bucketFiles = []byte("files")
	bucketPaths = []byte("paths")
)

// FileRecord represents a tracked file's metadata
type FileRecord struct {
	Hash         string `json:"hash"`
	Path         string `json:"path"`
	LastModified int64  `json:"last_modified"`
	Size         int64  `json:"size"`
}

// Tracker handles bbolt database mapping hash -> file path.
//
// The file is guarded by an exclusive lock between processes. A tracker from
// NewTracker holds it until Close; one from NewOnDemandTracker only while an
// operation (or a Hold) runs, so that a build that embeds for half an hour or a
// watcher that runs for days does not keep every other gleann process out.
//
// Who waits for the lock only looks every 50 ms whether it is free, so many
// operations in a row would leave it no chance. An on-demand tracker therefore
// uses the database for a turn and then leaves it closed for a moment.
type Tracker struct {
	path string

	writes sync.Mutex // one write at a time, as in bbolt: a turn can end between two

	mu     sync.Mutex
	idle   *sync.Cond // on mu: the database was closed
	db     *bbolt.DB  // nil while nobody uses it
	refs   int        // running operations and holds, plus one for a NewTracker
	holds  int        // a turn does not end during a Hold
	turn   time.Time  // when the turn began
	left   time.Time  // when the database was closed last
	pinned bool       // NewTracker: Close drops its reference
	closed bool
}

const (
	turnLength = 500 * time.Millisecond
	turnPause  = 100 * time.Millisecond // two looks of who waits
)

// DefaultDBPath returns the standard vault database location, honouring
// GLEANN_CONFIG_DIR.
func DefaultDBPath() string {
	base, err := configpath.GetConfigDir()
	if err != nil || base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".gleann")
	}
	dir := filepath.Join(base, "vault")
	os.MkdirAll(dir, 0700)
	return filepath.Join(dir, "vault.db")
}

const lockTimeout = 5 * time.Second

// NewTracker opens the hash tracker and keeps it open until Close.
func NewTracker(dbPath string) (*Tracker, error) {
	db, err := openDB(dbPath)
	if err != nil {
		return nil, err
	}
	t := &Tracker{path: dbPath, db: db, refs: 1, pinned: true}
	t.idle = sync.NewCond(&t.mu)
	return t, nil
}

// NewOnDemandTracker returns a tracker that opens the database for each
// operation and closes it afterwards. It opens it once here, so that a
// database that cannot be used is reported now.
func NewOnDemandTracker(dbPath string) (*Tracker, error) {
	db, err := openDB(dbPath)
	if err != nil {
		return nil, err
	}
	if err := db.Close(); err != nil {
		return nil, err
	}
	t := &Tracker{path: dbPath}
	t.idle = sync.NewCond(&t.mu)
	return t, nil
}

// openDB opens the database and creates its buckets. A file that is not a
// usable bbolt database (an old SQLite one, a damaged one) is replaced.
func openDB(dbPath string) (*bbolt.DB, error) {
	db, err := bbolt.Open(dbPath, 0644, &bbolt.Options{Timeout: lockTimeout})
	if err != nil {
		// A held lock or an error of the system (no permission, too many open
		// files, a full disk) says nothing about the content: keep the file.
		var errno syscall.Errno
		if errors.Is(err, bolterrors.ErrTimeout) || os.IsPermission(err) || errors.As(err, &errno) {
			return nil, fmt.Errorf("open bbolt: %w", err)
		}
		os.Remove(dbPath)
		db, err = bbolt.Open(dbPath, 0644, &bbolt.Options{Timeout: lockTimeout})
		if err != nil {
			return nil, fmt.Errorf("open bbolt after recreate: %w", err)
		}
	}
	ready := false
	if err := db.View(func(tx *bbolt.Tx) error {
		ready = tx.Bucket(bucketFiles) != nil && tx.Bucket(bucketPaths) != nil
		return nil
	}); err != nil {
		db.Close()
		return nil, err
	}
	if ready {
		return db, nil
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		if _, err := tx.CreateBucketIfNotExists(bucketFiles); err != nil {
			return err
		}
		_, err := tx.CreateBucketIfNotExists(bucketPaths)
		return err
	})
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// acquire returns the open database; every successful call needs a release.
func (t *Tracker) acquire() (*bbolt.DB, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.acquireLocked(false)
}

// acquireLocked is acquire for a caller that has t.mu. After a turn the
// database is closed as soon as the running operations and holds end; what
// comes later waits for that, except operations during a hold: it may be theirs
// and would never end.
func (t *Tracker) acquireLocked(hold bool) (*bbolt.DB, error) {
	for t.db != nil && !t.pinned && (hold || t.holds == 0) && time.Since(t.turn) >= turnLength {
		t.idle.Wait()
	}
	if t.closed {
		return nil, bolterrors.ErrDatabaseNotOpen
	}
	if t.db == nil {
		rested := time.Since(t.left) >= turnPause
		if !rested && time.Since(t.turn) >= turnLength {
			time.Sleep(turnPause)
			rested = true
		}
		db, err := openDB(t.path)
		if err != nil {
			return nil, err
		}
		t.db = db
		if rested {
			t.turn = time.Now()
		}
	}
	t.refs++
	return t.db, nil
}

func (t *Tracker) release() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.releaseLocked()
}

func (t *Tracker) releaseLocked() error {
	t.refs--
	if t.refs > 0 || t.db == nil {
		return nil
	}
	db := t.db
	t.db = nil
	err := db.Close()
	t.left = time.Now()
	t.idle.Broadcast()
	return err
}

// Hold keeps the database open until the returned func is called: for a run of
// many small operations, which would otherwise open it once each. Other
// processes wait meanwhile, and not for long: read no files during a hold. A
// hold must not begin inside another one.
func (t *Tracker) Hold() (func(), error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, err := t.acquireLocked(true); err != nil {
		return func() {}, err
	}
	t.holds++
	var once sync.Once
	return func() {
		once.Do(func() {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.holds--
			_ = t.releaseLocked()
		})
	}, nil
}

func (t *Tracker) view(fn func(*bbolt.Tx) error) error {
	db, err := t.acquire()
	if err != nil {
		return err
	}
	defer t.release()
	return db.View(fn)
}

func (t *Tracker) update(fn func(*bbolt.Tx) error) error {
	t.writes.Lock()
	defer t.writes.Unlock()
	db, err := t.acquire()
	if err != nil {
		return err
	}
	defer t.release()
	return db.Update(fn)
}

// ComputeHash computes the SHA-256 hash of a file's content.
func ComputeHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// UpsertFile computes a file's hash and ensures it's in the DB with its current path.
// This repairs broken references automatically if the file was moved.
func (t *Tracker) UpsertFile(ctx context.Context, path string) (string, error) {
	hash, err := ComputeHash(path)
	if err != nil {
		return "", err
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}

	err = t.UpsertRecord(ctx, hash, path, info.ModTime().Unix(), info.Size())
	return hash, err
}

// UpsertRecord directly upserts file metadata and hash without re-reading the file.
func (t *Tracker) UpsertRecord(ctx context.Context, hash, path string, modTime, size int64) error {
	record := FileRecord{
		Hash:         hash,
		Path:         path,
		LastModified: modTime,
		Size:         size,
	}

	data, err := json.Marshal(record)
	if err != nil {
		return err
	}

	return t.update(func(tx *bbolt.Tx) error {
		filesBucket := tx.Bucket(bucketFiles)
		pathsBucket := tx.Bucket(bucketPaths)

		// A path that held another hash is simply re-pointed; the old hash's
		// record stays until re-indexing overwrites it.
		if err := filesBucket.Put([]byte(hash), data); err != nil {
			return err
		}
		if err := pathsBucket.Put([]byte(path), []byte(hash)); err != nil {
			return err
		}
		return nil
	})
}

// BatchUpsertRecords writes multiple file records into the database in a single transaction.
func (t *Tracker) BatchUpsertRecords(ctx context.Context, records []FileRecord) error {
	if len(records) == 0 {
		return nil
	}
	return t.update(func(tx *bbolt.Tx) error {
		filesBucket := tx.Bucket(bucketFiles)
		pathsBucket := tx.Bucket(bucketPaths)

		for _, record := range records {
			data, err := json.Marshal(record)
			if err != nil {
				continue
			}
			if err := filesBucket.Put([]byte(record.Hash), data); err != nil {
				return err
			}
			if err := pathsBucket.Put([]byte(record.Path), []byte(record.Hash)); err != nil {
				return err
			}
		}
		return nil
	})
}

type pathMtime struct {
	path  string
	mtime time.Time
}

// SortFilesByNewest sorts file paths by modification time in descending order (newest first).
func SortFilesByNewest(paths []string) {
	if len(paths) <= 1 {
		return
	}
	items := make([]pathMtime, len(paths))
	for i, p := range paths {
		var mt time.Time
		if fi, err := os.Stat(p); err == nil {
			mt = fi.ModTime()
		}
		items[i] = pathMtime{path: p, mtime: mt}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].mtime.After(items[j].mtime)
	})
	for i, item := range items {
		paths[i] = item.path
	}
}

// GetRecordByPath returns the FileRecord for path, or nil if not tracked.
func (t *Tracker) GetRecordByPath(ctx context.Context, path string) (*FileRecord, error) {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	var record *FileRecord
	err = t.view(func(tx *bbolt.Tx) error {
		pathsBucket := tx.Bucket(bucketPaths)
		if pathsBucket == nil {
			return nil
		}
		hash := pathsBucket.Get([]byte(path))
		if hash == nil && absPath != path {
			hash = pathsBucket.Get([]byte(absPath))
		}
		if hash == nil {
			return nil
		}
		filesBucket := tx.Bucket(bucketFiles)
		if filesBucket == nil {
			return nil
		}
		val := filesBucket.Get(hash)
		if val == nil {
			return nil
		}
		var rec FileRecord
		if err := json.Unmarshal(val, &rec); err != nil {
			return err
		}
		record = &rec
		return nil
	})
	return record, err
}

// ListPathsInDir returns all tracked paths located inside dir.
func (t *Tracker) ListPathsInDir(ctx context.Context, dir string) ([]string, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = filepath.Clean(dir)
	}
	var paths []string
	err = t.view(func(tx *bbolt.Tx) error {
		b := tx.Bucket(bucketPaths)
		if b == nil {
			return nil
		}
		return b.ForEach(func(k, v []byte) error {
			p := string(k)
			absP, err := filepath.Abs(p)
			if err != nil {
				absP = filepath.Clean(p)
			}
			if absP == absDir || strings.HasPrefix(absP, absDir+string(filepath.Separator)) {
				paths = append(paths, p)
			}
			return nil
		})
	})
	return paths, err
}

// RemovePath removes a path from tracking.
func (t *Tracker) RemovePath(ctx context.Context, path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	return t.update(func(tx *bbolt.Tx) error {
		pathsBucket := tx.Bucket(bucketPaths)
		if pathsBucket == nil {
			return nil
		}
		pathsBucket.Delete([]byte(path))
		if absPath != path {
			pathsBucket.Delete([]byte(absPath))
		}
		return nil
	})
}

// normPath cleans p for prefix comparison; on Windows paths compare
// case-insensitively and with a single separator style.
func normPath(p string) string {
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(filepath.ToSlash(p))
	}
	return p
}

// prefixForms returns the normalised forms a stored path may take for prefix:
// as given, and with the directory part resolved through symlinks (a temp dir
// such as /var/folders on macOS is stored either way).
func prefixForms(prefix string) []string {
	forms := []string{normPath(prefix)}
	dir, base := filepath.Split(prefix)
	if dir != "" {
		if rd, err := filepath.EvalSymlinks(dir); err == nil {
			if f := normPath(filepath.Join(rd, base)); f != forms[0] {
				forms = append(forms, f)
			}
		}
	}
	return forms
}

// RemovePathsWithPrefix removes every tracked path that starts with prefix (a
// path prefix, not a directory: "/tmp/gleann_upload_" matches
// "/tmp/gleann_upload_123/a.pdf") and returns how many path entries it removed.
// A file record (hash) goes only when its own path also matches, so a document
// that exists under a real path as well keeps its record. The prefix is
// compared after normalisation: symlinks of its directory are resolved and, on
// Windows, case is ignored.
func (t *Tracker) RemovePathsWithPrefix(ctx context.Context, prefix string) (int, error) {
	if strings.TrimSpace(prefix) == "" {
		return 0, errors.New("empty path prefix")
	}
	forms := prefixForms(prefix)
	match := func(p string) bool {
		np := normPath(p)
		for _, f := range forms {
			if strings.HasPrefix(np, f) {
				return true
			}
		}
		return false
	}
	removed := 0
	err := t.update(func(tx *bbolt.Tx) error {
		paths := tx.Bucket(bucketPaths)
		files := tx.Bucket(bucketFiles)
		if paths == nil || files == nil {
			return nil
		}
		type victim struct{ path, hash []byte }
		var victims []victim
		err := paths.ForEach(func(k, v []byte) error {
			if match(string(k)) {
				victims = append(victims, victim{append([]byte(nil), k...), append([]byte(nil), v...)})
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, v := range victims {
			if err := paths.Delete(v.path); err != nil {
				return err
			}
			removed++
			if raw := files.Get(v.hash); raw != nil {
				var rec FileRecord
				if json.Unmarshal(raw, &rec) == nil && match(rec.Path) {
					if err := files.Delete(v.hash); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("removing paths with prefix: %w", err)
	}
	return removed, nil
}

// DetectChangedFiles compares the given currentFiles (all eligible files currently on disk in dir)
// against the tracker's recorded state. It returns:
// - changed: files that are new or whose content (SHA-256) differs from the recorded hash.
// - deleted: files previously tracked under dir that are no longer present in currentFiles.
// It uses fast mtime and file size heuristics to skip SHA-256 computation for untouched files.
func (t *Tracker) DetectChangedFiles(ctx context.Context, dir string, currentFiles []string) (changed []string, deleted []string, err error) {
	release, err := t.Hold()
	if err != nil {
		return nil, nil, err
	}
	defer release()
	currentMap := make(map[string]bool, len(currentFiles))
	for _, f := range currentFiles {
		absF, err := filepath.Abs(f)
		if err != nil {
			absF = filepath.Clean(f)
		}
		currentMap[absF] = true
	}

	trackedPaths, err := t.ListPathsInDir(ctx, dir)
	if err != nil {
		return nil, nil, fmt.Errorf("list tracked paths: %w", err)
	}

	for _, tp := range trackedPaths {
		absTP, err := filepath.Abs(tp)
		if err != nil {
			absTP = filepath.Clean(tp)
		}
		if !currentMap[absTP] {
			deleted = append(deleted, tp)
		}
	}

	records := make([]*FileRecord, len(currentFiles))
	for i, f := range currentFiles {
		records[i], _ = t.GetRecordByPath(ctx, f)
	}
	release() // hashing below can take minutes

	var touchedRecords []FileRecord
	for i, f := range currentFiles {
		rec := records[i]
		if rec == nil {
			changed = append(changed, f)
			continue
		}

		info, err := os.Stat(f)
		if err != nil {
			continue // skip broken symlinks or unreadable files
		}

		if info.ModTime().Unix() == rec.LastModified && info.Size() == rec.Size {
			continue
		}

		currHash, err := ComputeHash(f)
		if err != nil || currHash != rec.Hash {
			changed = append(changed, f)
		} else {
			touchedRecords = append(touchedRecords, FileRecord{
				Hash:         rec.Hash,
				Path:         f,
				LastModified: info.ModTime().Unix(),
				Size:         info.Size(),
			})
		}
	}

	if len(touchedRecords) > 0 {
		_ = t.BatchUpsertRecords(ctx, touchedRecords)
	}

	SortFilesByNewest(changed)
	return changed, deleted, nil
}

// Close ends the use of the tracker; operations that still run finish first.
func (t *Tracker) Close() error {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil
	}
	t.closed = true
	pinned := t.pinned
	t.mu.Unlock()
	if pinned {
		return t.release()
	}
	return nil
}
