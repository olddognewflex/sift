//go:build !(darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) || sift_nolock

package export

import (
	"context"
	"os"
	"runtime"
)

// The sift_nolock build tag selects this file on any platform, so the
// fallback can be tested where flock exists: go test -tags sift_nolock ./...
// (make test-nolock).

// WritesSupported reports whether this platform can export (write), not
// only dry-run. Here it cannot: see lockRun.
func WritesSupported() bool { return false }

// lockRun on platforms without flock (Windows, Solaris, AIX, Plan 9, …):
// Sift cannot serialize export index updates here, and without that two
// exports of one run could silently drop each other's index entries. So
// a writing export is refused before anything is written, and only dry
// runs, which write nothing and need no lock, are allowed.
func lockRun(ctx context.Context, root *os.Root, exclusive bool) (func(), error) {
	return noLock(runtime.GOOS)(ctx, root, exclusive)
}

// lockRepo on platforms without flock refuses, like a writing lockRun:
// only writing tkt exports take it, and they cannot run here.
func lockRepo(ctx context.Context, _, _ string, _ func()) (func(), error) {
	return noLock(runtime.GOOS)(ctx, nil, true)
}
