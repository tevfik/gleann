//go:build !windows

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/testenv"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The service manager starts gleann without the environment of the shell that
// installed it, so the unit has to name the config directory.
func TestInstallKeepsConfigDir(t *testing.T) {
	setHome(t)
	pathWithRecorder(t, "systemctl", "launchctl")
	dir := filepath.Join(t.TempDir(), "my data 100%h & more")
	t.Setenv("GLEANN_CONFIG_DIR", dir)

	if err := installSystemd("/opt/gleann", "127.0.0.1:7000"); err != nil {
		t.Fatal(err)
	}
	unit := readFile(t, systemdUnitPath())
	escaped := strings.ReplaceAll(dir, "%", "%%")
	for _, want := range []string{
		`Environment="GLEANN_CONFIG_DIR=` + escaped + `"` + "\n",
		"StandardOutput=append:" + escaped + "/server.log\n",
		"StandardError=append:" + escaped + "/server.log\n",
	} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	// systemd and launchd do not create the directory of the log file.
	if _, err := os.Stat(dir); err != nil {
		t.Error(err)
	}

	if err := installLaunchd("/opt/gleann", "127.0.0.1:7000"); err != nil {
		t.Fatal(err)
	}
	plist := readFile(t, launchdPlistPath())
	want := "<key>GLEANN_CONFIG_DIR</key>\n        <string>" + strings.ReplaceAll(dir, "&", "&amp;") + "</string>"
	if !strings.Contains(plist, want) {
		t.Errorf("plist lacks %q:\n%s", want, plist)
	}

	t.Setenv("GLEANN_CONFIG_DIR", "")
	if err := installSystemd("/opt/gleann", "127.0.0.1:7000"); err != nil {
		t.Fatal(err)
	}
	if unit := readFile(t, systemdUnitPath()); strings.Contains(unit, "GLEANN_CONFIG_DIR") {
		t.Errorf("unit names a config directory that was not set:\n%s", unit)
	}
}

// systemd accepts neither quotes nor backslashes in the path of a program, and
// reports that only when it starts the unit.
func TestInstallSystemdRefusesUnusablePath(t *testing.T) {
	setHome(t)
	pathWithRecorder(t, "systemctl")
	for _, bin := range []string{"/home/o'neil/gleann", `/opt/a"b/gleann`, `/opt/a\b/gleann`} {
		if err := installSystemd(bin, "127.0.0.1:7000"); err == nil {
			t.Errorf("installSystemd(%s) = nil, want an error", bin)
		}
		if systemdInstalled() {
			t.Fatalf("a unit was written for %s", bin)
		}
	}
}

func TestInstallMakesBinaryPathAbsolute(t *testing.T) {
	setHome(t)
	pathWithRecorder(t, "systemctl", "launchctl")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := fakeBin(t, dir, "gleann", "exit 0")
	t.Chdir(dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	unit := systemdUnitPath()
	if runtime.GOOS == "darwin" {
		unit = launchdPlistPath()
	}
	for _, name := range []string{"./gleann", "gleann"} {
		if err := Install(name, "127.0.0.1:7000"); err != nil {
			t.Fatal(err)
		}
		if body := readFile(t, unit); !strings.Contains(body, bin) {
			t.Errorf("--bin %s: the service does not name %s:\n%s", name, bin, body)
		}
	}
}

// A service installed with --port listens there, not on the configured address.
func TestStatusNamesInstalledAddress(t *testing.T) {
	setHome(t)
	tools := t.TempDir()
	pid := strconv.Itoa(os.Getpid())
	fakeBin(t, tools, "systemctl", `[ "$2" = show ] && echo `+pid+`; exit 0`)
	fakeBin(t, tools, "launchctl", `[ "$1" = list ] && echo '"PID" = `+pid+`;'; exit 0`)
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := Install("/opt/gleann", "127.0.0.1:9333"); err != nil {
		t.Fatal(err)
	}
	if st := GetStatus(); !st.Running || st.Addr != "127.0.0.1:9333" {
		t.Errorf("status = %+v, want running on 127.0.0.1:9333", st)
	}
	if err := installLaunchd("/opt/gleann", "127.0.0.1:9334"); err != nil {
		t.Fatal(err)
	}
	if got := installedAddr(launchdPlistPath()); got != "127.0.0.1:9334" {
		t.Errorf("address in the plist = %q", got)
	}
}

// After a reboot the recorded PID can belong to any other program, which
// `service stop` must not stop.
func TestStopSparesLaterProcessWithSamePID(t *testing.T) {
	setHome(t)
	bin := fakeBin(t, t.TempDir(), "gleann", "exec sleep 60")
	if err := Start(bin, testenv.FreeAddr(t)); err != nil {
		t.Fatal(err)
	}
	old := GetStatus()
	if !old.Running {
		t.Fatal("server not running")
	}
	record := readFile(t, pidFile())
	if err := Stop(); err != nil {
		t.Fatal(err)
	}

	other := exec.Command("sleep", "60")
	if runtime.GOOS != "linux" {
		time.Sleep(1100 * time.Millisecond) // ps tells start times in seconds
	}
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = other.Wait(); close(exited) }()
	defer func() { _ = other.Process.Kill(); <-exited }()
	record = strings.Replace(record, strconv.Itoa(old.PID), strconv.Itoa(other.Process.Pid), 1)
	if err := os.WriteFile(pidFile(), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := Stop(); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("Stop = %v, want 'not running'", err)
	}
	select {
	case <-exited:
		t.Error("Stop ended a program that is not the gleann server")
	case <-time.After(300 * time.Millisecond):
	}
}

// Starts at the same time launch one server.
func TestConcurrentStartsLaunchOneServer(t *testing.T) {
	setHome(t)
	launched := filepath.Join(t.TempDir(), "launched")
	bin := fakeBin(t, t.TempDir(), "gleann", `echo x >> "`+launched+`"; exec sleep 60`)
	addr := testenv.FreeAddr(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = Start(bin, addr) }()
	}
	wg.Wait()
	defer Stop()
	started := 0
	for _, err := range errs {
		if err == nil {
			started++
		} else if !strings.Contains(err.Error(), "already running") {
			t.Errorf("Start = %v", err)
		}
	}
	if started != 1 {
		t.Errorf("%d of %d starts launched a server, want 1", started, len(errs))
	}
	if left, _ := filepath.Glob(filepath.Join(gleannDir(), "*.lock")); len(left) > 0 {
		t.Errorf("lock file left behind: %v", left)
	}
}

// `gleann serve` gives open requests 5 seconds before it closes its databases;
// Stop must not kill it in the middle of that.
func TestStopWaitsForShutdown(t *testing.T) {
	if testing.Short() {
		t.Skip("takes 6 seconds")
	}
	setHome(t)
	dir := t.TempDir()
	ready, done := filepath.Join(dir, "ready"), filepath.Join(dir, "done")
	bin := fakeBin(t, dir, "gleann", `trap 'sleep 6; echo x > "`+done+`"; exit 0' INT
echo x > "`+ready+`"
while :; do sleep 0.1; done`)
	if err := Start(bin, testenv.FreeAddr(t)); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Error("the server was killed before it had shut down")
	}
}

func TestLogsCountsWholeLines(t *testing.T) {
	setHome(t)
	if err := os.MkdirAll(gleannDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logFile(), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[int]string{1: "three\n", 2: "two\nthree\n", 9: "one\ntwo\nthree\n"} {
		if got, err := Logs(n); err != nil || got != want {
			t.Errorf("Logs(%d) = %q, %v, want %q", n, got, err, want)
		}
	}
}
