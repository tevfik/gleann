//go:build !windows && !linux

package service

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// processStartID identifies the process that has pid now by the time it
// started. It is "" when unknown.
func processStartID(pid int) string {
	cmd := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid))
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.Join(strings.Fields(string(out)), " ")
}
