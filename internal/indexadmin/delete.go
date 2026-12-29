// Package indexadmin holds the index lifecycle operations shared by the REST
// server and the MCP server (delete and single-file upload).
package indexadmin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ErrBusy marks a delete refused because a sync or another writer holds the
// index lock (or has not stopped yet).
var ErrBusy = errors.New("index busy")

const (
	removeIndexTimeout = 5 * time.Second
	deleteLockTimeout  = 30 * time.Second
)

// DeleteHooks lets each surface wire its own cache, watcher and telemetry
// around the shared deletion transaction.
type DeleteHooks struct {
	// StopWatch stops auto-watching and waits for an in-flight sync to stop.
	// The returned restore function puts the watch back when the delete does
	// not happen.
	StopWatch func(ctx context.Context) (restore func(), err error)
	// Authorize, when set, runs under the index lock before anything is removed;
	// an error stops the delete with the index untouched and is returned as is.
	// The index may have changed hands since the caller's own check.
	Authorize func() error
	// MarkDeleting marks the index as being deleted so new searches see 404;
	// the returned function clears the mark.
	MarkDeleting func() func()
	// BeforeRemove runs after the lock is taken and before cached handles are
	// invalidated (tests use it to hold the delete open).
	BeforeRemove func()
	// Invalidate drops cached searchers/graph handles for the index.
	Invalidate func()
}

// DeleteIndex removes an index using the same lock, watcher and cache
// lifecycle as DELETE /api/indexes/{name}. existed is false when the index
// directory is absent (no error).
func DeleteIndex(ctx context.Context, indexDir, name string, hooks DeleteHooks) (existed bool, err error) {
	if err := gleann.ValidateName(name); err != nil {
		return false, err
	}
	if _, statErr := os.Lstat(filepath.Join(indexDir, name)); statErr != nil {
		if os.IsNotExist(statErr) {
			return false, nil
		}
		return false, fmt.Errorf("stat index directory: %w", statErr)
	}
	existed = true

	deleted := false
	if hooks.StopWatch != nil {
		restore, werr := hooks.StopWatch(ctx)
		if restore != nil {
			defer func() {
				if !deleted {
					restore()
				}
			}()
		}
		if werr != nil {
			return existed, fmt.Errorf("%w: %v", ErrBusy, werr)
		}
	}

	lctx, cancel := context.WithTimeout(ctx, deleteLockTimeout)
	release, lerr := indexing.LockIndexRemovable(lctx, indexDir, name)
	waited := lctx.Err() != nil
	cancel()
	if lerr != nil && !waited && !errors.Is(lerr, indexing.ErrIndexLocked) {
		return existed, lerr
	}
	if lerr != nil {
		return existed, fmt.Errorf("%w: %v", ErrBusy, lerr)
	}
	if hooks.Authorize != nil {
		if aerr := hooks.Authorize(); aerr != nil {
			// Taking the lock of an index that is gone created its lock file.
			_, serr := os.Lstat(filepath.Join(indexDir, name))
			release(os.IsNotExist(serr))
			return existed, aerr
		}
	}
	if hooks.MarkDeleting != nil {
		if unmark := hooks.MarkDeleting(); unmark != nil {
			defer unmark()
		}
	}
	if hooks.BeforeRemove != nil {
		hooks.BeforeRemove()
	}
	if hooks.Invalidate != nil {
		hooks.Invalidate()
	}

	err = removeIndexRetrying(indexDir, name, hooks.Invalidate)
	release(err == nil)
	if hooks.Invalidate != nil {
		hooks.Invalidate()
	}
	if err != nil {
		return existed, err
	}
	deleted = true
	return existed, nil
}

func removeIndexRetrying(indexDir, name string, invalidate func()) error {
	deadline := time.Now().Add(removeIndexTimeout)
	for {
		err := gleann.RemoveIndexKeepingLock(indexDir, name)
		if err == nil || errors.Is(err, gleann.ErrNotAnIndex) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(25 * time.Millisecond)
		if invalidate != nil {
			invalidate()
		}
	}
}
