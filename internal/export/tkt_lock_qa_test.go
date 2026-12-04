//go:build (darwin || freebsd || netbsd || openbsd || dragonfly || linux || illumos) && !sift_nolock

// QA Author — concurrency test for the tkt target
// Break-It dimensions covered: concurrency (two exports of one run at once
// must not both create its tickets).
package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
