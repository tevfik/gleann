// Package modelcatalog lists the local GGUF models gleann can download
// (models.json, embedded) and downloads them into ~/.gleann/models. The web
// UI (through the settings.Catalog contract), `gleann setup` and
// `gleann models` all read this one list.
package modelcatalog

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tevfik/gleann/modules/settings"
	"github.com/tevfik/gleann/pkg/configpath"
)

//go:embed models.json
var modelsJSON []byte

// Kinds of models.
const (
	Embedding = "embedding"
	LLM       = "llm"
	Reranker  = "reranker"
)

// Entry is one downloadable model.
type Entry struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	File   string `json:"file"`
	URL    string `json:"url"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	// Note tells the user when to pick this model (speed, quality, languages).
	Note string `json:"note,omitempty"`
	// Pooler, when set, is appended to the downloaded GGUF (see Pooler);
	// Bytes and SHA256 then describe the download, Pooler.Bytes the result.
	Pooler *Pooler `json:"pooler,omitempty"`
}

// finalBytes is the expected size of the installed file.
func (e Entry) finalBytes() int64 {
	if e.Pooler != nil {
		return e.Pooler.Bytes
	}
	return e.Bytes
}

// All returns every catalog entry.
func All() []Entry {
	var doc struct {
		Models []Entry `json:"models"`
	}
	if err := json.Unmarshal(modelsJSON, &doc); err != nil {
		panic("modelcatalog: models.json: " + err.Error())
	}
	return doc.Models
}

// OfKind returns the entries of one kind (Embedding, LLM or Reranker).
func OfKind(kind string) []Entry {
	var out []Entry
	for _, e := range All() {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// Find returns the entry with the given id or file name (case-insensitive),
// or one whose file a path names.
func Find(name string) (Entry, bool) {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	for _, e := range All() {
		if strings.EqualFold(e.ID, name) || strings.ToLower(e.File) == base {
			return e, true
		}
	}
	return Entry{}, false
}

// Dir is where models are stored: <config dir>/models (~/.gleann/models by
// default, or $GLEANN_CONFIG_DIR/models; see configpath.ModelsDir).
func Dir() string {
	return configpath.ModelsDir()
}

// Path is where an entry's file is stored.
func (e Entry) Path() string { return filepath.Join(Dir(), e.File) }

// Installed reports whether the file is on disk with its catalog size.
func (e Entry) Installed() bool {
	fi, err := os.Stat(e.Path())
	return err == nil && (e.finalBytes() == 0 || fi.Size() == e.finalBytes())
}

// createTemp creates the unique temp file of a download; a seam so tests can
// make it fail on every OS (directory permissions do not block file creation
// on Windows).
var createTemp = os.CreateTemp

// logf reports non-fatal catalogue problems; a seam so tests can capture it.
var logf = log.Printf

// client has no overall timeout (multi-GB files) but bounds connection setup.
var client = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: 60 * time.Second,
	TLSHandshakeTimeout:   30 * time.Second,
}}

// stallTimeout ends a download whose server keeps the connection open but
// sends nothing more; a seam for tests.
var stallTimeout = 2 * time.Minute

// errStalled is the cause of a download ended by stallTimeout.
var errStalled = errors.New("the server stopped sending data")

// stalePartAge is how long nothing was written to a partial file that no
// process works on any more: a running download fails after stallTimeout.
const stalePartAge = time.Hour

// removeStaleParts deletes the partial downloads that a killed gleann left in
// Dir. They are never continued and can be several GB each.
func removeStaleParts() {
	for _, pattern := range []string{"*.part", "*.part.pooler"} {
		files, _ := filepath.Glob(filepath.Join(Dir(), pattern))
		for _, f := range files {
			if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() && time.Since(fi.ModTime()) > stalePartAge {
				_ = os.Remove(f)
			}
		}
	}
}

// Download fetches an entry into Dir, checking its size and sha256. It
// writes to a .part file first, so an interrupted download never leaves a
// truncated model under the real name. The temp file is unique per call and
// is renamed into place only after size and sha256 check out, so concurrent
// downloads of one model end with one valid file.
func Download(ctx context.Context, e Entry, progress func(done, total int64)) error {
	if e.Installed() {
		return nil
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	removeStaleParts()
	dctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, e.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "gleann")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", e.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d from %s", e.Name, resp.StatusCode, e.URL)
	}
	total := resp.ContentLength
	if total <= 0 {
		total = e.Bytes
	}

	// A unique temp name per download: two processes fetching the same model
	// (serve and a CLI command) must not truncate each other's partial file.
	f, err := createTemp(Dir(), e.File+".*.part")
	if err != nil {
		return err
	}
	part := f.Name()
	h := sha256.New()
	stall := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	pw := &progressWriter{total: total, report: progress, stall: stall}
	_, err = io.Copy(io.MultiWriter(f, h, pw), resp.Body)
	stall.Stop()
	if err != nil && errors.Is(context.Cause(dctx), errStalled) {
		err = fmt.Errorf("%w for %s", errStalled, stallTimeout)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && e.Bytes > 0 && pw.done != e.Bytes {
		err = fmt.Errorf("got %d bytes, want %d", pw.done, e.Bytes)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); err == nil && e.SHA256 != "" && sum != e.SHA256 {
		err = fmt.Errorf("checksum mismatch (got %s, want %s)", sum, e.SHA256)
	}
	if err == nil && e.Pooler != nil {
		err = addPoolerTo(ctx, e, part)
	}
	if err != nil {
		_ = os.Remove(part)
		return fmt.Errorf("download %s: %w", e.Name, err)
	}
	// Another process may have installed the model while this one downloaded.
	// If the file there is complete and has the right checksum, keep it and
	// discard this copy; otherwise the verified copy replaces it atomically.
	if e.Installed() && sameChecksum(e) {
		_ = os.Remove(part)
		return nil
	}
	if err := os.Rename(part, e.Path()); err != nil {
		_ = os.Remove(part)
		// Windows refuses to replace a file another process just opened; a
		// complete, verified model that is there anyway is a success.
		if e.Installed() && sameChecksum(e) {
			return nil
		}
		return err
	}
	return nil
}

// sameChecksum reports whether the installed file matches the catalogue
// checksum. A pooler entry's installed file differs from the download, so it
// is compared with Pooler.SHA256; without one the size check in Installed is
// all there is.
func sameChecksum(e Entry) bool {
	want := e.SHA256
	if e.Pooler != nil {
		want = e.Pooler.SHA256
	}
	if want == "" {
		return true
	}
	got, err := fileSHA256(e.Path())
	return err == nil && got == want
}

// fileSHA256 returns the hex SHA-256 of the file at path.
func fileSHA256(path string) (string, error) {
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

// addPoolerTo replaces the downloaded GGUF at path with a copy that has the
// entry's pooler tensors appended.
func addPoolerTo(ctx context.Context, e Entry, path string) error {
	w, b, err := fetchPooler(ctx, *e.Pooler)
	if err != nil {
		return fmt.Errorf("pooler: %w", err)
	}
	tmp := path + ".pooler"
	if err := AddPooler(path, tmp, w, b); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("pooler: %w", err)
	}
	fi, err := os.Stat(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("pooler: %w", err)
	}
	if e.Pooler.Bytes > 0 && fi.Size() != e.Pooler.Bytes {
		_ = os.Remove(tmp)
		return fmt.Errorf("pooler: patched file has %d bytes, want %d", fi.Size(), e.Pooler.Bytes)
	}
	if want := e.Pooler.SHA256; want != "" {
		got, err := fileSHA256(tmp)
		if err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("pooler: %w", err)
		}
		if got != want {
			_ = os.Remove(tmp)
			return fmt.Errorf("pooler: patched file checksum mismatch (got %s, want %s)", got, want)
		}
	} else {
		logf("warning: %s has no checksum for the patched file, only its size (%d bytes) is verified", e.ID, e.Pooler.Bytes)
	}
	return os.Rename(tmp, path)
}

type progressWriter struct {
	done, total int64
	last        time.Time
	stall       *time.Timer // restarted by every write
	report      func(done, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if p.stall != nil {
		p.stall.Reset(stallTimeout)
	}
	if p.report != nil && (time.Since(p.last) > 250*time.Millisecond || p.done == p.total) {
		p.last = time.Now()
		p.report(p.done, p.total)
	}
	return len(b), nil
}

var kindGroup = map[string]string{Embedding: "Embedding models", LLM: "LLMs", Reranker: "Rerankers"}

// Catalog exposes the entries under the settings.Catalog contract
// (GET/POST), for the web UI. A model's Value is its file name.
func Catalog() *settings.Catalog {
	return &settings.Catalog{
		List: func() []settings.Model {
			var out []settings.Model
			for _, e := range All() {
				out = append(out, settings.Model{
					ID: e.ID, Name: e.Name, Group: kindGroup[e.Kind], Size: settings.HumanSize(e.Bytes),
					Note: e.Note, Value: e.File, Installed: e.Installed(),
				})
			}
			return out
		},
		Download: func(ctx context.Context, id string, report func(settings.Progress)) error {
			e, ok := Find(id)
			if !ok {
				return fmt.Errorf("unknown model %q", id)
			}
			return Download(ctx, e, func(done, total int64) {
				report(settings.Progress{Done: done, Total: total})
			})
		},
	}
}
