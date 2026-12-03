//go:build (darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) && !sift_nolock

package export

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// withLockedHook sets lockedHook for one test.
func withLockedHook(t *testing.T, hook func(*storage.Run)) {
	t.Helper()
	lockedHook = hook
	t.Cleanup(func() { lockedHook = nil })
}

// tryLock reports whether a non-blocking flock of the given kind on the
// run directory would be granted now.
func tryLock(t *testing.T, run *storage.Run, how int) bool {
	t.Helper()
	f, err := os.Open(run.Dir)
	mustT(t, err)
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
	if err == nil {
		mustT(t, syscall.Flock(int(f.Fd()), syscall.LOCK_UN))
		return true
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal(err)
	}
	return false
}

func TestRunConcurrentExportsKeepBothEntries(t *testing.T) {
	setA := []contract.ValidationState{contract.StateConfirmed}
	setB := []contract.ValidationState{contract.StateSupportedRisk, contract.StateNeedsInvestigation}
	for i := range 25 {
		run := fixtureRun(t)
		// Each export waits in the hook, while holding the lock, for the
		// other to arrive or for 20ms. With the lock, the other cannot
		// arrive, so this only delays. Without it, both read the index
		// before either writes it, and one entry is lost every time.
		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		withLockedHook(t, func(*storage.Run) {
			arrived.Done()
			select {
			case <-both:
			case <-time.After(20 * time.Millisecond):
			}
		})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j, states := range [][]contract.ValidationState{setA, setB} {
			wg.Go(func() { _, errs[j] = Run(context.Background(), opts(run, now1, states...)) })
		}
		wg.Wait()
		mustT(t, errors.Join(errs...))
		if got := entryIDs(readIndexT(t, run)); !slices.Equal(got, []string{"ARCH-001", "CORR-001", "CORR-002"}) {
			t.Fatalf("iteration %d: index entries = %v, want both selections", i, got)
		}
	}
}

func TestRunHoldsExclusiveLockUntilDone(t *testing.T) {
	run := fixtureRun(t)
	aHolds, release, bHolds := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	withLockedHook(t, func(*storage.Run) {
		if calls.Add(1) == 1 {
			close(aHolds)
			<-release
			return
		}
		close(bHolds)
	})
	errA, errB := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
		errA <- err
	}()
	<-aHolds
	// Deterministic: while A is inside Run, the run is locked exclusively.
	if tryLock(t, run, syscall.LOCK_SH) {
		t.Error("an export in progress should hold the run's lock exclusively")
	}
	go func() {
		_, err := Run(context.Background(), opts(run, now1, contract.StateSupportedRisk))
		errB <- err
	}()
	// B must wait for A. (A wrong pass here is possible on a slow machine;
	// a wrong failure is not.)
	select {
	case <-bHolds:
		t.Error("a second export got the lock while the first held it")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	mustT(t, <-errA)
	<-bHolds
	mustT(t, <-errB)
	if !tryLock(t, run, syscall.LOCK_EX) {
		t.Error("the lock should be released after both exports")
	}
	if got := entryIDs(readIndexT(t, run)); !slices.Equal(got, []string{"ARCH-001", "CORR-001"}) {
		t.Errorf("index entries = %v", got)
	}
}

func TestRunDryRunLockIsShared(t *testing.T) {
	run := fixtureRun(t)
	held, release := make(chan struct{}), make(chan struct{})
	withLockedHook(t, func(*storage.Run) { close(held); <-release })
	done := make(chan error, 1)
	go func() {
		o := opts(run, now1, contract.StateConfirmed)
		o.DryRun = true
		_, err := Run(context.Background(), o)
		done <- err
	}()
	<-held
	if !tryLock(t, run, syscall.LOCK_SH) {
		t.Error("a dry run should take the lock shared")
	}
	if tryLock(t, run, syscall.LOCK_EX) {
		t.Error("a dry run should still exclude writers")
	}
	close(release)
	mustT(t, <-done)
}

func TestRunReleasesLockOnEveryPath(t *testing.T) {
	// A refusal after the lock is taken: the index belongs to another run.
	run := fixtureRun(t)
	mustT(t, run.WriteJSON(storage.ExportIndexFile, &contract.ExportIndex{
		Header: contract.NewHeader(contract.KindExportIndex, "20200101T000000Z-abcdef"), Entries: []contract.ExportEntry{}}))
	if _, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed)); err == nil {
		t.Fatal("a foreign index should be refused")
	}
	if !tryLock(t, run, syscall.LOCK_EX) {
		t.Error("lock still held after a refused export")
	}

	// An interrupt after the lock is taken.
	run = fixtureRun(t)
	ctx, cancel := context.WithCancel(context.Background())
	withLockedHook(t, func(*storage.Run) { cancel() })
	if _, err := Run(ctx, opts(run, now1, contract.StateConfirmed)); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if !tryLock(t, run, syscall.LOCK_EX) {
		t.Error("lock still held after an interrupted export")
	}

	// A write failure partway through.
	run = fixtureRun(t)
	lockedHook = nil
	mustT(t, os.MkdirAll(run.Path("export/CORR-001.md/keep"), 0o755))
	if _, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed)); err == nil {
		t.Fatal("writing over a directory should fail")
	}
	if !tryLock(t, run, syscall.LOCK_EX) {
		t.Error("lock still held after a failed export")
	}
}

func TestRunLockWaitIsCancellable(t *testing.T) {
	run := fixtureRun(t)
	aHolds, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	withLockedHook(t, func(*storage.Run) {
		if calls.Add(1) == 1 {
			close(aHolds)
			<-release
			return
		}
		t.Error("the cancelled export got the lock")
	})
	errA := make(chan error, 1)
	go func() {
		_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
		errA <- err
	}()
	<-aHolds
	defer func() { // never leave A blocked, even on failure
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	errB := make(chan error, 1)
	go func() {
		_, err := Run(ctx, opts(run, now1, contract.StateSupportedRisk))
		errB <- err
	}()
	select {
	case err := <-errB:
		if err != context.Canceled {
			t.Errorf("err = %v, want context.Canceled itself", err)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("cancelled lock wait took %v", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a cancelled export kept waiting for the lock")
	}
	if tryLock(t, run, syscall.LOCK_SH) {
		t.Error("the first export should still hold the lock")
	}
	close(release)
	mustT(t, <-errA)
	absent(t, run.Path("export/ARCH-001.md"))
	if got := entryIDs(readIndexT(t, run)); !slices.Equal(got, []string{"CORR-001"}) {
		t.Errorf("index entries = %v; the cancelled export must record nothing", got)
	}
}
