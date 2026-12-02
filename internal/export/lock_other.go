//go:build !(darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos)

package export

import (
	"context"
	"os"
	"runtime"
)

// lockRun on platforms without flock (Windows, Solaris, AIX, Plan 9, …):
// Sift cannot serialize export index updates here, and without that two
// exports of one run could silently drop each other's index entries. So
// a writing export is refused before anything is written, and only dry
// runs, which write nothing and need no lock, are allowed.
func lockRun(ctx context.Context, root *os.Root, exclusive bool) (func(), error) {
	return noLock(runtime.GOOS)(ctx, root, exclusive)
}
