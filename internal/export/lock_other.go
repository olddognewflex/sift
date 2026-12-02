//go:build !unix

package export

import "os"

// lockRun is a no-op here. On Windows a real lock needs LockFileEx from
// golang.org/x/sys, which Sift does not depend on. Without it, two exports
// of the same run started at the same time may drop each other's index
// entries (the documents themselves are still written atomically); run
// them one at a time.
func lockRun(*os.Root, bool) (func(), error) {
	return func() {}, nil
}
