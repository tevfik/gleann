package main

import (
	"context"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// llamaGuard stops the embedded llama-servers and the plugins this command
// started when a signal ends it. A signal sent to gleann alone (kill, a closed
// terminal) skips the deferred cleanup and left them running, a server with its
// model in memory and a plugin with its port.
var llamaGuard struct {
	mu  sync.Mutex
	ch  chan os.Signal
	ctx context.Context
	// released: the command shuts down by itself, see releaseLlamaSignals.
	released bool
}

func init() {
	gleann.OnPluginStart = func() { guardedLlamaContext() }
}

// stopSignals are the signals that end a command: Ctrl-C, kill and a closed
// terminal, without those this process was told to ignore (nohup).
func stopSignals() []os.Signal {
	return slices.DeleteFunc([]os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}, signal.Ignored)
}

// signalStopGrace is how long the plugins get to finish on a signal.
const signalStopGrace = 3 * time.Second

// guardedLlamaContext returns the context to start a llama-server with. The
// first call starts watching for signals; one that arrives kills the servers,
// also while they load, and ends the process.
func guardedLlamaContext() context.Context {
	llamaGuard.mu.Lock()
	defer llamaGuard.mu.Unlock()
	if llamaGuard.ctx != nil {
		return llamaGuard.ctx
	}
	if llamaGuard.released {
		return context.Background()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, stopSignals()...)
	llamaGuard.ctx, llamaGuard.ch = ctx, ch
	go func() {
		sig, ok := <-ch
		if !ok {
			return // released
		}
		cancel() // kills the servers (exec.CommandContext), in another goroutine
		start := time.Now()
		stopped := make(chan struct{})
		go func() { gleann.StopStartedPlugins(signalStopGrace); close(stopped) }()
		select {
		case <-stopped:
			time.Sleep(200*time.Millisecond - time.Since(start))
		case <-ch: // a second signal: do not wait
		}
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
	llamaGuard.released = true
	if llamaGuard.ch != nil {
		signal.Stop(llamaGuard.ch)
		close(llamaGuard.ch)
		llamaGuard.ch = nil
	}
}
