package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// uploadTempPrefix names the temporary folder of each upload build.
const uploadTempPrefix = "gleann_upload_"

// uploadExtraTime is how much longer than the build limit an upload may run:
// it can wait for its document plugin to start (see uploadStartBudget). The
// start timeout is read per request, so a change applies to the next upload.
func (s *Server) uploadExtraTime(path string) time.Duration {
	if !strings.HasSuffix(path, "/upload") && path != "/mcp" {
		return 0
	}
	return uploadStartBudget(gleann.ResolvePluginStartTimeout(s.cfg().PluginStartTimeout))
}

// uploadWriteWindow is how long the response of an upload may take to be
// written: the listener's rule (at least 30 minutes, else the build limit plus
// the start budget plus 5 minutes) with the live start timeout.
func (s *Server) uploadWriteWindow(path string) time.Duration {
	return globalTimeouts.httpWriteTimeout(s.uploadExtraTime(path))
}

// uploadRetryAfter is the Retry-After (seconds) of a 503 that gleann itself
// answers for an unavailable document plugin.
const uploadRetryAfter = "5"

// uploadRetryAfterValue returns the Retry-After to send for a plugin's own
// value: delta-seconds clamped to 1..300, or an HTTP-date turned into
// delta-seconds the same way; anything else (and a missing value) is the
// default.
func uploadRetryAfterValue(v string, now time.Time) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return uploadRetryAfter
	}
	if n, err := strconv.Atoi(v); err == nil && !strings.HasPrefix(v, "+") {
		return strconv.Itoa(min(max(n, 1), 300))
	}
	if t, err := http.ParseTime(v); err == nil {
		secs := int(t.Sub(now).Round(time.Second) / time.Second)
		return strconv.Itoa(min(max(secs, 1), 300))
	}
	return uploadRetryAfter
}

// handleUpload handles binary and text file uploads via multipart form data.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	// The write deadline follows the live plugin_start_timeout: the listener's
	// fixed WriteTimeout (computed at start) must not cut the response of an
	// upload that is allowed to wait for its plugin. Not every writer can
	// (tests): then the listener's deadline stays.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.uploadWriteWindow(r.URL.Path)))

	errID := newErrorID()
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if err := s.checkClientTarget(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// If the index already exists (or its metadata is unreadable), enforce
	// access control before touching the multipart body so forbidden probes
	// always receive the same 403 response.
	if _, metaErr := gleann.GetIndexMeta(s.cfg().IndexDir, name); !indexMissing(metaErr) {
		if s.denyIndexAccess(w, r, name) {
			return
		}
	}

	uploadLimit := maxUploadBytes()
	if uploadLimit > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, uploadLimit+uploadFramingOverhead)
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "uploaded file exceeds size limit")
			return
		}
		if len(allowedTags()) > 0 {
			writeError(w, http.StatusForbidden, errIndexForbidden(name).Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid file upload")
		return
	}
	defer file.Close()

	var uploadTags []string
	if r.MultipartForm != nil {
		for _, raw := range r.MultipartForm.Value["tags"] {
			for _, part := range strings.Split(raw, ",") {
				if t := strings.TrimSpace(part); t != "" {
					uploadTags = append(uploadTags, t)
				}
			}
		}
	}
	uploadTags = gleann.NormalizeTags(uploadTags)
	if len(uploadTags) > 0 {
		if err := checkRequestedTags(uploadTags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	if err := s.checkIndexCreateAccess(r, name, uploadTags); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	buildCtx, cancelBuild := context.WithCancel(s.lifetime())
	defer cancelBuild()
	stopWatch := context.AfterFunc(r.Context(), cancelBuild)
	defer stopWatch()

	res, errUpload := indexadmin.UploadFile(buildCtx, indexadmin.UploadRequest{
		IndexDir:   s.cfg().IndexDir,
		Index:      name,
		SourceName: header.Filename,
		Content:    file,
		Config:     s.cfg(),
		Tags:       uploadTags,
		MaxBytes:   uploadLimit,
		Hooks: indexadmin.UploadHooks{
			BeforeBuild: func() {
				if s.graphPool != nil {
					for _, n := range []string{name, name + "-code", name + "-docs"} {
						s.graphPool.close(n)
					}
				}
			},
			BeforeDiscard: func() {
				s.invalidateSearcher(name)
				if s.graphPool != nil {
					s.graphPool.close(name)
				}
			},
			BeforeCommit: func() error {
				if !claimResponse(r.Context(), w) {
					return fmt.Errorf("the request ended before the upload was committed: %w", context.Cause(r.Context()))
				}
				return nil
			},
			Invalidate: func() { s.invalidateSearcher(name) },
		},
	})
	if errUpload != nil {
		var ue *indexadmin.UploadError
		if !errors.As(errUpload, &ue) {
			writeInternalError(w, http.StatusInternalServerError, "failed to index file", errUpload)
			return
		}
		log.Printf("handleUpload error %s: index build for %q failed: %v", errID, name, ue.Err)
		switch ue.Kind {
		case indexadmin.UploadErrInvalidName, indexadmin.UploadErrInvalidFilename:
			writeError(w, http.StatusBadRequest, ue.Message)
		case indexadmin.UploadErrAlreadyExists:
			writeError(w, http.StatusConflict, ue.Message)
		case indexadmin.UploadErrNoText:
			writeError(w, http.StatusUnprocessableEntity, ue.Message)
		case indexadmin.UploadErrUnsupportedFormat:
			writeError(w, http.StatusUnsupportedMediaType, ue.Message)
		case indexadmin.UploadErrPluginBusy:
			w.Header().Set("Retry-After", strconv.Itoa(ue.RetryAfterS))
			writeError(w, http.StatusServiceUnavailable, ue.Message)
		case indexadmin.UploadErrExtractFailed:
			writeError(w, http.StatusUnprocessableEntity, ue.Message)
		case indexadmin.UploadErrBusy:
			w.Header().Set("Retry-After", strconv.Itoa(ue.RetryAfterS))
			writeError(w, http.StatusServiceUnavailable, ue.Message)
		case indexadmin.UploadErrTooLarge:
			writeError(w, http.StatusRequestEntityTooLarge, ue.Message)
		case indexadmin.UploadErrCanceled:
			if errors.Is(ue.Err, indexing.ErrIndexLeftBehind) {
				writeError(w, http.StatusGatewayTimeout, "the upload did not finish in time and was cancelled, but a partly built index could not be removed (error id "+errID+", see the server log). If the index directory holds files gleann did not write, remove them by hand; otherwise delete the index. Then upload again")
				return
			}
			writeError(w, http.StatusGatewayTimeout, "the upload did not finish in time and was cancelled; no index was created, you can upload again")
		default:
			writeInternalError(w, http.StatusInternalServerError, ue.Stage, ue.Err)
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "indexed", "file": res.Source})
}
