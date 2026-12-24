package service

import (
	"fmt"
	"os"
	"strings"
)

// processStartID identifies the process that has pid now: the time it started,
// in clock ticks since a boot that is named as well. It is "" when unknown.
func processStartID(pid int) string {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return ""
	}
	// The second field, the command name, may itself hold spaces and brackets.
	_, rest, ok := strings.Cut(string(stat[max(strings.LastIndexByte(string(stat), ')'), 0):]), " ")
	fields := strings.Fields(rest) // from field 3, the state
	if !ok || len(fields) < 20 {
		return ""
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(boot)) + "/" + fields[19] // field 22, starttime
}
