package service

import (
	"strings"
	"testing"
)

func TestIsProcessAlive_RejectsNonPositivePID(t *testing.T) {
	for _, pid := range []int{0, -1, -999} {
		if isProcessAlive(pid) {
			t.Errorf("isProcessAlive(%d) = true, want false", pid)
		}
	}
}

func TestValidateServiceAddr_RejectsInjection(t *testing.T) {
	for _, bad := range []string{
		"127.0.0.1:8081\nExecStartPre=/bin/sh",
		"127.0.0.1:8081 --extra",
		"127.0.0.1:8081%s",
		`"127.0.0.1:8081"`,
		"not-a-hostport",
	} {
		if err := validateServiceAddr(bad); err == nil {
			t.Errorf("validateServiceAddr(%q) = nil, want error", bad)
		}
	}
	if err := validateServiceAddr("127.0.0.1:8081"); err != nil {
		t.Errorf("valid addr rejected: %v", err)
	}
	if q := systemdQuote("/opt/my%app/bin"); !strings.Contains(q, "%%") {
		t.Errorf("systemdQuote did not escape %%: %q", q)
	}
}
