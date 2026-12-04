//go:build !unix

package export

import "os/exec"

// ownProcessGroup is a no-op where Unix process groups do not exist.
func ownProcessGroup(*exec.Cmd) {}
