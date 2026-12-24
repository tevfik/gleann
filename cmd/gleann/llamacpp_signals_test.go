//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func resetLlamaGuard(t *testing.T) {
	t.Helper()
	reset := func() {
		releaseLlamaSignals()
		llamaGuard.mu.Lock()
		llamaGuard.ctx = nil
		llamaGuard.released = false
		llamaGuard.mu.Unlock()
	}
	reset()
	t.Cleanup(reset)
}

// A signal sent to gleann alone must not leave a llama-server behind.
func TestSignalStopsLlamaServers(t *testing.T) {
	resetLlamaGuard(t)
	exited := make(chan int, 1)
	orig := osExit
	osExit = func(code int) { exited <- code }
	t.Cleanup(func() { osExit = orig })

	server := exec.CommandContext(guardedLlamaContext(), "sleep", "60")
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() { _ = server.Wait(); close(gone) }()
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"exit", "server"} {
		var ch <-chan struct{} = gone
		if step == "exit" {
			done := make(chan struct{})
			go func() {
				if code := <-exited; code != 143 {
					t.Errorf("exit code %d, want 143", code)
				}
				close(done)
			}()
			ch = done
		}
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s still running after SIGTERM", step)
		}
	}
}

// serve, watch and the chat screen handle signals themselves.
func TestReleaseLlamaSignals(t *testing.T) {
	resetLlamaGuard(t)
	ctx := guardedLlamaContext()
	releaseLlamaSignals()
	releaseLlamaSignals() // twice is fine
	if ctx.Err() != nil || guardedLlamaContext() != ctx {
		t.Error("releasing the signals must not stop running servers")
	}
}
