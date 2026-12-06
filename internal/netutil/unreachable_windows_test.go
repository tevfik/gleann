//go:build windows

package netutil

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
)

func TestIsHostUnreachableWinsockErrnos(t *testing.T) {
	for _, errno := range []syscall.Errno{wsaehostunreach, wsaenetunreach} {
		err := &url.Error{Op: "Post", URL: "http://x", Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connectex", errno)}}
		if !IsHostUnreachable(fmt.Errorf("embedding: %w", err)) {
			t.Errorf("Winsock errno %d not recognised", errno)
		}
	}
}
