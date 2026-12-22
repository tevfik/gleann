package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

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

	// 2. Directory contains or is contained in SourceDir (require absolute SourceDir)
	for _, idx := range indexes {
		src := strings.TrimSpace(idx.SourceDir)
		if src == "" || !filepath.IsAbs(src) {
			continue
		}
		cleanSrc := filepath.Clean(src)
		if realSrc, err := filepath.EvalSymlinks(cleanSrc); err == nil {
			cleanSrc = filepath.Clean(realSrc)
		}
		rel, err1 := filepath.Rel(cleanSrc, absDir)
		if err1 == nil && !strings.HasPrefix(rel, "..") {
			return idx.Name
		}
		rel2, err2 := filepath.Rel(absDir, cleanSrc)
		if err2 == nil && !strings.HasPrefix(rel2, "..") {
			return idx.Name
		}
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
