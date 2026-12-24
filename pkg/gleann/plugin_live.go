package gleann

import (
	"sync"
	"sync/atomic"
	"time"
)

// livePlugins are the plugin processes started by all managers of this process
// and not yet reaped. A signal ends a command without running its deferred
// PluginManager.Close, and the plugins went on running, holding their ports.
var livePlugins struct {
	mu    sync.Mutex
	procs map[pluginProcess]struct{}
}

// OnPluginStart, when set, is called before a plugin process is started. The
// command line uses it to watch for signals from then on.
var OnPluginStart func()

// pluginsStopping is set while StopStartedPlugins runs: nothing is started then.
var pluginsStopping atomic.Bool

func trackPlugin(p pluginProcess) {
	livePlugins.mu.Lock()
	if livePlugins.procs == nil {
		livePlugins.procs = map[pluginProcess]struct{}{}
	}
	livePlugins.procs[p] = struct{}{}
	livePlugins.mu.Unlock()
	go func() {
		<-p.exited
		livePlugins.mu.Lock()
		delete(livePlugins.procs, p)
		livePlugins.mu.Unlock()
	}()
}

// StopStartedPlugins stops every plugin process this process started and that
// still runs: an interrupt first, a kill after grace. For a command that is
// about to exit on a signal.
func StopStartedPlugins(grace time.Duration) {
	pluginsStopping.Store(true)
	defer pluginsStopping.Store(false)
	livePlugins.mu.Lock()
	procs := make([]pluginProcess, 0, len(livePlugins.procs))
	for p := range livePlugins.procs {
		procs = append(procs, p)
	}
	livePlugins.mu.Unlock()
	stopPlugins(procs, grace)
}
