package indexing

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tevfik/gleann/modules/chunking"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ModeJSONL marks an index built from a JSONL record stream rather than a
// filesystem directory. Such indexes carry no source_dir and are updated via
// `gleann index ingest`.
const ModeJSONL = "jsonl"

// Default JSONL chunking thresholds (word counts). Records shorter than
// defaultJSONLChunkSize stay as a single passage.
const (
	defaultJSONLChunkSize    = 512
	defaultJSONLChunkOverlap = 50
	maxJSONLLineBytes        = 4 * 1024 * 1024
)

// JSONLRecord represents one line in a JSONL ingest stream.
//
// Either Source or ID identifies the record for idempotent upserts and deletes.
// When both are empty on a non-delete record, a deterministic content-hash
// source ("jsonl:<sha256-prefix>") is assigned.
type JSONLRecord struct {
	Source   string         `json:"source"`
	ID       string         `json:"id"`
	Text     string         `json:"text"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Delete   bool           `json:"delete,omitempty"`
}

// JSONLParseOptions controls how ParseJSONL parses and chunks records.
type JSONLParseOptions struct {
	// SkipInvalid skips malformed or incomplete lines instead of returning an error.
	SkipInvalid bool
	// ChunkSize is the word threshold above which a record's text is split.
	// 0 disables splitting (each record stays one passage).
	ChunkSize int
	// ChunkOverlap is the word overlap used when splitting long records.
	ChunkOverlap int
}

// JSONLParseResult holds the deduplicated items and source mutations produced
// by ParseJSONL.
type JSONLParseResult struct {
	Items         []gleann.Item
	UpsertSources []string
	DeleteSources []string
	Skipped       int
}

// ParseJSONL reads newline-delimited JSONLRecord entries from r.
// Within one stream, duplicate sources resolve as last-record-wins.
func ParseJSONL(r io.Reader, opts JSONLParseOptions) (JSONLParseResult, error) {
	if r == nil {
		return JSONLParseResult{}, errors.New("nil jsonl reader")
	}
	chunkSize := opts.ChunkSize
	if chunkSize < 0 {
		chunkSize = 0
	}
	chunkOverlap := opts.ChunkOverlap
	if chunkOverlap < 0 || (chunkSize > 0 && chunkOverlap >= chunkSize) {
		chunkOverlap = 0
	}

	type pendingOp struct {
		source string
		delete bool
		items  []gleann.Item
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxJSONLLineBytes)

	var order []string
	ops := make(map[string]pendingOp)
	var splitter *chunking.SentenceSplitter
	if chunkSize > 0 {
		splitter = chunking.NewSentenceSplitter(chunkSize, chunkOverlap)
	}

	skipped := 0
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec JSONLRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			if opts.SkipInvalid {
				skipped++
				continue
			}
			return JSONLParseResult{}, fmt.Errorf("jsonl line %d: %w", lineNo, err)
		}

		src := strings.TrimSpace(rec.Source)
		if src == "" {
			src = strings.TrimSpace(rec.ID)
		}

		if rec.Delete {
			if src == "" {
				if opts.SkipInvalid {
					skipped++
					continue
				}
				return JSONLParseResult{}, fmt.Errorf("jsonl line %d: delete record requires \"source\" or \"id\"", lineNo)
			}
			if _, seen := ops[src]; !seen {
				order = append(order, src)
			}
			ops[src] = pendingOp{source: src, delete: true}
			continue
		}

		text := strings.TrimSpace(rec.Text)
		if text == "" {
			if opts.SkipInvalid {
				skipped++
				continue
			}
			return JSONLParseResult{}, fmt.Errorf("jsonl line %d: record requires non-empty \"text\"", lineNo)
		}
		if src == "" {
			sum := sha256.Sum256([]byte(text))
			src = "jsonl:" + hex.EncodeToString(sum[:8])
		}

		chunks := []string{text}
		if splitter != nil && len(strings.Fields(text)) > chunkSize {
			if split := splitter.Chunk(text); len(split) > 0 {
				chunks = split
			}
		}

		items := make([]gleann.Item, 0, len(chunks))
		for idx, ch := range chunks {
			ch = strings.TrimSpace(ch)
			if ch == "" {
				continue
			}
			meta := make(map[string]any, len(rec.Metadata)+2)
			for k, v := range rec.Metadata {
				meta[k] = v
			}
			meta["source"] = src
			if len(chunks) > 1 {
				meta["chunk_no"] = idx
			}
			items = append(items, gleann.Item{
				Text:     ch,
				Metadata: meta,
			})
		}
		if len(items) == 0 {
			if opts.SkipInvalid {
				skipped++
				continue
			}
			return JSONLParseResult{}, fmt.Errorf("jsonl line %d: record produced no indexable text", lineNo)
		}
		if _, seen := ops[src]; !seen {
			order = append(order, src)
		}
		ops[src] = pendingOp{source: src, items: items}
	}
	if err := scanner.Err(); err != nil {
		return JSONLParseResult{}, fmt.Errorf("reading jsonl stream: %w", err)
	}

	var res JSONLParseResult
	res.Skipped = skipped
	for _, src := range order {
		op := ops[src]
		if op.delete {
			res.DeleteSources = append(res.DeleteSources, src)
			continue
		}
		res.UpsertSources = append(res.UpsertSources, src)
		res.Items = append(res.Items, op.items...)
	}
	return res, nil
}

// JSONLIngestOptions configures IngestJSONL.
type JSONLIngestOptions struct {
	Options

	Name           string
	Reader         io.Reader
	Tags           []string
	Description    string
	DescriptionSet bool
	MCPExposed     *bool
	InstantOnly    bool
	SkipInvalid    bool
	ChunkSize      int // 0 uses defaultJSONLChunkSize (or Config.ChunkConfig.ChunkSize if set)
	ChunkOverlap   int
	DisableChunk   bool // true disables splitting regardless of ChunkSize
}

// JSONLIngestResult summarizes an IngestJSONL run.
type JSONLIngestResult struct {
	Name     string `json:"name"`
	Created  bool   `json:"created"`
	Upserted int    `json:"upserted"`
	Deleted  int    `json:"deleted"`
	Passages int    `json:"passages"`
	Skipped  int    `json:"skipped"`
	Backend  string `json:"backend"`
}

// IngestJSONL creates or incrementally updates an index from a JSONL stream.
// The default backend is HNSW, which supports fast incremental deltas.
func IngestJSONL(ctx context.Context, opts JSONLIngestOptions) (JSONLIngestResult, error) {
	if err := gleann.ValidateName(opts.Name); err != nil {
		return JSONLIngestResult{}, err
	}
	if opts.Reader == nil {
		return JSONLIngestResult{}, errors.New("jsonl input reader is required")
	}

	cfg := opts.Config
	if cfg.IndexDir == "" {
		cfg.IndexDir = gleann.DefaultConfig().IndexDir
	}
	// HNSW is preferred for frequent small incremental record updates.
	if cfg.Backend == "" {
		cfg.Backend = "hnsw"
	}

	chunkSize := opts.ChunkSize
	chunkOverlap := opts.ChunkOverlap
	if opts.DisableChunk {
		chunkSize = 0
		chunkOverlap = 0
	} else if chunkSize == 0 {
		if cfg.ChunkConfig.ChunkSize > 0 {
			chunkSize = cfg.ChunkConfig.ChunkSize
			chunkOverlap = cfg.ChunkConfig.ChunkOverlap
		} else {
			chunkSize = defaultJSONLChunkSize
			chunkOverlap = defaultJSONLChunkOverlap
		}
	}

	parsed, err := ParseJSONL(opts.Reader, JSONLParseOptions{
		SkipInvalid:  opts.SkipInvalid,
		ChunkSize:    chunkSize,
		ChunkOverlap: chunkOverlap,
	})
	if err != nil {
		return JSONLIngestResult{}, err
	}

	unlock, err := acquireIndexLock(ctx, cfg.IndexDir, opts.Name)
	if err != nil {
		return JSONLIngestResult{}, err
	}
	defer unlock(false)

	p := opts.printer()
	existingMeta, metaErr := gleann.GetIndexMeta(cfg.IndexDir, opts.Name)
	exists := metaErr == nil && existingMeta != nil
	if metaErr != nil && !errors.Is(metaErr, os.ErrNotExist) && !errors.Is(metaErr, gleann.ErrIndexNotFound) {
		return JSONLIngestResult{}, metaErr
	}

	res := JSONLIngestResult{
		Name:     opts.Name,
		Created:  !exists,
		Upserted: len(parsed.UpsertSources),
		Deleted:  len(parsed.DeleteSources),
		Passages: len(parsed.Items),
		Skipped:  parsed.Skipped,
		Backend:  cfg.Backend,
	}

	metaHook := func(m *gleann.IndexMeta) {
		if m.Mode == "" {
			m.Mode = ModeJSONL
		}
		if opts.DescriptionSet {
			m.Description = opts.Description
		}
		if len(opts.Tags) > 0 {
			m.Tags = append([]string(nil), opts.Tags...)
		}
		if opts.MCPExposed != nil {
			v := *opts.MCPExposed
			m.MCPExposed = &v
		}
	}

	if !exists {
		if len(parsed.Items) == 0 {
			return JSONLIngestResult{}, fmt.Errorf("no records to index for new index %q", opts.Name)
		}
		if opts.InstantOnly {
			cfg.EmbeddingModel = ""
			builder, err := gleann.NewBuilder(cfg, nil)
			if err != nil {
				return JSONLIngestResult{}, err
			}
			builder.SetMetaHook(metaHook)
			if err := builder.BuildLexicalOnly(opts.Name, parsed.Items); err != nil {
				return JSONLIngestResult{}, err
			}
			return res, nil
		}

		emb, cleanup, err := resolveEmbedder(ctx, &opts.Options, &cfg, p)
		defer cleanup()
		if err != nil {
			return JSONLIngestResult{}, err
		}
		builder, err := gleann.NewBuilder(cfg, emb)
		if err != nil {
			return JSONLIngestResult{}, err
		}
		builder.SetMetaHook(metaHook)
		if err := builder.Build(ctx, opts.Name, parsed.Items); err != nil {
			return JSONLIngestResult{}, err
		}
		return res, nil
	}

	if err := gleann.CheckStoreFormat(cfg.IndexDir, opts.Name); err != nil {
		return JSONLIngestResult{}, err
	}
	res.Backend = existingMeta.Backend
	if res.Backend == "" {
		res.Backend = cfg.Backend
	}

	removeSources := make([]string, 0, len(parsed.DeleteSources)+len(parsed.UpsertSources))
	removeSources = append(removeSources, parsed.DeleteSources...)
	removeSources = append(removeSources, parsed.UpsertSources...)

	lexical := opts.InstantOnly || existingMeta.EmbeddingModel == ""
	if len(parsed.Items) > 0 || len(removeSources) > 0 {
		if lexical {
			cfg.EmbeddingModel = ""
			builder, err := gleann.NewBuilder(cfg, nil)
			if err != nil {
				return JSONLIngestResult{}, err
			}
			if _, err := builder.UpdateLexicalWithStats(ctx, opts.Name, parsed.Items, removeSources); err != nil {
				return JSONLIngestResult{}, err
			}
		} else {
			if existingMeta.Backend != "" {
				cfg.Backend = existingMeta.Backend
			}
			if existingMeta.EmbeddingModel != "" && !opts.ModelExplicit {
				cfg.EmbeddingModel = existingMeta.EmbeddingModel
			}
			emb, cleanup, err := resolveEmbedder(ctx, &opts.Options, &cfg, p)
			defer cleanup()
			if err != nil {
				return JSONLIngestResult{}, err
			}
			builder, err := gleann.NewBuilder(cfg, emb)
			if err != nil {
				return JSONLIngestResult{}, err
			}
			if _, err := builder.UpdateIndexWithStats(ctx, opts.Name, parsed.Items, removeSources); err != nil {
				return JSONLIngestResult{}, err
			}
		}
	}

	if opts.DescriptionSet || len(opts.Tags) > 0 || opts.MCPExposed != nil {
		if err := gleann.UpdateIndexMeta(cfg.IndexDir, opts.Name, metaHook); err != nil {
			return JSONLIngestResult{}, err
		}
	}

	return res, nil
}
