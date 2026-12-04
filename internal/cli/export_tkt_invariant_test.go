// QA Author — adversarial invariant test for the tkt export target
// Break-It dimensions covered: idempotency & retries (re-runs, label
// retry, --retry-pending, --record, cross-run reuse), partial failure
// (create and label failures on chosen calls, unparseable creates),
// interrupts (Ctrl-C during a create), state drift (fingerprints that
// collide or change between exports, --state widening and narrowing).
//
// A scripted sequence and a few seeded random walks drive sift export
// through the CLI against the fake tkt, and after every step check that
// every ticket tkt filed is accounted for, that no create happened for a
// fingerprint Sift already knew a ticket (or a pending create) for, and
// that every pending entry is one the user was told about.
package cli

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/export"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
)

// invStep is one action of an invariant sequence.
type invStep struct {
	audit   bool   // run a new audit of the repository
	retitle string // finding ID whose title becomes title, in run
	title   string
	run     int // index into the runs audited so far
	// Export flags and tkt behaviour for an export step.
	states       []string
	dryRun       bool
	retryPending bool
	record       bool // --record every announced pending finding of run with its filed key
	// wild is a --record the user gets wrong: some finding of run given
	// an unrelated or made-up key, as ID=KEY.
	wild         string
	failCreateAt int  // fail the n-th create of this step (1-based); 0 for none
	garble       bool // every create prints no usable key
	failLabel    bool
	interrupt    bool // Ctrl-C during the first create
}

func (s invStep) String() string {
	switch {
	case s.audit:
		return "audit"
	case s.retitle != "":
		return fmt.Sprintf("retitle run#%d %s to %q", s.run, s.retitle, s.title)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "export run#%d --state=%s", s.run, strings.Join(s.states, ","))
	for _, f := range []struct {
		on   bool
		name string
	}{{s.dryRun, "--dry-run"}, {s.retryPending, "--retry-pending"}, {s.record, "--record(honest)"}, {s.wild != "", "--record(wild) " + s.wild}, {s.garble, "[garble]"}, {s.failLabel, "[fail-label]"}, {s.interrupt, "[interrupt]"}} {
		if f.on {
			b.WriteString(" " + f.name)
		}
	}
	if s.failCreateAt > 0 {
		fmt.Fprintf(&b, " [fail-create #%d]", s.failCreateAt)
	}
	return b.String()
}

// invWorld is what the test knows about the tickets the fake filed.
type invWorld struct {
	t    *testing.T
	e    *cliEnv
	f    *tktFake
	runs []*storage.Run
	// failed maps a create number whose create sift reported as failed
	// (with "a ticket may have been created") to the run and finding.
	failed map[int][2]string
	// told is the run+finding pairs the user was told a create may have
	// filed a ticket for.
	told map[[2]string]bool
	// abandoned is keys sift said a finding "no longer uses".
	abandoned map[string]bool
	// warned is fingerprints named in a --record warning.
	warned map[string]bool
	// unresolved is fingerprints whose failed create sift reported and
	// that have no ticket yet, independent of what the indexes say: the
	// user has not yet chosen --record or --retry-pending for them.
	unresolved map[string]bool
	log        []string
}

var (
	invAnnounceRE  = regexp.MustCompile(`create ticket for (\S+): .*a ticket may have been created`)
	invAbandonRE   = regexp.MustCompile(`it no longer uses (\S+)\n`)
	invBodyFPRE    = regexp.MustCompile("fingerprint `(sift-[0-9a-f]{12})`")
	invWarningLine = regexp.MustCompile(`(?m)^sift: warning: --record.*$`)
)

var allExportStates = []string{"confirmed", "supported_risk", "needs_investigation"}

func (w *invWorld) fatalf(format string, a ...any) {
	w.t.Helper()
	w.t.Fatalf("%s\nsteps so far:\n  %s", fmt.Sprintf(format, a...), strings.Join(w.log, "\n  "))
}

