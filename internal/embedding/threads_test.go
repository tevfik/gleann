//go:build eif

package embedding

import (
	"testing"
	"time"
)

func TestThreadsFor(t *testing.T) {
	cases := []struct {
		ncpu int
		load float64
		want int
	}{
		{20, 0.3, 20},
		{20, 10.2, 10},
		{20, 19.8, 4},
		{20, -1, 20},
		{2, 0, 2},
		{2, 5, 2},
		{0, 0, 1},
	}
	for _, c := range cases {
		if got := threadsFor(c.ncpu, c.load); got != c.want {
			t.Errorf("threadsFor(%d, %v) = %d, want %d", c.ncpu, c.load, got, c.want)
		}
	}
}

func TestGPUEnvOn(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "yes": true, "00": false} {
		if got := gpuEnvOn(v); got != want {
			t.Errorf("gpuEnvOn(%q) = %v, want %v", v, got, want)
		}
	}
}

// With the Vulkan encoder requested, the batch path uses one worker so the
// non-thread-safe GPU context is never entered from two threads.
func TestEmbedThreads_GPUEnvSerialises(t *testing.T) {
	t.Setenv("OMP_NUM_THREADS", "8")
	t.Setenv("BITLLM_BERT_GPU", "1")
	if n := embedThreads(); n != 1 {
		t.Fatalf("embedThreads with BITLLM_BERT_GPU=1 = %d, want 1", n)
	}
	t.Setenv("BITLLM_BERT_GPU", "")
	if n := embedThreads(); n != 8 {
		t.Fatalf("embedThreads without it = %d, want 8", n)
	}
}

// A server that keeps 12 CPUs busy on its own must see that load as its own, and forget it when it is idle.
func TestOwnLoad(t *testing.T) {
	var o ownLoad
	now, cpu := time.Unix(1000, 0), time.Duration(0)
	if got := o.update(now, cpu); got != 0 {
		t.Fatalf("first sample = %v, want 0", got)
	}
	step := func(n int, busy float64) (load float64) {
		for range n {
			now = now.Add(5 * time.Second)
			cpu += time.Duration(busy * float64(5*time.Second))
			load = o.update(now, cpu)
		}
		return load
	}
	if got := step(12, 12); got < 7 || got > 8 { // one minute: 12 * (1 - 1/e)
		t.Errorf("after a busy minute = %.2f, want 7.6", got)
	}
	if got := step(60, 12); got < 11.8 || got > 12 {
		t.Errorf("after six busy minutes = %.2f, want 12", got)
	}
	if got := step(60, 0); got > 0.2 {
		t.Errorf("after five idle minutes = %.2f, want 0", got)
	}
}

func TestParseProcStat(t *testing.T) {
	const stat = "42 (gleann (x) y) S 1 42 42 0 -1 4194304 100 0 0 0 250 50 7 8 20 0 9 0 100 1000 10"
	if got := parseProcStat(stat); got != 3*time.Second {
		t.Errorf("parseProcStat = %v, want 3s", got)
	}
	for _, bad := range []string{"", "42 (gleann) S 1", "42 (gleann) S 1 2 3 4 5 6 7 8 9 10 x y"} {
		if got := parseProcStat(bad); got != 0 {
			t.Errorf("parseProcStat(%q) = %v, want 0", bad, got)
		}
	}
}
