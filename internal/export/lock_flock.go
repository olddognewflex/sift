//go:build (darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) && !sift_nolock

package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	unlock, err := flockWait(ctx, f, how, nil)
	if err != nil && err != ctx.Err() {
		return nil, fmt.Errorf("lock run directory: %w", err)
	}
	return unlock, err
}

// lockRepo takes the exclusive export lock of repository repo in the runs
// directory runsDir, and returns the function that releases it. Like
// lockRun it waits, calling waiting (if not nil) once when it starts to,
// and returns ctx.Err() as soon as ctx is cancelled.
//
// The lock is a file in runsDir, outside every run, named after the
// repository's recorded path (repoLockName). It is never deleted:
// removing a flock file races with an export that has just opened it,
// which would then lock a file no one else can see. O_NOFOLLOW refuses
// a lock file that is a symbolic link; the name is a single component, so
// that is all os.Root would check, and os.Root's openat with O_CREATE can
// fail with ENOENT when two exports create the file at once (macOS).
func lockRepo(ctx context.Context, runsDir, repo string, waiting func()) (func(), error) {
	f, err := os.OpenFile(filepath.Join(runsDir, repoLockName(repo)), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return nil, fmt.Errorf("lock repository exports: %w; nothing was exported", err)
	}
	unlock, err := flockWait(ctx, f, syscall.LOCK_EX, waiting)
	if err != nil && err != ctx.Err() {
		return nil, fmt.Errorf("lock repository exports: %w; nothing was exported", err)
	}
	return unlock, err
}

// flockWait takes a flock of kind how on f, polling while another holder
// has it, and returns the function that releases it and closes f. It
// calls waiting (if not nil) the first time the lock is busy. On error,
// or as soon as ctx is cancelled, it closes f; cancellation returns
// ctx.Err() itself, unwrapped, so callers can compare it.
func flockWait(ctx context.Context, f *os.File, how int, waiting func()) (func(), error) {
	wait := lockWaitMin
	for {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		switch {
		case err == nil:
			// select may pick the timer over a cancellation that became
			// ready with it; a cancelled export must not go on holding
			// the lock.
			if err := ctx.Err(); err != nil {
				f.Close() // closing releases the lock
				return nil, err
			}
			return func() {
				syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				f.Close() // closing releases the lock too
			}, nil
		case errors.Is(err, syscall.EINTR):
			continue
		case !errors.Is(err, syscall.EWOULDBLOCK):
			f.Close()
			return nil, err
		}
		if waiting != nil {
			waiting()
			waiting = nil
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
