package indexadmin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// UploadTempPrefix names the temporary folder of one upload build.
const UploadTempPrefix = indexing.UploadDirPrefix

// DefaultUploadRetryAfter is the default Retry-After (seconds) when a
// document plugin is unavailable.
const DefaultUploadRetryAfter = 5

// UploadErrorKind classifies an upload failure for both HTTP status mapping
// and machine-readable MCP error codes.
type UploadErrorKind string

const (
	UploadErrInvalidName       UploadErrorKind = "invalid_name"
	UploadErrInvalidFilename   UploadErrorKind = "invalid_filename"
	UploadErrAlreadyExists     UploadErrorKind = "already_exists"
	UploadErrNoText            UploadErrorKind = "no_text"
	UploadErrUnsupportedFormat UploadErrorKind = "unsupported_format"
	UploadErrPluginBusy        UploadErrorKind = "plugin_busy"
	UploadErrBusy              UploadErrorKind = "busy"
	UploadErrExtractFailed     UploadErrorKind = "extract_failed"
	UploadErrTooLarge          UploadErrorKind = "too_large"
	UploadErrCanceled          UploadErrorKind = "canceled"
	UploadErrInternal          UploadErrorKind = "internal"
)

// UploadError is a safe, classified upload error. Message contains no local
// paths and is suitable for a client; Err keeps the underlying cause for the
// server log.
type UploadError struct {
	Kind        UploadErrorKind
	Message     string
	Stage       string // internal error stage label ("failed to save file", ...)
	RetryAfterS int
	Err         error
}

func (e *UploadError) Error() string { return e.Message }
func (e *UploadError) Unwrap() error { return e.Err }

// UploadHooks wires surface-specific cache invalidation and request claims
// around the shared upload build.
type UploadHooks struct {
	BeforeBuild   func()
	BeforeDiscard func()
	BeforeCommit  func() error
	Invalidate    func()
}

// UploadRequest is one file to index as a new index.
type UploadRequest struct {
	IndexDir   string
	Index      string
	SourceName string
	Content    io.Reader
	Config     gleann.Config
	Embedder   gleann.EmbeddingComputer
	Tags       []string
	MaxBytes   int64 // 0 = no additional limit (REST multipart limit applies)
	Hooks      UploadHooks
}

// UploadResult describes the newly created index.
type UploadResult struct {
	Index    string `json:"index"`
	Source   string `json:"source"`
	Bytes    int64  `json:"bytes"`
	Passages int    `json:"passages"`
	Sections int    `json:"sections"`
}

