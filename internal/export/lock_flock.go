//go:build (darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) && !sift_nolock

package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// WritesSupported reports whether this platform can export (write), not
// only dry-run: it can lock a run to serialize index updates.
func WritesSupported() bool { return true }

// Lock polling: start at lockWaitMin and back off by half again each
// time, up to lockWaitMax, so a short wait is noticed quickly and a long
// one costs little.
const (
	lockWaitMin = 10 * time.Millisecond
	lockWaitMax = 200 * time.Millisecond
)

// lockRun takes an advisory flock on the run directory itself, through
// root, and returns the function that releases it. exclusive asks for
// LOCK_EX, otherwise LOCK_SH. It waits while another export holds the
// lock, but returns ctx.Err() as soon as ctx is cancelled, so Ctrl-C
// interrupts the wait.
//
// Locking the directory, rather than a lock file, creates nothing in the
// run, so a refused or dry-run export leaves the run exactly as it was.
// flock locks belong to the open file description, so two exports in one
// process exclude each other just as two processes do.
func lockRun(ctx context.Context, root *os.Root, exclusive bool) (func(), error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, fmt.Errorf("lock run directory: %w", err)
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	wait := lockWaitMin
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		switch {
		case err == nil:
			return func() {
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close() // closing releases the lock too
			}, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case !errors.Is(err, syscall.EWOULDBLOCK):
			f.Close()
			return nil, fmt.Errorf("lock run directory: %w", err)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
		wait = min(wait*3/2, lockWaitMax)
	}
}
