package service

import (
	"errors"
	"net"
	"net/http"
	"time"
)

// ErrExited means the server process ended while WaitReady was watching it.
var ErrExited = errors.New("gleann server exited during startup; see: gleann service logs")

const readyPollInterval = 100 * time.Millisecond

// WaitReady watches a server launched by Start until it answers GET /health.
// It returns true once the server answers, false when the timeout passes while
// the process is still alive (loading a large model takes a while), and
// ErrExited when the process ends first.
func WaitReady(timeout time.Duration) (bool, error) {
	client := &http.Client{
		Timeout: time.Second,
		// The server is local: never send the probe through HTTP_PROXY.
		Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
	}
	deadline := time.Now().Add(timeout)
	for {
		st := GetStatus()
		if !st.Running {
			return false, ErrExited
		}
		if resp, err := client.Get("http://" + dialAddr(st.Addr) + "/health"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true, nil
			}
		}
		if !time.Now().Before(deadline) {
			return false, nil
		}
		time.Sleep(readyPollInterval)
	}
}

// dialAddr turns a listen address into one a local client can connect to:
// a wildcard host becomes the loopback address of the same family.
func dialAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

// addrInUse reports whether something already accepts connections on addr.
func addrInUse(addr string) bool {
	conn, err := net.DialTimeout("tcp", dialAddr(addr), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}
