//go:build (darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) && !sift_nolock

// QA Author — concurrency tests for the tkt target
// Break-It dimensions covered: concurrency (two exports of one run, or of
// two runs of one repository, at once must not both create its tickets;
// other repositories do not wait), interrupts (Ctrl-C while waiting).
package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// Two exports of the same run at once create each ticket once: the run's
// lock makes the second wait, then read the first one's tickets.
func TestRunConcurrentTktExportsOfOneRunCreateOnce(t *testing.T) {
	counter := filepath.Join(t.TempDir(), "n")
	run, log := tktRun(t, `n=$(( $(cat '`+counter+`' 2>/dev/null || echo 0) + 1 )); echo $n > '`+counter+`'; echo "{\"key\": \"K-$n\"}"`)
	all := []contract.ValidationState{contract.StateConfirmed, contract.StateSupportedRisk, contract.StateNeedsInvestigation}
	for i := range 5 {
		// Each export waits in the hook, holding the lock, for the other or
		// for 100ms. With the lock the other cannot arrive; without it both
		// read the empty index before either records a ticket.
		var arrived sync.WaitGroup
		arrived.Add(2)
		both := make(chan struct{})
		go func() { arrived.Wait(); close(both) }()
		withLockedHook(t, func(*storage.Run) {
			arrived.Done()
			select {
			case <-both:
			case <-time.After(100 * time.Millisecond):
			}
		})
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for j := range 2 {
			wg.Go(func() {
				o := tktOpts(run)
				o.States = all
				_, errs[j] = Run(context.Background(), o)
			})
		}
		wg.Wait()
		mustT(t, errors.Join(errs...))
		data, err := os.ReadFile(log)
		mustT(t, err)
		if n := strings.Count(string(data), "create\n"); n != 3 {
			t.Fatalf("iteration %d: %d creates for 3 findings, want 3:\n%s", i, n, data)
		}
		keys := map[string]bool{}
		for _, e := range readIndexT(t, run).Entries {
			keys[e.Key] = true
		}
		if len(keys) != 3 {
			t.Fatalf("iteration %d: index keys %v, want 3", i, keys)
		}
		// Start the next iteration from scratch.
		mustT(t, os.Remove(run.Path(storage.ExportIndexFile)))
		mustT(t, os.Remove(log))
	}
}

