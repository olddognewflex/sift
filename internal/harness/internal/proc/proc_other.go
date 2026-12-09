//go:build !unix

package proc

import "os/exec"

func setProcessGroup(*exec.Cmd) {}

func terminate(cmd *exec.Cmd) error { return cmd.Process.Kill() }

func killGroup(*exec.Cmd) {}

// permanentStartError adds nothing to the portable checks in
// startFailureKind outside unix, so a platform-specific permanent error,
// such as Windows' ERROR_BAD_EXE_FORMAT, costs one retry.
func permanentStartError(error) bool { return false }
