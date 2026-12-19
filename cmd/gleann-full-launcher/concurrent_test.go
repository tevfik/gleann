package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testPayload(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/sh\necho ok\n")
	hdr := &tar.Header{Name: "gleann-full-bin", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEnsureExtractedConcurrent(t *testing.T) {
	payload := testPayload(t)
	parent := t.TempDir()
	runtimeDir := filepath.Join(parent, "runtime-v-test")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	paths := make([]string, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			paths[i], errs[i] = ensureExtracted(payload, runtimeDir, "linux")
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: ensureExtracted: %v", i, err)
		}
		if paths[i] != filepath.Join(runtimeDir, "gleann-full-bin") {
			t.Errorf("goroutine %d: path=%q", i, paths[i])
		}
		if _, err := os.Stat(paths[i]); err != nil {
			t.Errorf("goroutine %d: extracted binary missing: %v", i, err)
		}
	}
	if _, err := os.Stat(filepath.Join(runtimeDir, ".extracted")); err != nil {
		t.Errorf("completion marker missing: %v", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "runtime-v-test" {
			t.Errorf("leftover temp entry %q", e.Name())
		}
	}
}
