//go:build !windows

package main

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/modelcatalog"
)

// kill and a closed terminal cancel a download as Ctrl-C does; a gleann that
// just died left a partial file of several GB behind.
func TestModelsDownloadCancelledBySignals(t *testing.T) {
	e := newCLIEnv(t)
	orig := downloadModel
	t.Cleanup(func() { downloadModel = orig })
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		cancelled := false
		downloadModel = func(ctx context.Context, _ modelcatalog.Entry, _ func(done, total int64)) error {
			if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				cancelled = true
				return ctx.Err()
			case <-time.After(10 * time.Second):
				return errors.New("not cancelled")
			}
		}
		r := e.run("models", "download", modelcatalog.All()[0].ID)
		wantExit(t, r, 1)
		if !cancelled {
			t.Errorf("%s did not cancel the download: %s", sig, r.Err)
		}
	}
}
