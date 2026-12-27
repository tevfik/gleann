//go:build eif

package embedding

import (
	"log"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	threadsMu   sync.Mutex
	threadsAt   time.Time
	threadsLast int
	threadsOwn  ownLoad
)

// embedThreads picks the OpenMP worker count for in-process embedding.
//
// Left alone, libgomp starts one thread per logical CPU. When another job (a
// training run, a build) already keeps part of the machine busy, those threads
// fight over the same cores and embedding gets several times slower than with
// a smaller team. So unless OMP_NUM_THREADS is set, use the cores that other
// programs leave idle: logical CPUs minus the part of the 1-minute load average
// that is not our own, at least 4. With our own part in it, a server with
// several users would take fewer and fewer threads the more it has to do.
// The load is sampled at most every few seconds, so the team size follows the
// machine without reading /proc for every chunk.
func embedThreads() int {
	if bertGPUEnabled() {
		return 1 // one instance at a time, see gpuSerial
	}
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv("OMP_NUM_THREADS"))); err == nil && v > 0 {
		return v
	}
	now := time.Now()
	threadsMu.Lock()
	defer threadsMu.Unlock()
	if threadsAt.IsZero() || now.Sub(threadsAt) > 5*time.Second {
		load := readLoad1()
		if load >= 0 {
			load = max(0, load-threadsOwn.update(now, readOwnCPU()))
		}
		threadsLast = threadsFor(runtime.NumCPU(), load)
		threadsAt = now
	}
	return threadsLast
}

// threadsFor returns the team size for ncpu logical CPUs and a 1-minute load
// average (negative when unknown).
func threadsFor(ncpu int, load1 float64) int {
	if ncpu < 1 {
		ncpu = 1
	}
	if load1 < 0 {
		return ncpu
	}
	n := ncpu - int(load1+0.5)
	if n < 4 {
		n = 4
	}
	if n > ncpu {
		n = ncpu
	}
	return n
}

// readLoad1 returns the 1-minute load average, or -1 when it is not available.
func readLoad1() float64 {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return -1
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return -1
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return -1
	}
	return v
}

// gpuSerial serialises every call into bitllm.c that can touch the GPU
// context (embedding, ranking, loading and freeing a model) while the optional
// Vulkan encoder (BITLLM_BERT_GPU) is requested. That path keeps one
// process-wide GPU context in bitllm.c and is not thread-safe, while gleann
// runs several model instances in parallel threads (batch workers, the query
// lane, the reranker): used from two threads at once it crashes with SIGSEGV.
// With the lock only one call is in bitllm.c at any time, and embedThreads
// reports one worker. This keeps the process alive; it does not make the GPU
// path faster, and it is experimental. gleann cannot tell whether the linked
// bitllm.c was built with Vulkan, so the variable always has this effect, also
// in the release builds (which have no Vulkan code and ignore the variable
// themselves, but run on one worker here).
var (
	gpuSerial   sync.Mutex
	gpuWarnOnce sync.Once
)

// bertGPUEnabled reports whether BITLLM_BERT_GPU asks for the Vulkan encoder
// (the same test bitllm.c makes: set, not empty, not starting with 0). It
// logs a warning once.
func bertGPUEnabled() bool {
	if v := os.Getenv("BITLLM_GPU"); v != "" && !gpuEnvOn(v) {
		return false // master switch explicitly off
	}
	enabled := false
	for _, k := range []string{"BITLLM_GPU", "BITLLM_BILGE_GPU", "BITLLM_BERT_GPU"} {
		if gpuEnvOn(os.Getenv(k)) {
			enabled = true
			break
		}
	}
	if !enabled {
		return false
	}
	gpuWarnOnce.Do(func() {
		log.Printf("⚠  BITLLM_GPU/BITLLM_BILGE_GPU/BITLLM_BERT_GPU is set: the Vulkan encoder is experimental and not thread-safe, so gleann runs one embedding and reranking instance at a time (no parallel speed-up). This holds even for a build without Vulkan code, which ignores the variable otherwise; unset it to get the parallel CPU workers back.")
	})
	return true
}

// gpuEnvOn is bitllm.c's test of the BITLLM_BERT_GPU value.
func gpuEnvOn(v string) bool {
	return v != "" && v[0] != '0'
}

// ownLoad estimates what this process adds to the 1-minute load average: the
// CPUs it kept busy, averaged with the same one-minute decay.
type ownLoad struct {
	at   time.Time
	cpu  time.Duration // CPU time of the process at that moment
	load float64
}

func (o *ownLoad) update(now time.Time, cpu time.Duration) float64 {
	dt := now.Sub(o.at)
	if !o.at.IsZero() && dt > 0 && cpu >= o.cpu {
		keep := math.Exp(-dt.Minutes())
		o.load = o.load*keep + (cpu-o.cpu).Seconds()/dt.Seconds()*(1-keep)
	}
	o.at, o.cpu = now, cpu
	return o.load
}

// readOwnCPU returns the CPU time this process has used, or 0 when it is not
// available.
func readOwnCPU() time.Duration {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0
	}
	return parseProcStat(string(b))
}

// parseProcStat adds up utime and stime, fields 14 and 15 of /proc/<pid>/stat,
// in ticks of 10 ms. Field 2, the program name, may contain spaces.
func parseProcStat(s string) time.Duration {
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(f) < 13 {
		return 0
	}
	user, err1 := strconv.ParseInt(f[11], 10, 64)
	sys, err2 := strconv.ParseInt(f[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0
	}
	return time.Duration(user+sys) * 10 * time.Millisecond
}
