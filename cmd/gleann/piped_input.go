package main

import (
	"fmt"
	"io"
	"os"
	"time"
)

// How long `gleann ask "question"` waits for the first byte on a stdin that is
// not a terminal. Agents, IDEs and services start commands with an open stdin
// that never sends anything nor ends; a real pipe may take a while to start.
const (
	socketWait = 2 * time.Second
	pipeWait   = 10 * time.Second
	noticeWait = 2 * time.Second
)

// pipedWait is the wait for in; 0 means as long as it takes, for a question
// that can only come from there.
func pipedWait(in *os.File, haveQuestion bool) time.Duration {
	if !haveQuestion {
		return 0
	}
	if fi, err := in.Stat(); err == nil && fi.Mode()&os.ModeNamedPipe != 0 {
		return pipeWait
	}
	return socketWait
}

// readPiped returns what in holds up to its end. If its first byte takes longer
// than wait (0: forever), it returns "" and says so on stderr.
func readPiped(in io.Reader, wait time.Duration) string {
	first := make(chan struct{})
	all := make(chan string, 1)
	go func() {
		buf := make([]byte, 1)
		n, err := io.ReadFull(in, buf)
		close(first)
		if err != nil {
			all <- ""
			return
		}
		rest, _ := io.ReadAll(in)
		all <- string(buf[:n]) + string(rest)
	}()
	var giveUp <-chan time.Time
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		giveUp = t.C
	}
	notice := time.NewTimer(noticeWait)
	defer notice.Stop()
	for {
		select {
		case <-first:
			return <-all
		case <-giveUp:
			fmt.Fprintln(os.Stderr, "note: stdin is open but sends nothing; going on without it (< /dev/null avoids the wait)")
			return ""
		case <-notice.C:
			if wait != socketWait {
				fmt.Fprintln(os.Stderr, "waiting for input on stdin ...")
			}
		}
	}
}
