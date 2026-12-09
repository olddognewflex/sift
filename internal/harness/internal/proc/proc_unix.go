//go:build unix

package proc

import (
	"errors"
	"os/exec"
	"syscall"
)

// The harness runs in its own process group so that cancellation reaches any
// child processes it starts.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func terminate(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

func killGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// permanentStartError reports start errors, beyond the portable ones
// startFailureKind checks, that recur on every attempt: a file that is not
// a program (ENOEXEC), and a path that cannot resolve (ENOTDIR, ELOOP,
// ENAMETOOLONG).
func permanentStartError(err error) bool {
	for _, errno := range []syscall.Errno{syscall.ENOEXEC, syscall.ENOTDIR, syscall.ELOOP, syscall.ENAMETOOLONG} {
		if errors.Is(err, errno) {
			return true
		}
	}
	return false
}
