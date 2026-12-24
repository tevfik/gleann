//go:build !windows

package main

import (
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// TestSignalPluginProcess is not a test: TestSignalStopsPlugins runs the test
// binary as a plugin whose /convert never ends, and as the gleann command.
func TestSignalPluginProcess(t *testing.T) {
	switch os.Getenv("GLEANN_TEST_ROLE") {
	case "gleann":
		os.Args = []string{"gleann", "index", "build", "docs", "--docs", os.Getenv("GLEANN_TEST_DOCS"), "--instant"}
		_ = os.Setenv("GLEANN_TEST_ROLE", "plugin")
		_ = os.Setenv("HOME", os.Getenv("GLEANN_TEST_HOME")) // TestMain has set its own
		main()
		os.Exit(0)
	case "plugin":
	default:
		t.Skip("helper process")
	}
	signal.Ignore(syscall.SIGHUP)
	ln, err := net.Listen("tcp", os.Getenv("GLEANN_TEST_PLUGIN_ADDR"))
	if err != nil {
		os.Exit(3)
	}
	_ = os.WriteFile(os.Getenv("GLEANN_TEST_PID"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/convert", func(http.ResponseWriter, *http.Request) {
		_ = os.WriteFile(os.Getenv("GLEANN_TEST_PID")+".busy", nil, 0o644)
		time.Sleep(time.Minute)
	})
	_ = http.Serve(ln, mux)
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s was not written", filepath.Base(path))
}

// A plugin that gleann started ends with it, however gleann is stopped.
func TestSignalStopsPlugins(t *testing.T) {
	signals := []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}
	if pluginsDieWithGleann {
		signals = append(signals, syscall.SIGKILL)
	}
	for _, sig := range signals {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			addr := l.Addr().String()
			l.Close()
			docs := filepath.Join(dir, "docs")
			cfg := filepath.Join(dir, "home", ".gleann")
			for _, d := range []string{docs, cfg} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			writeFile := func(path, data string) {
				if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(filepath.Join(docs, "a.html"), "<p>text</p>")
			writeFile(filepath.Join(cfg, "plugins.json"), `{"plugins":[{"name":"docs","url":"http://`+addr+`",
				"command":[`+strconv.Quote(os.Args[0])+`,"-test.run=^TestSignalPluginProcess$"],
				"capabilities":["document-extraction"],"extensions":[".html"]}]}`)
			pidFile := filepath.Join(dir, "pid")
			cmd := exec.Command(os.Args[0], "-test.run=^TestSignalPluginProcess$")
			cmd.Env = append(os.Environ(), "GLEANN_TEST_HOME="+filepath.Join(dir, "home"), "GLEANN_TEST_ROLE=gleann", "GLEANN_TEST_DOCS="+docs,
				"GLEANN_TEST_PLUGIN_ADDR="+addr, "GLEANN_TEST_PID="+pidFile)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // the signal goes to gleann alone
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			waitForFile(t, pidFile+".busy")
			data, _ := os.ReadFile(pidFile)
			pid, err := strconv.Atoi(string(data))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			_ = cmd.Wait()
			for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					return
				}
				if time.Now().After(end) {
					t.Fatal("the plugin outlived gleann")
				}
			}
		})
	}
}
