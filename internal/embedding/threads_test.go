//go:build eif

package embedding

import "testing"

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
