package main

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// watchUntil runs `index watch w` until cond holds, and reports whether it did
// within 30 seconds.
func (e *cliEnv) watchUntil(t *testing.T, onReady func(), cond func() bool) (cliResult, bool) {
	t.Helper()
	orig, origReady := watchNotify, watchReady
	defer func() { watchNotify, watchReady = orig, origReady }()
	ready := make(chan struct{})
	watchReady = func() { close(ready) }
	met := make(chan bool, 1)
	watchNotify = func(stop chan<- os.Signal) {
		go func() {
			<-ready
			if onReady != nil {
				onReady()
			}
			ok := false
			for end := time.Now().Add(30 * time.Second); !ok && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
				ok = cond()
			}
			met <- ok
			stop <- os.Interrupt
		}()
	}
	r := e.run("index", "watch", "w", "--docs", e.Docs, "--interval", "1")
	return r, <-met
}

func (e *cliEnv) setEmbed(fail bool, hook func()) {
	e.Ollama.mu.Lock()
	defer e.Ollama.mu.Unlock()
	e.Ollama.failEmb, e.Ollama.onEmbed = fail, hook
	e.Ollama.embStatus = http.StatusBadRequest // not repeated by the embedder itself
}

// indexed reports whether index w holds passages of the file rel that
// have the content it has now.
func (e *cliEnv) indexed(rel string) bool {
	m, err := gleann.LoadIndexManifest(e.IndexDir, "w")
	if err != nil || m == nil {
		return false
	}
	diff, _, err := gleann.QuickDiffDirectory(m, e.Docs, []string{filepath.Join(e.Docs, filepath.FromSlash(rel))})
	return err == nil && len(diff.Added)+len(diff.Modified) == 0
}

// A file that is edited while the first build runs is indexed after it.
func TestWatchSeesEditDuringInitialBuild(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	var once sync.Once
	e.setEmbed(false, func() { // the files have been read by now
		once.Do(func() { e.write("docs/guide.md", "# Guide\n\nWritten while the build was running.\n") })
	})
	r, ok := e.watchUntil(t, nil, func() bool { return e.indexed("docs/guide.md") })
	wantExit(t, r, 0)
	if !ok {
		t.Errorf("the edit is not in the index:\n%s\n%s", r.Out, r.Err)
	}
}

// Changes that could not be embedded are tried again without another change.
func TestWatchRetriesFailedUpdate(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	e.build("w")
	var once sync.Once
	r, ok := e.watchUntil(t, func() {
		e.setEmbed(true, func() {
			once.Do(func() { time.AfterFunc(time.Second, func() { e.setEmbed(false, nil) }) })
		})
		e.write("docs/guide.md", "# Guide\n\nWritten while the server was down.\n")
	}, func() bool { return e.indexed("docs/guide.md") })
	wantExit(t, r, 0)
	mustContain(t, "failure", r.Err, "will try again")
	if !ok {
		t.Errorf("the change is not in the index:\n%s\n%s", r.Out, r.Err)
	}
}

// So is a first build that failed.
func TestWatchRetriesFailedBuild(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	e.setEmbed(true, nil)
	r, ok := e.watchUntil(t, func() { e.setEmbed(false, nil) }, func() bool {
		meta, err := gleann.GetIndexMeta(e.IndexDir, "w")
		return err == nil && meta.VectorReady
	})
	wantExit(t, r, 0)
	if !ok {
		t.Errorf("no index was built:\n%s\n%s", r.Out, r.Err)
	}
}

// A signal ends the first build, which can take long, and not only the
// waiting for changes after it.
func TestWatchStopsDuringInitialBuild(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()
	orig := watchNotify
	t.Cleanup(func() { watchNotify = orig })
	embedding, release := make(chan struct{}), make(chan struct{})
	var once, releaseOnce sync.Once
	free := func() { releaseOnce.Do(func() { close(release) }) }
	e.setEmbed(false, func() {
		once.Do(func() { close(embedding) })
		<-release
	})
	watchNotify = func(stop chan<- os.Signal) {
		go func() { <-embedding; stop <- os.Interrupt }()
	}
	guard := time.AfterFunc(15*time.Second, free) // lets a build that goes on finish
	defer free()
	r := e.run("index", "watch", "w", "--docs", e.Docs)
	if !guard.Stop() {
		t.Error("the signal did not end the build")
	}
	wantExit(t, r, 0)
	mustContain(t, "stop", r.Out, "Stopping watcher...")
}