// tryRepoLock reports whether a non-blocking flock of the given kind on
// repo's export lock file in runsDir would be granted now. A missing file
// counts as free.
func tryRepoLock(t *testing.T, runsDir, repo string, how int) bool {
	t.Helper()
	f, err := os.Open(filepath.Join(runsDir, repoLockName(repo)))
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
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

// counterCreate is a fake tkt create that prints a new key each call.
func counterCreate(t *testing.T) string {
	counter := filepath.Join(t.TempDir(), "n")
	return `n=$(( $(cat '` + counter + `' 2>/dev/null || echo 0) + 1 )); echo $n > '` + counter + `'; echo "{\"key\": \"K-$n\"}"`
}

var allStates = []contract.ValidationState{contract.StateConfirmed, contract.StateSupportedRisk, contract.StateNeedsInvestigation}

// exportTwoRunsAtOnce runs a writing tkt export of each run at once, and
// returns the number of creates and the exports' errors. Each export
// waits in the hook, holding its run's lock, for the other or for 100ms.
// With the repository lock the other cannot arrive; without it both read
// the other's empty index before either records a ticket.
func exportTwoRunsAtOnce(t *testing.T, runs []*storage.Run, log string) (int, error) {
	t.Helper()
	var arrived sync.WaitGroup
	arrived.Add(2)
	both := make(chan struct{})
	go func() { arrived.Wait(); close(both) }()
	withLockedHook(t, func(*storage.Run) {
		arrived.Done()
		select {
		case <-both:
		case <-time.After(100 * time.Millisecond):
		}
	})
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for j := range 2 {
		wg.Go(func() {
			o := tktOpts(runs[j])
			o.States = allStates
			_, errs[j] = Run(context.Background(), o)
		})
	}
	wg.Wait()
	data, err := os.ReadFile(log)
	mustT(t, err)
	return strings.Count(string(data), "create\n"), errors.Join(errs...)
}

// resetExports removes every run's index and the tkt log.
func resetExports(t *testing.T, runs []*storage.Run, log string) {
	t.Helper()
	for _, r := range runs {
		if err := os.Remove(r.Path(storage.ExportIndexFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	mustT(t, os.Remove(log))
}

// Two exports of different runs of one repository at once create each
// ticket once: the repository's export lock makes the second wait, then
// reuse the first one's tickets.
func TestRunConcurrentTktExportsOfTwoRunsOfOneRepoCreateOnce(t *testing.T) {
	runs, log := tktRuns(t, counterCreate(t), "repo", "repo")
	for i := range 8 {
		n, err := exportTwoRunsAtOnce(t, runs, log)
		if err != nil {
			t.Fatalf("iteration %d: %v", i, err)
		}
		if n != 3 {
			t.Fatalf("iteration %d: %d creates for 3 fingerprints, want 3", i, n)
		}
		// One run created the tickets; the other reused them all.
		a, b := readIndexT(t, runs[0]).Entries, readIndexT(t, runs[1]).Entries
		creator, reuser := runs[0], runs[1]
		if len(a) > 0 && a[0].SourceRun != "" {
			creator, reuser, a, b = runs[1], runs[0], b, a
		}
		keys := map[string]bool{}
		for _, e := range a {
			keys[e.Key] = true
			if e.SourceRun != "" {
				t.Errorf("iteration %d: run %s entry %+v: want no source_run", i, creator.ID, e)
			}
		}
		for _, e := range b {
			keys[e.Key] = true
			if e.SourceRun != creator.ID {
				t.Errorf("iteration %d: run %s entry %+v: want source_run %s", i, reuser.ID, e, creator.ID)
			}
		}
		if len(a) != 3 || len(b) != 3 || len(keys) != 3 {
			t.Fatalf("iteration %d: %d and %d entries with keys %v, want 3 each sharing 3 keys", i, len(a), len(b), keys)
		}
		resetExports(t, runs, log)
	}
}

// Without the repository lock, the barrier above makes both exports file
// tickets (or trip over each other's pending creates), so the test above
// can fail.
//
// The lockedHook barrier alone runs before priorTickets, so a slow export
// could still read the other's finished index. The control therefore also
// holds each export's first tkt create until both exports have reached
// one, which is after both have read the other runs' indexes.
func TestTwoRunBarrierDetectsMissingRepoLock(t *testing.T) {
	acquireRepoLock = func(context.Context, string, string, func()) (func(), error) { return func() {}, nil }
	t.Cleanup(func() { acquireRepoLock = lockRepo })
	arrivals := t.TempDir()
	runs, log := tktRuns(t, createBarrier(arrivals, 2)+"; "+counterCreate(t), "repo", "repo")
	for i := range 3 {
		if n, err := exportTwoRunsAtOnce(t, runs, log); n == 3 && err == nil {
			t.Fatalf("iteration %d: 3 creates without the repository lock; the barrier no longer races the exports", i)
		}
		resetExports(t, runs, log)
		entries, err := os.ReadDir(arrivals)
		mustT(t, err)
		for _, e := range entries {
			mustT(t, os.Remove(filepath.Join(arrivals, e.Name())))
		}
	}
}

// createBarrier is shell for the fake tkt create that records its arrival
// in dir and waits, up to 5s, until n creates have arrived. An export that
// fails before creating anything leaves the other to time out, not hang.
func createBarrier(dir string, n int) string {
	return fmt.Sprintf(`touch '%[1]s'/$$; i=0; while [ $(ls '%[1]s' | wc -l) -lt %[2]d ] && [ $i -lt 100 ]; do sleep 0.05; i=$((i+1)); done`, dir, n)
}

// holdExport starts a writing tkt export of run and returns once it is
// in lockedHook, holding its locks, until the returned function lets it
// finish and returns its error. Other exports reaching the hook call
// others, if not nil.
func holdExport(t *testing.T, run *storage.Run, others func(*storage.Run)) func() error {
	t.Helper()
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	withLockedHook(t, func(r *storage.Run) {
		if r.ID == run.ID {
			close(held)
			<-release
		} else if others != nil {
			others(r)
		}
	})
	t.Cleanup(func() { once.Do(func() { close(release) }) }) // never leave it blocked
	errc := make(chan error, 1)
	go func() {
		o := tktOpts(run)
		o.States = allStates
		_, err := Run(context.Background(), o)
		errc <- err
	}()
	select {
	case <-held:
	case err := <-errc:
		t.Fatalf("export of run %s finished before holding its locks: %v", run.ID, err)
	}
	return func() error { once.Do(func() { close(release) }); return <-errc }
}

func repoOf(t *testing.T, run *storage.Run) string {
	t.Helper()
	m, err := run.Manifest()
	mustT(t, err)
	return m.Repository.Path
}

// Exports of different repositories hold different locks.
func TestRunTktExportsOfDifferentReposDoNotWait(t *testing.T) {
	runs, log := tktRuns(t, counterCreate(t), "a", "b")
	runsDir := filepath.Dir(runs[0].Dir)
	reachedB := make(chan struct{})
	finishA := holdExport(t, runs[0], func(*storage.Run) { close(reachedB) })
	if tryRepoLock(t, runsDir, repoOf(t, runs[0]), syscall.LOCK_EX) {
		t.Error("an export in progress should hold its repository's lock")
	}
	if !tryRepoLock(t, runsDir, repoOf(t, runs[1]), syscall.LOCK_EX) {
		t.Error("another repository's lock should be free")
	}
	errB := make(chan error, 1)
	go func() {
		o := tktOpts(runs[1])
		o.States = allStates
		_, err := Run(context.Background(), o)
		errB <- err
	}()
	select {
	case <-reachedB:
	case <-time.After(5 * time.Second):
		t.Error("an export of another repository waited for the first")
	}
	mustT(t, errors.Join(finishA(), <-errB))
	if n := strings.Count(calls(t, log)+" ", "create "); n != 6 {
		t.Errorf("%d creates, want 3 per repository", n)
	}
}

// Ctrl-C while waiting for the repository's lock stops the export at
// once, with nothing created or recorded.
func TestRunTktRepoLockWaitIsCancellable(t *testing.T) {
	runs, log := tktRuns(t, counterCreate(t), "repo", "repo")
	repo := repoOf(t, runs[0])
	finishA := holdExport(t, runs[0], func(*storage.Run) { t.Error("the cancelled export got past the repository lock") })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel once B announces its wait, so B is known to be inside the
	// repository lock wait (not still resolving the target) when it stops.
	msgs := &cancelOnLog{marker: "waiting for another tkt export", cancel: cancel}
	start := time.Now()
	errB := make(chan error, 1)
	go func() {
		o := tktOpts(runs[1])
		o.States = allStates
		o.Log = msgs
		_, err := Run(ctx, o)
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
		t.Fatal("a cancelled export kept waiting for the repository lock")
	}
	if want := "sift: waiting for another tkt export of " + repo + " to finish; press Ctrl-C to stop (nothing has been exported yet)\n"; msgs.String() != want {
		t.Errorf("log = %q, want the wait announced once: %q", msgs.String(), want)
	}
	if tryRepoLock(t, filepath.Dir(runs[0].Dir), repo, syscall.LOCK_EX) {
		t.Error("the first export should still hold the repository lock")
	}
	mustT(t, finishA())
	absent(t, runs[1].Path(storage.ExportIndexFile))
	if n := strings.Count(calls(t, log)+" ", "create "); n != 3 {
		t.Errorf("%d creates, want the first export's 3", n)
	}
	if got := len(readIndexT(t, runs[0]).Entries); got != 3 {
		t.Errorf("first run has %d entries, want 3", got)
	}
}

// Only writing tkt exports take the repository lock: a Markdown export
// and a tkt dry run of another run of the repository do not wait.
func TestRunRepoLockScope(t *testing.T) {
	runs, _ := tktRuns(t, counterCreate(t), "repo", "repo")
	finishA := holdExport(t, runs[0], nil)
	md := opts(runs[1], now1, allStates...)
	dry := tktOpts(runs[1])
	dry.States, dry.DryRun = allStates, true
	for _, c := range []struct {
		name string
		o    Options
		want Action
	}{{"markdown export", md, ActionWrote}, {"tkt dry run", dry, ActionWouldCreate}} {
		done := make(chan Result, 1)
		go func() {
			res, err := Run(context.Background(), c.o)
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			done <- res
		}()
		select {
		case res := <-done:
			if len(res.Items) != 3 || res.Items[0].Action != c.want {
				t.Errorf("%s: items %v, want 3 that %s", c.name, itemIDs(res.Items), c.want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s waited for a tkt export of the repository", c.name)
		}
	}
	mustT(t, finishA())
}

// cancelOnLog records an export's log and calls cancel once a line
// containing marker has been written.
type cancelOnLog struct {
	strings.Builder
	marker string
	cancel context.CancelFunc
}

func (w *cancelOnLog) Write(p []byte) (int, error) {
	n, err := w.Builder.Write(p)
	if strings.Contains(w.String(), w.marker) {
		w.cancel()
	}
	return n, err
}
