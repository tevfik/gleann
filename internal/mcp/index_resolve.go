package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/editdist"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/gleann"
)

// resolveIndexName tries to auto-detect an exposed index name if none is provided.
// It checks GLEANN_INDEX, exact/ancestor SourceDir match for cwd, basename match,
// and single exposed index fallback.
func (s *Server) resolveIndexName() string { return s.resolveIndexNameCtx(context.Background()) }

// resolveIndexNameCtx is resolveIndexName for a request: the index the client
// is pinned to comes first.
func (s *Server) resolveIndexNameCtx(ctx context.Context) string {
	if pin := clientpin.FromContext(ctx); !pin.Empty() {
		name, _ := pin.Name() // contradicting pins resolve to nothing
		return name
	}
	if envIdx := os.Getenv("GLEANN_INDEX"); envIdx != "" {
		return envIdx
	}
	indexes, err := gleann.ListIndexes(s.currentConfig().IndexDir)
	if err != nil {
		return ""
	}
	var exposed []gleann.IndexMeta
	for i := range indexes {
		if docIndexAllowed(ctx, &indexes[i]) == nil {
			exposed = append(exposed, indexes[i])
		}
	}

	if cwd := s.workspaceDir(); cwd != "" {
		cleanCwd := filepath.Clean(cwd)
		if realCwd, err := filepath.EvalSymlinks(cleanCwd); err == nil {
			cleanCwd = filepath.Clean(realCwd)
		}
		// 1. Exact SourceDir match (absolute SourceDir only).
		for _, idx := range exposed {
			src := strings.TrimSpace(idx.SourceDir)
			if src == "" || !filepath.IsAbs(src) {
				continue
			}
			cleanSrc := filepath.Clean(src)
			if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
				cleanSrc = filepath.Clean(realSrc)
			}
			if cleanSrc == cleanCwd {
				return idx.Name
			}
		}
		// 2. Deepest ancestor SourceDir containing cwd (subdirectory workspace).
		bestName := ""
		bestLen := -1
		for _, idx := range exposed {
			src := strings.TrimSpace(idx.SourceDir)
			if src == "" || !filepath.IsAbs(src) {
				continue
			}
			cleanSrc := filepath.Clean(src)
			if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
				cleanSrc = filepath.Clean(realSrc)
			}
			rel, err := filepath.Rel(cleanSrc, cleanCwd)
			if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if len(cleanSrc) > bestLen {
					bestLen = len(cleanSrc)
					bestName = idx.Name
				}
			}
		}
		if bestName != "" {
			return bestName
		}
		// 3. Base directory name match.
		base := filepath.Base(cleanCwd)
		for _, idx := range exposed {
			if strings.EqualFold(idx.Name, base) {
				return idx.Name
			}
		}
	}

	if len(exposed) == 1 {
		// Never leak an unrelated project's index when its recorded SourceDir
		// is an absolute path that did not match cwd above.
		src := strings.TrimSpace(exposed[0].SourceDir)
		if src != "" && filepath.IsAbs(src) {
			return ""
		}
		return exposed[0].Name
	}
	return ""
}

// sanitizeIndexName turns an auto-derived name (e.g. a directory name) into
// one accepted by gleann.ValidateName by replacing disallowed characters
// with '-' and trimming leading non-alphanumerics. Returns "" if nothing
// usable remains.
func sanitizeIndexName(name string) string {
	if gleann.ValidateName(name) == nil {
		return name
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.TrimLeft(b.String(), "-._")
	if len(out) > gleann.MaxNameLength {
		out = out[:gleann.MaxNameLength]
	}
	if gleann.ValidateName(out) != nil {
		return ""
	}
	return out
}

// containedSourcePath resolves p (absolute, or relative to sourceDir) and
// reports whether it lies inside sourceDir once symlinks are followed. An
// index without a recorded source directory contains no readable files.
func containedSourcePath(sourceDir, p string) (string, bool) {
	if sourceDir == "" || p == "" {
		return "", false
	}
	cand := p
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(sourceDir, cand)
	}
	full, err := pathpolicy.Contain(cand, []string{sourceDir})
	if err != nil {
		return "", false
	}
	return full, true
}

// indexMeantBy returns the index a name without one probably stands for: the
// one with nearly the same name, else the one built from the workspace
// directory. Only indexes the client may use are named.
func (s *Server) indexMeantBy(ctx context.Context, name string) string {
	indexes, err := gleann.ListIndexes(s.currentConfig().IndexDir)
	if err != nil {
		return ""
	}
	var names []string
	own, cwd := "", s.workspaceDir()
	for i := range indexes {
		if docIndexAllowed(ctx, &indexes[i]) != nil {
			continue
		}
		names = append(names, indexes[i].Name)
		if src := indexes[i].SourceDir; own == "" && src != "" && cwd != "" && sameDir(src, cwd) {
			own = indexes[i].Name
		}
	}
	if near := editdist.Closest(name, names, 2); near != "" {
		return near
	}
	return own
}
