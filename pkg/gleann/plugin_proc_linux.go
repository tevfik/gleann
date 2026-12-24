package gleann

import (
	"os/exec"
	"syscall"
)

// dieWithParent makes the kernel stop a plugin whose gleann was killed (kill
// -9, out of memory), when nothing in gleann can run any more.
func dieWithParent(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
