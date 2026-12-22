//go:build cgo && eif

package embedding

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// libgomp reads OMP_NUM_THREADS before main. A wrapper in glibc_compat.c that
// called itself made every eif program hang there on glibc 2.38+.
func TestStartsWithOMPNumThreadsSet(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "OMP_NUM_THREADS=2")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("test binary with OMP_NUM_THREADS=2: %v\n%s", err, out)
	}
}
