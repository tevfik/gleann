package mcp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/gleann"
)

const defaultMaxUploadBytes int64 = 64 << 20

type indexDeletePayload struct {
	Deleted bool `json:"deleted"`
	Existed bool `json:"existed"`
}

func (s *Server) effectiveMaxUploadBytes() int64 {
	if s.maxUploadBytes > 0 {
		return s.maxUploadBytes
	}
	return defaultMaxUploadBytes
}

func (s *Server) buildIndexDeleteTool() mcp.Tool {
	return mcp.NewTool("gleann_index_delete",
		mcp.WithDescription("Delete an index and its files (vector index, SQLite store, graph, sync state). Mirrors DELETE /api/indexes/{name}; returns {deleted, existed} or a structured busy/not_found error."),
		mcp.WithString("index", mcp.Required(), mcp.Description("Name of the index to delete")),
		withOutputSchema[indexDeletePayload](),
	)
}

func (s *Server) handleIndexDelete(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid arguments format", 0), nil
	}
	index, _ := args["index"].(string)
	index = strings.TrimSpace(index)
	if index == "" {
		return newStructuredError(mcpErrInvalidArgument, "index is required", 0), nil
	}
	if err := gleann.ValidateName(index); err != nil {
		return newStructuredError(mcpErrInvalidArgument, "invalid index name: "+err.Error(), 0), nil
	}
	// An existing metadata row must be visible to MCP before deletion.
	indexDir := s.currentConfig().IndexDir
	if meta, err := gleann.GetIndexMeta(indexDir, index); err == nil {
		if err := docIndexAllowed(meta); err != nil {
			return newStructuredError(mcpErrUnauthorized, err.Error(), 0), nil
		}
	}
	if s.isSyncRunning(index) {
		return newStructuredError(mcpErrBusy, fmt.Sprintf("index %q is currently being built or synced; retry shortly", index), 5), nil
	}
	var (
		existed bool
		err     error
	)
	if deleter, ok := s.runtime.(IndexDeleter); ok {
		existed, err = deleter.DeleteIndex(ctx, index)
	} else {
		hooks := indexadmin.DeleteHooks{
			Authorize:  func() error { return s.authorizeIndexIfPresent(index) },
			Invalidate: func() { s.evictIndex(index) },
		}
		if dh, ok := s.runtime.(DeleteHookRuntime); ok {
			hooks.StopWatch = func(wctx context.Context) (func(), error) { return dh.StopWatch(wctx, index) }
			hooks.MarkDeleting = func() func() { return dh.MarkDeleting(index) }
		}
		existed, err = indexadmin.DeleteIndex(ctx, indexDir, index, hooks)
	}
	// An error comes first: when the index directory cannot be read, existed is
	// false without the index being known to be missing.
	if err != nil {
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			return newStructuredError(mcpErrUnauthorized, err.Error(), 0), nil
		}
		if errors.Is(err, indexadmin.ErrBusy) {
			return newStructuredError(mcpErrBusy, err.Error(), 5), nil
		}
		return structuredError(err, fmt.Sprintf("deleting index %q", index)), nil
	}
	if !existed {
		return newStructuredError(mcpErrNotFound, fmt.Sprintf("index %q not found", index), 0), nil
	}
	return structuredJSONResult(indexDeletePayload{Deleted: true, Existed: true}), nil
}

func (s *Server) buildIndexFileTool() mcp.Tool {
	return mcp.NewTool("gleann_index_file",
		mcp.WithDescription("Index one uploaded file as a new index, using the same temp-dir build, strict reads, new-index-only lifecycle and chunk configuration as the REST upload route. Supply source_name and content_base64, or a path inside the configured upload inbox. Returns structured {index, source, bytes, passages, sections} or a structured busy/already_exists/extract error."),
		mcp.WithString("index", mcp.Required(), mcp.Description("Name of the new index to create")),
		mcp.WithString("source_name", mcp.Description("File name to store (required for content_base64; defaults to the path basename for path)")),
		mcp.WithString("content_base64", mcp.Description("Base64-encoded file bytes")),
		mcp.WithString("path", mcp.Description("Optional path inside the configured upload inbox")),
		withOutputSchema[indexadmin.UploadResult](),
	)
}

func (s *Server) uploadBuildConfig() gleann.Config {
	if s.runtime != nil {
		return s.runtime.Config()
	}
	cfg := s.config
	if s.buildConfig != nil {
		cfg = *s.buildConfig
	}
	if s.config.IndexDir != "" {
		cfg.IndexDir = s.config.IndexDir
	}
	return cfg
}

