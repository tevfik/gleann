package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/pkg/gleann"
)

func getGitToplevel() (string, error) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	top := strings.TrimSpace(string(out))
	if top == "" {
		return "", fmt.Errorf("empty git toplevel")
	}
	return top, nil
}

func resolveTargetDirectory(explicitDir, explicitIndex string) (string, error) {
	if explicitDir != "" {
		return filepath.Abs(explicitDir)
	}

	if explicitIndex != "" {
		cfg := getConfig(nil)
		applySavedConfig(&cfg, nil)
		if meta, err := gleann.GetIndexMeta(cfg.IndexDir, explicitIndex); err == nil && meta.SourceDir != "" {
			if _, statErr := os.Stat(meta.SourceDir); statErr == nil {
				return filepath.Abs(meta.SourceDir)
			}
		}
	}

	if gitTop, err := getGitToplevel(); err == nil && gitTop != "" {
		return filepath.Abs(gitTop)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(cwd)
}

func resolveIndexNameForDir(dir, explicitIndex string) string {
	if explicitIndex != "" {
		return explicitIndex
	}
	if envIdx := os.Getenv("GLEANN_INDEX"); envIdx != "" {
		return envIdx
	}

	cfg := getConfig(nil)
	applySavedConfig(&cfg, nil)
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil || len(indexes) == 0 {
		return ""
	}

	absDir, err := filepath.Abs(dir)
	if err != nil {
		absDir = dir
	}
	absDir = filepath.Clean(absDir)
	if realDir, err := filepath.EvalSymlinks(absDir); err == nil {
		absDir = filepath.Clean(realDir)
	}

	// 1. Exact SourceDir match (require absolute SourceDir to prevent relative '.' matching process cwd)
	for _, idx := range indexes {
		src := strings.TrimSpace(idx.SourceDir)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		cleanSrc := filepath.Clean(src)
		if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
			cleanSrc = filepath.Clean(realSrc)
		}
		if cleanSrc == absDir {
			return idx.Name
		}
	}

	// 2. The closest index: the deepest SourceDir that contains the directory,
	// otherwise the shallowest one below it (require absolute SourceDir).
	above, below := "", ""
	aboveLen, belowLen := -1, -1
	for _, idx := range indexes {
		src := strings.TrimSpace(idx.SourceDir)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		cleanSrc := filepath.Clean(src)
		if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
			cleanSrc = filepath.Clean(realSrc)
		}
		if pathpolicy.Within(cleanSrc, absDir) {
			if len(cleanSrc) > aboveLen {
				above, aboveLen = idx.Name, len(cleanSrc)
			}
		} else if pathpolicy.Within(absDir, cleanSrc) {
			if depth := strings.Count(cleanSrc, string(filepath.Separator)); belowLen < 0 || depth < belowLen {
				below, belowLen = idx.Name, depth
			}
		}
	}
	if above != "" {
		return above
	}
	if below != "" {
		return below
	}

	// 3. Name matches base directory
	dirBase := strings.ToLower(filepath.Base(absDir))
	for _, idx := range indexes {
		if strings.EqualFold(idx.Name, dirBase) {
			return idx.Name
		}
	}

	return ""
}

func getActiveInstallIndex(dir string) string {
	if activeInstallIndex != "" {
		return activeInstallIndex
	}
	return resolveIndexNameForDir(dir, "")
}

// defaultIndex is the index a command uses when none is named: GLEANN_INDEX, the
// only one there is, or the one whose source directory holds the working
// directory (the closest, when it is not one of several of the same directory).
// "" means that the user has to choose.
func defaultIndex(indexes []gleann.IndexMeta) string {
	if name := os.Getenv("GLEANN_INDEX"); name != "" {
		return name
	}
	if len(indexes) == 1 {
		return indexes[0].Name
	}
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	real := func(dir string) string {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return r
		}
		return filepath.Clean(dir)
	}
	cwd = real(cwd)
	name, length := "", -1
	for _, idx := range indexes {
		if !filepath.IsAbs(idx.SourceDir) {
			continue
		}
		src := real(idx.SourceDir)
		switch {
		case !pathpolicy.Within(src, cwd) || len(src) < length:
		case len(src) == length:
			name = ""
		default:
			name, length = idx.Name, len(src)
		}
	}
	return name
}