func (w *invWorld) createCount() int {
	data, err := os.ReadFile(filepath.Join(w.f.dir, "count"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		w.t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

// entries returns every run's tkt entries (each index is validated as it
// is read).
func (w *invWorld) entries() map[*storage.Run][]contract.ExportEntry {
	w.t.Helper()
	out := map[*storage.Run][]contract.ExportEntry{}
	for _, r := range w.runs {
		if !r.Exists(storage.ExportIndexFile) {
			continue
		}
		var x contract.ExportIndex
		if err := r.ReadJSON(storage.ExportIndexFile, &x); err != nil {
			w.fatalf("run %s: invalid export index: %v", r.ID, err)
		}
		for _, e := range x.Entries {
			if e.Target == contract.ExportTkt {
				out[r] = append(out[r], e)
			}
		}
	}
	return out
}

func (w *invWorld) indexBytes() map[string]string {
	out := map[string]string{}
	for _, r := range w.runs {
		data, _ := os.ReadFile(r.Path(storage.ExportIndexFile))
		out[r.ID] = string(data)
	}
	return out
}

// fingerprints maps the run's current findings to their fingerprints.
func (w *invWorld) fingerprints(r *storage.Run) map[string]report.Item {
	data, err := report.Load(r)
	if err != nil {
		w.t.Fatal(err)
	}
	out := map[string]report.Item{}
	for _, it := range data.Items {
		out[it.ID] = it
	}
	return out
}

func (w *invWorld) do(s invStep) {
	w.t.Helper()
	w.log = append(w.log, s.String())
	switch {
	case s.audit:
		w.runs = append(w.runs, w.e.audited())
		return
	case s.retitle != "":
		editFindings(w.t, w.runs[s.run], func(fs []contract.Finding) { findingByID(w.t, fs, s.retitle).Title = s.title })
		return
	}
	run := w.runs[s.run]
	before := w.entries()
	keyedBefore, pendingBefore := map[string]bool{}, map[string]bool{}
	for _, es := range before {
		for _, e := range es {
			if e.Key != "" {
				keyedBefore[e.Fingerprint] = true
			}
			if e.Pending {
				pendingBefore[e.Fingerprint] = true
			}
		}
	}
	bytesBefore := w.indexBytes()
	c0, calls0 := w.createCount(), len(w.f.calls())

	args := []string{"export", "--run", run.ID, "--state=" + strings.Join(s.states, ",")}
	if s.dryRun {
		args = append(args, "--dry-run")
	}
	if s.retryPending {
		args = append(args, "--retry-pending")
	}
	if s.record {
		// The honest user: for each pending finding of this run that sift
		// told them about, the ticket the failed create filed.
		// The latest failed create of each pending finding.
		latest := map[string]int{}
		for n, rf := range w.failed {
			if rf[0] == run.ID && n > latest[rf[1]] {
				latest[rf[1]] = n
			}
		}
		for _, e := range before[run] {
			if n := latest[e.FindingID]; n > 0 && e.Pending {
				args = append(args, "--record", fmt.Sprintf("%s=FAKE-%d", e.FindingID, n))
			}
		}
	}
	if s.wild != "" {
		args = append(args, "--record", s.wild)
	}
	if s.failCreateAt > 0 {
		w.f.set("fail-create-at", true, strconv.Itoa(c0+s.failCreateAt))
	}
	w.f.set("garble-create", s.garble, "")
	w.f.set("fail-label", s.failLabel, "")
	var code int
	var out, errs string
	if s.interrupt {
		code, out, errs = w.interrupted(args)
	} else {
		code, out, errs = w.e.sift(args...)
	}
	w.f.set("fail-create-at", false, "")
	w.f.set("garble-create", false, "")
	w.f.set("fail-label", false, "")
	w.log[len(w.log)-1] += fmt.Sprintf(" -> exit %d", code)
	if testing.Verbose() {
		w.t.Logf("%s\n%s%s", w.log[len(w.log)-1], out, errs)
	}

	c1, calls := w.createCount(), w.f.calls()[calls0:]
	for _, m := range invAbandonRE.FindAllStringSubmatch(errs, -1) {
		w.abandoned[m[1]] = true
	}
	for _, line := range invWarningLine.FindAllString(errs, -1) {
		for _, fp := range fingerprintRE.FindAllString(line, -1) {
			w.warned[fp] = true
		}
	}

	after := w.entries()
	var creates []string
	for _, c := range calls {
		if c.args[0] == "create" {
			m := invBodyFPRE.FindStringSubmatch(strings.Join(c.args, "\x00"))
			if m == nil {
				w.fatalf("create without a fingerprint in its body: %q", c.args)
			}
			creates = append(creates, m[1])
		}
	}
	if len(creates) != c1-c0 {
		w.fatalf("fake counted %d creates, log has %d", c1-c0, len(creates))
	}
	unresolvedBefore := maps.Clone(w.unresolved)
	// A create that failed after filing must be announced, naming the
	// finding.
	switch {
	case s.garble && c1 > c0:
		w.noteFailure(c0+1, creates[0], run, code, errs)
	case s.failCreateAt > 0 && c1 >= c0+s.failCreateAt:
		w.noteFailure(c0+s.failCreateAt, creates[s.failCreateAt-1], run, code, errs)
	}

	// Dry runs change nothing.
	if s.dryRun {
		if len(calls) != 1 || calls[0].args[0] != "cfg" {
			w.fatalf("dry run called tkt: %q", calls)
		}
		for id, b := range w.indexBytes() {
			if bytesBefore[id] != b {
				w.fatalf("dry run changed run %s's index", id)
			}
		}
	}

	// (a) No create for a fingerprint that already had a known ticket in
	// any run of the repository, at most one create per fingerprint per
	// export, and none for a fingerprint with a pending create unless
	// --retry-pending was given.
	seen := map[string]bool{}
	for _, fp := range creates {
		switch {
		case keyedBefore[fp]:
			w.fatalf("created a second ticket for %s, which already had one\n%s%s", fp, out, errs)
		case seen[fp]:
			w.fatalf("created two tickets for %s in one export\n%s%s", fp, out, errs)
		case pendingBefore[fp] && !s.retryPending:
			w.fatalf("created a ticket for %s, which has a pending create, without --retry-pending\n%s%s", fp, out, errs)
		case unresolvedBefore[fp] && !s.retryPending:
			w.fatalf("created a ticket for %s, whose earlier failed create sift reported, without --retry-pending\n%s%s", fp, out, errs)
		}
		seen[fp] = true
	}

	// (b) Every ticket the fake filed is recorded in some index, was
	// reported as possibly filed by a failed create, or was reported as
	// no longer used.
	recorded := map[string]bool{}
	byFP := map[string]map[string]bool{}
	for _, es := range after {
		for _, e := range es {
			if e.Key == "" {
				continue
			}
			recorded[e.Key] = true
			if byFP[e.Fingerprint] == nil {
				byFP[e.Fingerprint] = map[string]bool{}
			}
			byFP[e.Fingerprint][e.Key] = true
		}
	}
	for n := 1; n <= c1; n++ {
		key := fmt.Sprintf("FAKE-%d", n)
		_, failed := w.failed[n]
		if !recorded[key] && !failed && !w.abandoned[key] {
			w.fatalf("ticket %s was filed but is in no index, and sift never reported it\n%s%s", key, out, errs)
		}
	}
	// (c) A fingerprint has one ticket across all runs, unless a --record
	// warning named it.
	for fp, keys := range byFP {
		if len(keys) > 1 && !w.warned[fp] {
			w.fatalf("fingerprint %s has tickets %v across runs, with no --record warning\n%s%s", fp, keys, out, errs)
		}
	}
	// (d) Every pending entry is a create the user was told about.
	for r, es := range after {
		for _, e := range es {
			if e.Pending && !w.told[[2]string{r.ID, e.FindingID}] {
				w.fatalf("run %s: %s is pending, but no failed create was reported for it\n%s%s", r.ID, e.FindingID, out, errs)
			}
		}
	}
	// A failed create is resolved once its fingerprint has a ticket, or
	// once --record or --retry-pending took its pending entry away.
	stillPending := map[string]bool{}
	for _, es := range after {
		for _, e := range es {
			stillPending[e.Fingerprint] = stillPending[e.Fingerprint] || e.Pending
		}
	}
	for fp := range w.unresolved {
		if len(byFP[fp]) > 0 || ((s.retryPending || s.record || s.wild != "") && !stillPending[fp]) {
			delete(w.unresolved, fp)
		}
	}
	// (e) A successful export leaves every selected finding with a
	// labelled ticket for its current fingerprint.
	if code == ExitOK && !s.dryRun {
		items := w.fingerprints(run)
		for id, it := range items {
			if !slices.Contains(s.states, string(it.State)) {
				continue
			}
			fp := export.Fingerprint(it.Finding)
			i := slices.IndexFunc(after[run], func(e contract.ExportEntry) bool { return e.FindingID == id })
			if i < 0 {
				w.fatalf("exit 0, but %s has no entry\n%s%s", id, out, errs)
			}
			if e := after[run][i]; e.Pending || e.Key == "" || !e.Labeled || e.Fingerprint != fp {
				w.fatalf("exit 0, but %s's entry is %+v (fingerprint now %s)\n%s%s", id, e, fp, out, errs)
			}
		}
	}
	if code != ExitOK && strings.TrimSpace(errs) == "" {
		w.fatalf("exit %d with nothing on stderr", code)
	}
}

func (w *invWorld) noteFailure(n int, fp string, run *storage.Run, code int, errs string) {
	w.t.Helper()
	m := invAnnounceRE.FindStringSubmatch(errs)
	if code != ExitError || m == nil {
		w.fatalf("create #%d failed after filing a ticket, but sift did not say a ticket may have been created (exit %d):\n%s", n, code, errs)
	}
	w.failed[n] = [2]string{run.ID, m[1]}
	w.told[[2]string{run.ID, m[1]}] = true
	w.unresolved[fp] = true
}

// interrupted runs the export, cancelling it while its first create is
// in progress. With nothing to create, it just runs.
func (w *invWorld) interrupted(args []string) (int, string, string) {
	w.f.set("block", true, "")
	defer func() {
		w.f.set("block", false, "")
		w.f.set("blocked", false, "")
		w.f.set("release", false, "")
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		code      int
		out, errs string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errs := w.e.siftCtx(ctx, args...)
		done <- result{code, out, errs}
	}()
	for {
		select {
		case r := <-done:
			return r.code, r.out, r.errs
		case <-time.After(5 * time.Millisecond):
		}
		if _, err := os.Stat(filepath.Join(w.f.dir, "blocked")); err == nil {
			cancel()
			w.f.set("release", true, "")
			r := <-done
			return r.code, r.out, r.errs
		}
	}
}

func newInvWorld(t *testing.T) *invWorld {
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	return &invWorld{t: t, e: e, f: f, failed: map[int][2]string{}, told: map[[2]string]bool{}, abandoned: map[string]bool{}, warned: map[string]bool{}, unresolved: map[string]bool{}}
}

// TestExportTktInvariantScripted walks through the awkward cases one by
// one: shared fingerprints across runs, failures on chosen creates,
// --record together with --retry-pending, fingerprints that change and
// change back, and widening and narrowing --state.
func TestExportTktInvariantScripted(t *testing.T) {
	requireWrites(t)
	w := newInvWorld(t)
	all, conf, inv := allExportStates, []string{"confirmed"}, []string{"needs_investigation"}
	both := []string{"confirmed", "needs_investigation"}
	for _, s := range []invStep{
		{audit: true},
		{retitle: "CORR-002", title: "Max skips the last element"}, // shares CORR-001's fingerprint
		{run: 0, states: conf, failCreateAt: 1},                    // CORR-001 pending
		{run: 0, states: both},                                     // both blocked
		{run: 0, states: both, dryRun: true, retryPending: true},
		{audit: true}, // run 1: CORR-001 blocked by run 0's pending
		{run: 1, states: all, failLabel: true},
		{run: 1, states: all},
		{run: 0, states: both, record: true, retryPending: true}, // record + retry in one command
		{run: 0, states: all},
		{run: 1, states: all, retryPending: true},
		{audit: true},
		{retitle: "CORR-001", title: "Max ignores the final element", run: 2},
		{run: 2, states: conf, garble: true},
		{run: 2, states: all, retryPending: true, failCreateAt: 2},
		{run: 2, states: all, interrupt: true, retryPending: true},
		{run: 2, states: all, retryPending: true},
		{retitle: "CORR-001", title: "Max skips the last element", run: 2}, // back to run 0's fingerprint
		{run: 2, states: all},
		{retitle: "CORR-002", title: "Max ignores the final element", run: 1},
		{run: 1, states: inv},
		{run: 1, states: all, dryRun: true},
		{run: 0, states: all, retryPending: true},
		{run: 2, states: all, record: true},
		// The recorded finding sorts after its sibling, which --retry-pending
		// alone would create a ticket for.
		{audit: true},
		{retitle: "CORR-001", title: "Max overflows", run: 3},
		{retitle: "CORR-002", title: "Max overflows", run: 3},
		{run: 3, states: inv, failCreateAt: 1},
		{run: 3, states: both, record: true, retryPending: true},
	} {
		w.do(s)
	}
}

// TestExportTktInvariantRandom runs seeded random walks. SIFT_TKT_SEEDS
// sets how many seeds to run (default 3); a failure names its seed and
// steps, and SIFT_TKT_SEED=<n> replays one.
func TestExportTktInvariantRandom(t *testing.T) {
	requireWrites(t)
	seeds := []uint64{1, 2, 3}
	if n, err := strconv.Atoi(os.Getenv("SIFT_TKT_SEEDS")); err == nil {
		seeds = nil
		for i := range n {
			seeds = append(seeds, uint64(i+1))
		}
	}
	if n, err := strconv.ParseUint(os.Getenv("SIFT_TKT_SEED"), 10, 64); err == nil {
		seeds = []uint64{n}
	}
	titles := map[string][]string{
		"CORR-001": {"Max skips the last element", "Max ignores the final element", "Max divides by zero"},
		"CORR-002": {"Max divides by zero", "Max skips the last element", "Max ignores the final element"},
		"ARCH-001": {"Max has no error contract", "Max lacks an error contract"},
	}
	ids := []string{"CORR-001", "CORR-002", "ARCH-001"}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0x5157))
			w := newInvWorld(t)
			w.do(invStep{audit: true})
			for range 36 {
				var s invStep
				switch p := rng.IntN(100); {
				case p < 6 && len(w.runs) < 3:
					s.audit = true
				case p < 22:
					s.run = rng.IntN(len(w.runs))
					s.retitle = ids[rng.IntN(len(ids))]
					s.title = titles[s.retitle][rng.IntN(len(titles[s.retitle]))]
				default:
					s.run = rng.IntN(len(w.runs))
					for _, st := range allExportStates {
						if rng.IntN(2) == 0 {
							s.states = append(s.states, st)
						}
					}
					if len(s.states) == 0 {
						s.states = allExportStates
					}
					s.dryRun = rng.IntN(8) == 0
					s.retryPending = rng.IntN(4) == 0
					if s.record = rng.IntN(4) == 0; s.record {
						s.states = allExportStates // a recorded finding must be selected
					}
					if rng.IntN(10) == 0 {
						s.states = allExportStates
						key := fmt.Sprintf("EXT-%d", rng.IntN(3))
						if n := w.createCount(); n > 0 && rng.IntN(2) == 0 {
							key = fmt.Sprintf("FAKE-%d", 1+rng.IntN(n))
						}
						s.wild = ids[rng.IntN(len(ids))] + "=" + key
						s.record = false // one --record per finding
					}
					switch rng.IntN(10) {
					case 0, 1:
						s.failCreateAt = 1 + rng.IntN(2)
					case 2:
						s.garble = true
					case 3:
						s.failLabel = true
					case 4:
						s.interrupt = !s.dryRun
					}
				}
				w.do(s)
			}
		})
	}
}