func (s *Server) handleIndexFile(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	args, ok := request.Params.Arguments.(map[string]interface{})
	if !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid arguments format", 0), nil
	}
	index, _ := args["index"].(string)
	index = strings.TrimSpace(index)
	if index == "" {
		return newStructuredError(mcpErrInvalidArgument, "index is required", 0), nil
	}
	if err := gleann.ValidateName(index); err != nil {
		return newStructuredError(mcpErrInvalidArgument, "invalid index name: "+err.Error(), 0), nil
	}
	sourceName, _ := args["source_name"].(string)
	contentB64, hasB64 := args["content_base64"].(string)
	pathArg, hasPath := args["path"].(string)
	hasPath = hasPath && strings.TrimSpace(pathArg) != ""
	if hasB64 == hasPath {
		return newStructuredError(mcpErrInvalidArgument, "provide exactly one of content_base64 or path", 0), nil
	}
	if err := s.authorizeIndexCreate(index); err != nil {
		code := mcpErrInternal
		if errors.Is(err, indexadmin.ErrAccessDenied) {
			code = mcpErrUnauthorized
		}
		return newStructuredError(code, err.Error(), 0), nil
	}
	if meta, err := gleann.GetIndexMeta(s.currentConfig().IndexDir, index); err == nil {
		if meta.NumPassages > 0 {
			return newStructuredError(mcpErrAlreadyExists, fmt.Sprintf("index %q already has %d passages; uploading would replace them", index, meta.NumPassages), 0), nil
		}
	}
	var tags []string
	if _, err := gleann.GetIndexMeta(s.currentConfig().IndexDir, index); err != nil {
		if tags, err = newIndexTags(index); err != nil {
			return newStructuredError(mcpErrUnauthorized, err.Error(), 0), nil
		}
	}
	maxBytes := s.effectiveMaxUploadBytes()
	var reader io.Reader
	var closer io.Closer
	if hasB64 {
		if strings.TrimSpace(sourceName) == "" {
			return newStructuredError(mcpErrInvalidArgument, "source_name is required with content_base64", 0), nil
		}
		decodedLen := base64.StdEncoding.DecodedLen(len(contentB64))
		if decodedLen > int(maxBytes) {
			return newStructuredError(mcpErrInvalidArgument, fmt.Sprintf("file exceeds the maximum upload size of %d bytes", maxBytes), 0), nil
		}
		// Validate base64 without allocating the decoded payload; the actual
		// copy streams through the decoder in UploadFile.
		if _, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(contentB64))); err != nil {
			return newStructuredError(mcpErrInvalidArgument, "content_base64 is not valid base64", 0), nil
		}
		reader = base64.NewDecoder(base64.StdEncoding, strings.NewReader(contentB64))
	} else {
		inbox := strings.TrimSpace(s.uploadInboxDir)
		if inbox == "" {
			return newStructuredError(mcpErrInvalidArgument, "path uploads are disabled; set upload_inbox_dir or use content_base64", 0), nil
		}
		full, err := pathpolicy.Contain(strings.TrimSpace(pathArg), []string{inbox})
		if err != nil {
			return newStructuredError(mcpErrInvalidArgument, "path is not inside the configured upload inbox", 0), nil
		}
		f, err := os.Open(full)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return newStructuredError(mcpErrNotFound, "upload path not found", 0), nil
			}
			return newStructuredError(mcpErrInvalidArgument, "upload path cannot be opened", 0), nil
		}
		closer = f
		reader = f
		if strings.TrimSpace(sourceName) == "" {
			sourceName = filepath.Base(full)
		}
		if fi, err := f.Stat(); err == nil && fi.Size() > maxBytes {
			f.Close()
			return newStructuredError(mcpErrInvalidArgument, fmt.Sprintf("file exceeds the maximum upload size of %d bytes", maxBytes), 0), nil
		}
	}
	if closer != nil {
		defer closer.Close()
	}
	if _, ok := indexadmin.SanitizeUploadFilename(sourceName); !ok {
		return newStructuredError(mcpErrInvalidArgument, "invalid source_name", 0), nil
	}

	buildCtx, cancelBuild := context.WithCancel(s.lifetime())
	defer cancelBuild()
	stop := context.AfterFunc(ctx, cancelBuild)
	defer stop()
	res, err := indexadmin.UploadFile(buildCtx, indexadmin.UploadRequest{
		IndexDir:   s.currentConfig().IndexDir,
		Index:      index,
		SourceName: sourceName,
		Content:    reader,
		Config:     s.uploadBuildConfig(),
		Embedder:   s.currentEmbedder(),
		MaxBytes:   maxBytes,
		Tags:       tags,
		Hooks: indexadmin.UploadHooks{
			BeforeBuild:   func() { s.evictIndex(index) },
			BeforeDiscard: func() { s.evictIndex(index) },
			BeforeCommit: func() error {
				return ctx.Err()
			},
			Invalidate: func() { s.evictIndex(index) },
		},
	})
	if err != nil {
		var ue *indexadmin.UploadError
		if errors.As(err, &ue) {
			switch ue.Kind {
			case indexadmin.UploadErrInvalidName, indexadmin.UploadErrInvalidFilename, indexadmin.UploadErrTooLarge:
				return newStructuredError(mcpErrInvalidArgument, ue.Message, 0), nil
			case indexadmin.UploadErrAlreadyExists:
				return newStructuredError(mcpErrAlreadyExists, ue.Message, 0), nil
			case indexadmin.UploadErrNoText, indexadmin.UploadErrExtractFailed:
				return newStructuredError(mcpErrExtractFailed, ue.Message, 0), nil
			case indexadmin.UploadErrUnsupportedFormat:
				return newStructuredError(mcpErrUnsupportedFormat, ue.Message, 0), nil
			case indexadmin.UploadErrPluginBusy, indexadmin.UploadErrBusy:
				return newStructuredError(mcpErrBusy, ue.Message, ue.RetryAfterS), nil
			case indexadmin.UploadErrCanceled:
				return newStructuredError(mcpErrInternal, "upload canceled", 0), nil
			default:
				log.Printf("mcp index upload %q failed (%s): %v", index, ue.Stage, ue.Err)
				return newStructuredError(mcpErrInternal, "failed to index file", 0), nil
			}
		}
		return structuredError(err, "indexing file"), nil
	}
	return structuredJSONResult(res), nil
}
