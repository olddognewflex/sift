package export

import (
	"context"
	"fmt"
	"go/build/constraint"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// Platforms whose syscall package has Flock, and the subset that uses it:
// the repo's flock-capable set (see internal/cli/term_*.go) plus illumos,
// which has Flock even though solaris does not.
var (
	hasFlockGOOS = []string{"darwin", "ios", "freebsd", "netbsd", "openbsd", "dragonfly", "linux", "android", "illumos"}
	flockGOOS    = []string{"darwin", "ios", "freebsd", "netbsd", "openbsd", "dragonfly", "linux", "android", "illumos"}
)

// goosTags returns the build tags that hold for goos, including the ones
// it implies (ios → darwin, android → linux, illumos → solaris, unix).
func goosTags(goos string) map[string]bool {
	tags := map[string]bool{goos: true}
	switch goos {
	case "ios":
		tags["darwin"] = true
	case "android":
		tags["linux"] = true
	case "illumos":
		tags["solaris"] = true
	}
	switch goos {
	case "aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "linux", "netbsd", "openbsd", "solaris":
		tags["unix"] = true
	}
	return tags
}

// TestLockBuildTags checks, for every GOOS, that exactly one lock file is
// built, that the flock one is built only where syscall.Flock exists
// (Solaris and AIX are unix but have no Flock), and that every platform in
// the flock-capable set gets it.
func TestLockBuildTags(t *testing.T) {
	exprs := map[string]constraint.Expr{}
	for _, name := range []string{"lock_flock.go", "lock_flock_test.go", "lock_other.go"} {
		data, err := os.ReadFile(name)
		mustT(t, err)
		line, _, _ := strings.Cut(string(data), "\n")
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		exprs[name] = expr
	}
	// Every GOOS in go tool dist list, with and without the sift_nolock
	// tag that forces the fallback.
	for _, goos := range []string{"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows"} {
		for _, nolock := range []bool{false, true} {
			tags := goosTags(goos)
			tags["sift_nolock"] = nolock
			built := func(name string) bool { return exprs[name].Eval(func(tag string) bool { return tags[tag] }) }
			flock, other := built("lock_flock.go"), built("lock_other.go")
			where := fmt.Sprintf("GOOS=%s sift_nolock=%t", goos, nolock)
			if flock == other {
				t.Errorf("%s: lock_flock.go built %t, lock_other.go built %t; want exactly one", where, flock, other)
			}
			if built("lock_flock_test.go") != flock {
				t.Errorf("%s: lock_flock_test.go must build exactly when lock_flock.go does", where)
			}
			if flock && !slices.Contains(hasFlockGOOS, goos) {
				t.Errorf("%s: no syscall.Flock, but lock_flock.go is built", where)
			}
			if flock && nolock {
				t.Errorf("%s: sift_nolock must select the fallback", where)
			}
			if !flock && !nolock && slices.Contains(flockGOOS, goos) {
				t.Errorf("%s: has flock, but gets the unsupported fallback", where)
			}
		}
	}
}

func TestRunWithoutLockRefusesWritesButAllowsDryRun(t *testing.T) {
	acquireLock = noLock("plan9")
	t.Cleanup(func() { acquireLock = lockRun })
	run := fixtureRun(t)
	root := testRoot(run)
	before := tree(t, root)
	res, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
	if err == nil {
		t.Fatalf("a writing export without a lock succeeded: %v", itemIDs(res.Items))
	}
	for _, want := range []string{"cannot serialize export index updates on plan9", "exporting is not supported here", "--dry-run"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q: %v", want, err)
		}
	}
	if len(res.Items) != 0 {
		t.Errorf("refused export reported items: %v", itemIDs(res.Items))
	}
	sameTree(t, before, tree(t, root))
	absent(t, filepath.Join(run.Dir, storage.ExportDir))

	o := opts(run, now1, contract.StateConfirmed)
	o.DryRun = true
	res, err = Run(context.Background(), o)
	if err != nil {
		t.Fatalf("a dry run needs no lock: %v", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"CORR-001:would write"}) {
		t.Errorf("dry run items = %v", got)
	}
	sameTree(t, before, tree(t, root))
}

// requireWrites skips a test that needs a successful writing export, which
// platforms without a run lock refuse (see lock_other.go; simulate with
// -tags sift_nolock).
func requireWrites(t *testing.T) {
	t.Helper()
	if !WritesSupported() {
		t.Skip("this platform cannot lock a run, so exports are dry-run only (WritesSupported is false)")
	}
}

// writeOrPreview turns o into a dry run where writes are unsupported, for
// tests of refusals that a dry run reaches the same way (index checks).
func writeOrPreview(o Options) Options {
	o.DryRun = o.DryRun || !WritesSupported()
	return o
}

// writeAction is the action writeOrPreview's export reports for a new
// document.
func writeAction() Action {
	if WritesSupported() {
		return ActionWrote
	}
	return ActionWouldWrite
}

// TestRunNativeFallback runs only where writes are unsupported, with the
// platform's real lock (no acquireLock seam): a writing export is refused
// with nothing written, and a dry run works.
func TestRunNativeFallback(t *testing.T) {
	if WritesSupported() {
		t.Skip("this platform can export; the fallback is covered by TestRunWithoutLockRefusesWritesButAllowsDryRun and -tags sift_nolock")
	}
	run := fixtureRun(t)
	root := testRoot(run)
	before := tree(t, root)
	res, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk))
	if err == nil {
		t.Fatalf("a writing export succeeded without a lock: %v", itemIDs(res.Items))
	}
	for _, want := range []string{"cannot serialize export index updates on " + runtime.GOOS, "exporting is not supported here (use --dry-run to preview)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q: %v", want, err)
		}
	}
	if len(res.Items) != 0 {
		t.Errorf("refused export reported items: %v", itemIDs(res.Items))
	}
	sameTree(t, before, tree(t, root))

	o := opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk)
	o.DryRun = true
	res, err = Run(context.Background(), o)
	if err != nil {
		t.Fatalf("a dry run needs no lock: %v", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:would write", "CORR-001:would write"}) {
		t.Errorf("dry run items = %v", got)
	}
	sameTree(t, before, tree(t, root))
}