// SanitizeUploadFilename reduces a client-supplied file name to a safe base
// name using the same rule as the REST upload route.
func SanitizeUploadFilename(name string) (string, bool) {
	fileName := path.Base(path.Clean("/" + strings.ReplaceAll(name, `\`, "/")))
	if fileName == "" || fileName == "." || fileName == ".." || fileName == "/" {
		return "", false
	}
	return shortFileName(fileName), true
}

// maxFileNameBytes is the longest file name that Linux and most file systems take.
// Windows counts letters: a name of 200 letters with Turkish ones in it can be longer.
const maxFileNameBytes = 255

// shortFileName cuts the end of a name that is too long to be written, not its extension.
func shortFileName(name string) string {
	if len(name) <= maxFileNameBytes {
		return name
	}
	ext := path.Ext(name)
	if len(ext) > 20 { // a dot somewhere in a long name
		ext = ""
	}
	stem := name[:maxFileNameBytes-len(ext)]
	for !utf8.ValidString(stem) {
		stem = stem[:len(stem)-1]
	}
	return strings.TrimSpace(stem) + ext
}

// UploadFile copies Content to a temp directory containing only that file and
// builds a new index with the same strict/new-index-only lifecycle as the
// REST upload route.
func UploadFile(ctx context.Context, req UploadRequest) (UploadResult, error) {
	if err := gleann.ValidateName(req.Index); err != nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInvalidName, Message: "invalid index name: " + err.Error(), Err: err}
	}
	if err := gleann.CheckNewIndexName(req.IndexDir, req.Index); err != nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInvalidName, Message: "invalid index name: " + err.Error(), Err: err}
	}
	fileName, ok := SanitizeUploadFilename(req.SourceName)
	if !ok {
		return UploadResult{}, &UploadError{Kind: UploadErrInvalidFilename, Message: "invalid file name"}
	}
	if req.Content == nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInvalidFilename, Message: "invalid file upload"}
	}
	if meta, err := gleann.GetIndexMeta(req.IndexDir, req.Index); err == nil && meta.NumPassages > 0 && !indexing.LeftByUpload(meta) {
		return UploadResult{}, &UploadError{
			Kind:    UploadErrAlreadyExists,
			Message: fmt.Sprintf("index %q already has %d passages; uploading would replace them. Upload into a new index name, or add the file to the index's source directory and run sync", req.Index, meta.NumPassages),
		}
	}
	if req.Hooks.BeforeBuild != nil {
		req.Hooks.BeforeBuild()
	}
	tmpDir, err := os.MkdirTemp("", UploadTempPrefix+"*")
	if err != nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInternal, Stage: "failed to create temp dir", Err: err}
	}
	defer os.RemoveAll(tmpDir)

	destPath := filepath.Join(tmpDir, fileName)
	dest, err := os.Create(destPath)
	if err != nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInternal, Stage: "failed to save file", Err: err}
	}
	reader := req.Content
	if req.MaxBytes > 0 {
		reader = io.LimitReader(reader, req.MaxBytes+1)
	}
	nBytes, err := io.Copy(dest, reader)
	if err != nil {
		dest.Close()
		return UploadResult{}, &UploadError{Kind: UploadErrInternal, Stage: "failed to save file", Err: err}
	}
	if req.MaxBytes > 0 && nBytes > req.MaxBytes {
		dest.Close()
		return UploadResult{}, &UploadError{
			Kind:    UploadErrTooLarge,
			Message: fmt.Sprintf("file exceeds the maximum upload size of %d bytes", req.MaxBytes),
		}
	}
	if err := dest.Close(); err != nil {
		return UploadResult{}, &UploadError{Kind: UploadErrInternal, Stage: "failed to save file", Err: err}
	}

	opts := indexing.BuildOptions{
		Options: indexing.Options{Config: req.Config, Embedder: req.Embedder},
		Name:    req.Index,
		DocsDir: tmpDir,
		Tags:    req.Tags,
	}
	opts.NoTracker = true
	opts.NoEmbeddingDiskCache = true
	opts.StrictReads = true
	opts.JustWritten = true
	opts.NewIndexOnly = true
	opts.BeforeDiscard = req.Hooks.BeforeDiscard
	opts.BeforeCommit = req.Hooks.BeforeCommit
	var out bytes.Buffer
	opts.Stdout = &out
	opts.Stderr = &out

	_, errBuild := indexing.Build(ctx, opts)
	if errBuild != nil {
		if req.Hooks.Invalidate != nil {
			req.Hooks.Invalidate()
		}
		if ctx.Err() != nil {
			ue := &UploadError{Kind: UploadErrCanceled, Message: "upload canceled", Err: errBuild}
			if errors.Is(errBuild, indexing.ErrIndexLeftBehind) {
				ue.Message = "the upload did not finish in time and was cancelled, but a partly built index could not be removed"
			}
			return UploadResult{}, ue
		}
		if errors.Is(errBuild, indexing.ErrNoDocuments) {
			ue := classifyNoDocuments(fileName, destPath, nBytes)
			return UploadResult{}, ue
		}
		return UploadResult{}, classifyUploadBuildError(fileName, errBuild)
	}
	if req.Hooks.Invalidate != nil {
		req.Hooks.Invalidate()
	}
	res := UploadResult{Index: req.Index, Source: fileName, Bytes: nBytes}
	if meta, err := gleann.GetIndexMeta(req.IndexDir, req.Index); err == nil {
		res.Passages = meta.NumPassages
	}
	if sections, err := gleann.ListStoredSections(ctx, req.IndexDir, req.Index, gleann.MaxPassageListLimit, 0); err == nil {
		res.Sections = len(sections)
	}
	return res, nil
}

func classifyUploadBuildError(fileName string, err error) *UploadError {
	var statusErr *gleann.PluginStatusError
	if errors.As(err, &statusErr) {
		if pluginStatusIsTransient(statusErr.StatusCode) {
			return &UploadError{
				Kind:        UploadErrPluginBusy,
				Message:     fmt.Sprintf("plugin %s is unavailable: %s", statusErr.Plugin, statusErr.Message),
				RetryAfterS: RetryAfterSeconds(statusErr.RetryAfter, time.Now()),
				Err:         err,
			}
		}
		return &UploadError{
			Kind:    UploadErrExtractFailed,
			Message: fmt.Sprintf("plugin %s could not read %s: %s", statusErr.Plugin, fileName, stripAbsPaths(statusErr.Message)),
			Err:     err,
		}
	}
	if errors.Is(err, indexing.ErrDamagedFile) {
		return &UploadError{
			Kind:    UploadErrExtractFailed,
			Message: fmt.Sprintf("could not read %s: %v", fileName, indexing.ErrDamagedFile),
			Err:     err,
		}
	}
	if errors.Is(err, gleann.ErrPluginUnavailable) {
		msg := "document plugin unavailable"
		var un *gleann.PluginUnavailableError
		if errors.As(err, &un) {
			msg = un.Describe()
		}
		return &UploadError{
			Kind:        UploadErrPluginBusy,
			Message:     msg,
			RetryAfterS: DefaultUploadRetryAfter,
			Err:         err,
		}
	}
	if errors.Is(err, indexing.ErrIndexExists) {
		return &UploadError{
			Kind:    UploadErrAlreadyExists,
			Message: "the index already has passages; uploading would replace them. Upload into a new index name, or add the file to the index's source directory and run sync",
			Err:     err,
		}
	}
	if errors.Is(err, indexing.ErrIndexLocked) || gleann.IsStoreBusy(err) {
		return &UploadError{
			Kind:        UploadErrBusy,
			Message:     "index is busy (a build or sync holds its lock), retry shortly",
			RetryAfterS: DefaultUploadRetryAfter,
			Err:         err,
		}
	}
	return &UploadError{Kind: UploadErrInternal, Stage: "failed to index file", Err: err}
}

func classifyNoDocuments(fileName, destPath string, nBytes int64) *UploadError {
	if nBytes == 0 {
		return &UploadError{Kind: UploadErrNoText, Message: "the file has no text to index"}
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	if c := gleann.DocumentCategory(fileName); c == gleann.DocCategoryPDF || c == gleann.DocCategoryOffice && gleann.NewNativeExtractor().CanHandle(ext) {
		return &UploadError{Kind: UploadErrNoText, Message: "the file has no text to index; if it is a scan, the document plugin reads it: gleann plugin install gleann-plugin-docs"}
	}
	if ext != "" && (indexing.IsCodeExtension(ext) || indexing.IsOfficeDocExtension(ext) || isPlainTextExt(ext)) {
		return &UploadError{Kind: UploadErrNoText, Message: "the file has no text to index"}
	}
	if ext == "" && !fileLooksBinary(destPath) {
		return &UploadError{Kind: UploadErrNoText, Message: "the file has no text to index"}
	}
	if ext == "" {
		return &UploadError{Kind: UploadErrUnsupportedFormat, Message: "unsupported file type: the file name has no extension"}
	}
	return &UploadError{Kind: UploadErrUnsupportedFormat, Message: fmt.Sprintf("unsupported file type %s", ext)}
}

func pluginStatusIsTransient(code int) bool {
	switch code {
	case http.StatusServiceUnavailable, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// RetryAfterSeconds parses a Retry-After header value (delta seconds or HTTP
// date), clamped to 1..300, defaulting to 5.
func RetryAfterSeconds(v string, now time.Time) int {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return DefaultUploadRetryAfter
	}
	if n, err := strconv.Atoi(v); err == nil && !strings.HasPrefix(v, "+") {
		return min(max(n, 1), 300)
	}
	if t, err := http.ParseTime(v); err == nil {
		secs := int(t.Sub(now).Round(time.Second) / time.Second)
		return min(max(secs, 1), 300)
	}
	return DefaultUploadRetryAfter
}

func isPlainTextExt(ext string) bool {
	switch ext {
	case ".txt", ".md", ".markdown", ".rst", ".csv", ".tsv", ".json", ".yaml", ".yml", ".toml", ".xml", ".html", ".htm", ".log":
		return true
	}
	return false
}

func fileLooksBinary(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return true
	}
	defer f.Close()
	var buf [8192]byte
	n, _ := f.Read(buf[:])
	for _, b := range buf[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}

var absPathRE = regexp.MustCompile(`(^|[\s"'(=])(?:[A-Za-z]:\\|/)(?:[^\s"'<>:;,()\[\]{}]+[/\\])+([^\s"'<>:;,()\[\]{}/\\]*)`)

func stripAbsPaths(s string) string {
	return absPathRE.ReplaceAllString(s, "$1$2")
}
