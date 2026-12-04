//go:build unix

package export

import (
	"os/exec"
	"syscall"
)

// ownProcessGroup starts cmd in a process group of its own, so the
// terminal's SIGINT (Ctrl-C) reaches Sift but not tkt, and makes
// cancelling cmd kill the whole group, so nothing tkt started is left
// holding its output open.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
