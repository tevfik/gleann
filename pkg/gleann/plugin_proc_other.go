//go:build !linux

package gleann

import "os/exec"

func dieWithParent(*exec.Cmd) {}
