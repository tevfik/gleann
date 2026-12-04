package gleann

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

// TestRemoveIndexStressWorker is not a test: the child of the stress test
// below. It alternates between holding the index lock (and checking that it is
// alone, with an O_EXCL marker) and RemoveIndex.
func TestRemoveIndexStressWorker(t *testing.T) {
	dir := os.Getenv("GLEANN_RM_STRESS_DIR")
	if dir == "" {
		t.Skip("helper process")
	}
	iters, _ := strconv.Atoi(os.Getenv("GLEANN_RM_STRESS_ITERS"))
	worker, _ := strconv.Atoi(os.Getenv("GLEANN_RM_STRESS_WORKER"))
	marker := filepath.Join(dir, "held.marker")
	acquired, violations := 0, 0
	for i := 0; i < iters; i++ {
		if (i+worker)%2 == 0 {
			_ = RemoveIndex(dir, "idx") // refused while another process holds the lock
			continue
		}
		l, err := store.AcquireLock(filepath.Join(dir, "idx.lock"))
		if err != nil {
			continue
		}
		acquired++
		f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, fs.ErrExist) {
				violations++ // someone else is inside the lock
			}
		} else {
			f.Close()
			os.Remove(marker)
		}
		_ = l.Release()
	}
	fmt.Printf("STRESS acquired=%d violations=%d\n", acquired, violations)
}

// RemoveIndex deletes the lock file only while it holds the lock. Removing it
// without holding it (or after releasing it) lets one process lock a file that
// is no longer at the path while another locks a new one: two holders.
func TestRemoveIndexNeverBreaksTheIndexLock(t *testing.T) {
	requireUnixTools(t)
	if testing.Short() {
		t.Skip("multi-process stress")
	}
	dir := t.TempDir()
	const workers, iters = 6, 400
	var wg sync.WaitGroup
	var mu sync.Mutex
	acquired, violations := 0, 0
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=^TestRemoveIndexStressWorker$", "-test.count=1")
			cmd.Env = append(os.Environ(), "GLEANN_RM_STRESS_DIR="+dir,
				"GLEANN_RM_STRESS_ITERS="+strconv.Itoa(iters), "GLEANN_RM_STRESS_WORKER="+strconv.Itoa(w))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("worker %d: %v\n%s", w, err, out)
				return
			}
			var a, v int
			for _, line := range splitStressLines(string(out)) {
				if n, _ := fmt.Sscanf(line, "STRESS acquired=%d violations=%d", &a, &v); n == 2 {
					mu.Lock()
					acquired += a
					violations += v
					mu.Unlock()
				}
			}
		}(w)
	}
	wg.Wait()
	if acquired == 0 {
		t.Fatal("no worker ever got the lock")
	}
	if violations != 0 {
		t.Fatalf("%d of %d lock acquisitions overlapped another holder", violations, acquired)
	}
}

func splitStressLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
