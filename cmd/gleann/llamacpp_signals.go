package main

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// llamaGuard stops the embedded llama-servers when a signal ends the command.
// A signal sent to gleann alone (kill, a closed terminal) skips the deferred
// cleanup in main and left the server running with its model in memory.
var llamaGuard struct {
	mu  sync.Mutex
	ch  chan os.Signal
	ctx context.Context
}

// guardedLlamaContext returns the context to start a llama-server with. The
// first call starts watching for signals; one that arrives kills the servers,
// also while they load, and ends the process.
func guardedLlamaContext() context.Context {
	llamaGuard.mu.Lock()
	defer llamaGuard.mu.Unlock()
	if llamaGuard.ctx != nil {
		return llamaGuard.ctx
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 1)
	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(sig) { // nohup: stay alive
			signal.Notify(ch, sig)
		}
	}
	llamaGuard.ctx, llamaGuard.ch = ctx, ch
	go func() {
		sig, ok := <-ch
		if !ok {
			return // released
		}
		cancel()                           // kills the servers (exec.CommandContext)
		time.Sleep(200 * time.Millisecond) // the kill runs in another goroutine
		code := 1
		if s, ok := sig.(syscall.Signal); ok {
			code = 128 + int(s)
		}
		osExit(code)
	}()
	return ctx
}

// releaseLlamaSignals leaves the signals to a command that shuts down by
// itself and stops the servers on its way out (serve, watch, the chat screen).
func releaseLlamaSignals() {
	llamaGuard.mu.Lock()
	defer llamaGuard.mu.Unlock()
	if llamaGuard.ch != nil {
		signal.Stop(llamaGuard.ch)
		close(llamaGuard.ch)
		llamaGuard.ch = nil
	}
}
