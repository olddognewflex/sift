package export

import (
	"context"
	"go/build/constraint"
	"os"
	"path/filepath"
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
	for _, name := range []string{"lock_flock.go", "lock_other.go"} {
		data, err := os.ReadFile(name)
		mustT(t, err)
		line, _, _ := strings.Cut(string(data), "\n")
		expr, err := constraint.Parse(line)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		exprs[name] = expr
	}
	// Every GOOS in go tool dist list.
	for _, goos := range []string{"aix", "android", "darwin", "dragonfly", "freebsd", "illumos", "ios", "js", "linux", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows"} {
		tags := goosTags(goos)
		flock := exprs["lock_flock.go"].Eval(func(tag string) bool { return tags[tag] })
		other := exprs["lock_other.go"].Eval(func(tag string) bool { return tags[tag] })
		if flock == other {
			t.Errorf("GOOS=%s: lock_flock.go built %t, lock_other.go built %t; want exactly one", goos, flock, other)
		}
		if flock && !slices.Contains(hasFlockGOOS, goos) {
			t.Errorf("GOOS=%s has no syscall.Flock, but lock_flock.go is built for it", goos)
		}
		if flock && !slices.Contains(flockGOOS, goos) {
			t.Errorf("GOOS=%s is not in the flock-capable set, but lock_flock.go is built for it", goos)
		}
		if !flock && slices.Contains(flockGOOS, goos) {
			t.Errorf("GOOS=%s has flock, but gets the unsupported fallback", goos)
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
