//go:build unix

package export

import (
	"errors"
	"os"
	"syscall"
)

// lockRun takes an advisory flock on the run directory itself, through
// root, and returns the function that releases it. exclusive asks for
// LOCK_EX, otherwise LOCK_SH. It blocks until the lock is granted.
//
// Locking the directory, rather than a lock file, creates nothing in the
// run, so a refused or dry-run export leaves the run exactly as it was.
// flock locks belong to the open file description, so two exports in one
// process exclude each other just as two processes do.
func lockRun(root *os.Root, exclusive bool) (func(), error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	for {
		err = syscall.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close() // closing releases the lock too
	}, nil
}
