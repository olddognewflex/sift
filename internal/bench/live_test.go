package bench

// The live benchmark makes real model calls and costs money (or Kiro
// credits), so it runs only with SIFT_BENCH=1, and spends nothing without
// SIFT_BENCH_BUDGET_USD. Settings and rules: docs/benchmark.md.
//
//	make bench                        # estimate only
//	make bench BENCH_BUDGET=20        # run within $20
//	make bench-pruv                   # only Pruv, on prepared claims
//	make bench-rescore RESULTS=<file> # rescore a results file offline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/cli"
	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness/claudecode"
	"github.com/olddognewflex/sift/internal/harness/kiro"
	"github.com/olddognewflex/sift/internal/testutil"
)

// defaultModels mirrors the end-to-end suite's per-harness defaults.
var defaultModels = map[string]string{claudecode.Name: "sonnet", kiro.Name: "claude-sonnet-5.5"}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func baselinePath(root string) string { return filepath.Join(root, "bench", "baseline.json") }

func pruvBaselinePath(root string) string { return filepath.Join(root, "bench", "pruv-baseline.json") }

// outPath resolves SIFT_BENCH_OUT against the repository root. It may not
// be a baseline, which only SIFT_BENCH_UPDATE_BASELINE writes.
func outPath(root, out string) (string, error) {
	if !filepath.IsAbs(out) {
		out = filepath.Join(root, out)
	}
	if samePath(out, baselinePath(root)) || samePath(out, pruvBaselinePath(root)) {
		return "", fmt.Errorf("SIFT_BENCH_OUT %s is a baseline; use SIFT_BENCH_UPDATE_BASELINE=1 to update it", out)
	}
	return filepath.Clean(out), nil
}

// baselineUpdateErr says why the baseline may not be updated. Before the
// run, pass incomplete 0.
func baselineUpdateErr(filter []string, dirty bool, incomplete int) error {
	switch {
	case len(filter) > 0:
		return errors.New("refusing SIFT_BENCH_UPDATE_BASELINE with SIFT_BENCH_FIXTURES set: the baseline covers every fixture")
	case dirty:
		return errors.New("refusing SIFT_BENCH_UPDATE_BASELINE: the Sift tree has uncommitted changes outside bench/results/; commit them first")
	case incomplete > 0:
		return fmt.Errorf("refusing SIFT_BENCH_UPDATE_BASELINE: %d run(s) incomplete", incomplete)
	}
	return nil
}

// fixtureRepo materializes a fixture as a committed repository. Its path
// is recorded in each run's manifest, so it must not name the benchmark.
func fixtureRepo(t *testing.T) func(map[string]string) (string, error) {
	return func(files map[string]string) (string, error) {
		dir, err := os.MkdirTemp("", "sift-fixture-")
		if err != nil {
			return "", err
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		testutil.Git(t, dir, "init", "-q")
		testutil.WriteFiles(t, dir, files)
		// -f: a global ignore of, say, .claude/ must not drop fixture files.
		testutil.Git(t, dir, "add", "-A", "-f")
		testutil.Git(t, dir, "commit", "-q", "-m", "initial")
		return dir, nil
	}
}

// live is the setup of a live benchmark, from the SIFT_BENCH_* variables.
type live struct {
	ctx    context.Context
	root   string
	sift   SiftInfo
	out    string
	filter []string
	update bool
	opts   Options // without Fixtures
}

// liveSetup reads the settings and refuses a baseline update that could
// not be written, before any spend. prefix starts the results file's name.
func liveSetup(t *testing.T, prefix string) live {
	t.Helper()
	budget, err := strconv.ParseFloat(envOr("SIFT_BENCH_BUDGET_USD", "0"), 64)
	if err == nil {
		err = CheckBudget(budget)
	}
	if err != nil {
		t.Fatalf("SIFT_BENCH_BUDGET_USD %q: %v", os.Getenv("SIFT_BENCH_BUDGET_USD"), err)
	}
	trials, err := strconv.Atoi(envOr("SIFT_BENCH_TRIALS", "1"))
	if err != nil || trials < 1 || trials > MaxTrials {
		t.Fatalf("SIFT_BENCH_TRIALS: want an integer from 1 to %d, got %q", MaxTrials, os.Getenv("SIFT_BENCH_TRIALS"))
	}
	l := live{update: os.Getenv("SIFT_BENCH_UPDATE_BASELINE") == "1"}
	for f := range strings.SplitSeq(os.Getenv("SIFT_BENCH_FIXTURES"), ",") {
		if f = strings.TrimSpace(f); f != "" {
			l.filter = append(l.filter, f)
		}
	}

	// Ctrl-C, SIGTERM, or the test deadline cancels the audit in flight
	// (its harness processes are killed) and still writes the results.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	t.Cleanup(stop)
	context.AfterFunc(ctx, stop) // after the first signal, a second one quits at once
	if dl, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, dl.Add(-min(10*time.Minute, time.Until(dl)/10)))
		t.Cleanup(cancel)
	}
	l.ctx = ctx

	if l.root, l.sift, err = SiftTree(ctx, "."); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	if l.out, err = outPath(l.root, envOr("SIFT_BENCH_OUT", filepath.Join("bench", "results", prefix+stamp+".json"))); err != nil {
		t.Fatal(err)
	}
	if l.update {
		if err := baselineUpdateErr(l.filter, l.sift.Dirty, 0); err != nil {
			t.Fatal(err)
		}
	}
	cfg := config.Default()
	// Every registered reviewer, opt-in ones included, is benchmarked.
	cfg.Audit.Reviewers = contract.ReviewerNames()
	cfg.Harness.Name = envOr("SIFT_BENCH_HARNESS", claudecode.Name)
	cfg.Harness.Model = envOr("SIFT_BENCH_MODEL", defaultModels[cfg.Harness.Name])
	h, err := cli.DefaultHarness(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l.opts = Options{
		Config: cfg, Harness: h, Budget: budget, BudgetKey: "SIFT_BENCH_BUDGET_USD", Trials: trials,
		// Agents see their working directory, so it must not name the benchmark.
		RunsDir: envOr("SIFT_BENCH_RUNS_DIR", filepath.Join(os.TempDir(), "sift-runs-"+stamp)),
		Log:     testWriter{t},
		Repo:    fixtureRepo(t),
	}
	return l
}

func (l live) skipEstimateOnly(t *testing.T, high float64) {
	t.Skipf("estimate only; nothing spent; rerun with BENCH_BUDGET=<≥ %.2f>; a run that must complete, such as a baseline, needs BENCH_BUDGET=%.0f (docs/benchmark.md, Budget)", high, RecommendedBudget(high, l.opts.Config))
}

// finish fails the test on a run error or an interruption, and otherwise
// updates the baseline with write if asked to.
func (l live) finish(t *testing.T, err error, incomplete int, path string, write func(path string) error) {
	t.Helper()
	t.Logf("results written to %s", l.out)
	if err != nil {
		t.Fatal(err)
	}
	if l.ctx.Err() != nil {
		t.Fatalf("interrupted (%v); the results cover the runs that finished", context.Cause(l.ctx))
	}
	if l.update {
		if err := baselineUpdateErr(l.filter, l.sift.Dirty, incomplete); err != nil {
			t.Fatal(err)
		}
		if err := write(path); err != nil {
			t.Fatal(err)
		}
		t.Logf("baseline updated: %s", path)
	}
}

func TestBenchLive(t *testing.T) {
	if os.Getenv("SIFT_BENCH") != "1" {
		t.Skip("set SIFT_BENCH=1 to run the live benchmark (costs money; see docs/benchmark.md)")
	}
	l := liveSetup(t, "")
	fixtures, err := LoadFixtures(fixturesDir, l.filter)
	if err != nil {
		t.Fatal(err)
	}
	l.opts.Fixtures = fixtures
	cfg := l.opts.Config
	t.Logf("%d fixture(s) × %d trial(s), harness %s, model %s", len(fixtures), l.opts.Trials, cfg.Harness.Name, cfg.Harness.Model)
	res, err := Run(l.ctx, l.opts)
	if errors.Is(err, ErrNoBudget) {
		l.skipEstimateOnly(t, res.Cost.Estimate.HighUSD)
	}
	if err != nil && (res == nil || len(res.Fixtures) == 0 || len(res.Fixtures[0].Runs) == 0) {
		t.Fatal(err) // refused before any audit ran
	}
	res.Sift = l.sift
	compareWithBaseline(t, l.root, "", res, fixtures)
	if werr := WriteResults(l.out, res); werr != nil {
		t.Fatal(werr)
	}
	summarize(t, res)
	l.finish(t, err, res.Incomplete(), baselinePath(l.root), func(p string) error { return WriteResults(p, res) })
}

// TestBenchPruv gives the prepared claims to Pruv alone (docs/benchmark.md,
// Prepared claims). It has its own gate, so that SIFT_BENCH=1 never pays
// for both benchmarks.
func TestBenchPruv(t *testing.T) {
	if os.Getenv("SIFT_BENCH_PRUV") != "1" {
		t.Skip("set SIFT_BENCH_PRUV=1 to run the prepared claims through Pruv (costs money; see docs/benchmark.md)")
	}
	l := liveSetup(t, "pruv-")
	sets, err := LoadClaims(fixturesDir, l.filter)
	if err != nil {
		t.Fatal(err)
	}
	// Compare with every claim, so that a filtered run does not report the
	// others as removed. Load them before spending: an invalid file must not
	// cost the results of a paid run.
	all, err := LoadClaims(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunPruv(l.ctx, l.opts, sets)
	if errors.Is(err, ErrNoBudget) {
		l.skipEstimateOnly(t, res.Cost.Estimate.HighUSD)
	}
	if err != nil {
		t.Fatal(err) // refused before any execution
	}
	res.Sift = l.sift
	comparePruvWithBaseline(t, l.root, "", res, all)
	if err := WriteResults(l.out, res); err != nil {
		t.Fatal(err)
	}
	summarize(t, res)
	l.finish(t, nil, res.Undecided(), pruvBaselinePath(l.root), func(p string) error { return WriteResults(p, res) })
}

// TestBenchRescore rescores a results file with the current keys and
// matching rules and rewrites its scores (and its comparison with the
// baseline, when there is one). It is offline and free.
func TestBenchRescore(t *testing.T) {
	path := os.Getenv("SIFT_BENCH_RESCORE")
	if path == "" {
		t.Skip("set SIFT_BENCH_RESCORE=<results file> to rescore it offline (make bench-rescore)")
	}
	root, _, err := SiftTree(context.Background(), ".")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Kind string }
	if json.Unmarshal(data, &file) == nil && file.Kind == PruvKind {
		rescorePruv(t, root, path)
		return
	}
	res, err := ReadResults(path)
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := LoadFixtures(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	notes, err := res.Rescore(fixtures)
	for _, n := range notes {
		t.Log("note: " + n)
	}
	if err != nil {
		t.Fatal(err)
	}
	compareWithBaseline(t, root, path, res, fixtures)
	if err := WriteResults(path, res); err != nil {
		t.Fatal(err)
	}
	summarize(t, res)
}

func rescorePruv(t *testing.T, root, path string) {
	res, err := ReadPruvResults(path)
	if err != nil {
		t.Fatal(err)
	}
	sets, err := LoadClaims(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range res.Rescore(sets) {
		t.Log("note: " + n)
	}
	comparePruvWithBaseline(t, root, path, res, sets)
	if err := WriteResults(path, res); err != nil {
		t.Fatal(err)
	}
	summarize(t, res)
}

// comparePruvWithBaseline is compareWithBaseline for the prepared claims
// and bench/pruv-baseline.json.
func comparePruvWithBaseline(t *testing.T, root, self string, res *PruvResults, sets []ClaimSet) {
	t.Helper()
	path := pruvBaselinePath(root)
	if self != "" && samePath(self, path) {
		return
	}
	base, err := ReadPruvResults(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Log("no bench/pruv-baseline.json; nothing to compare with")
		return
	}
	if err == nil {
		res.Comparison, err = ComparePruv(base, res, sets)
	}
	if err != nil {
		t.Logf("note: no comparison with the baseline: %v", err)
	}
}

// compareWithBaseline sets res.Comparison from bench/baseline.json, when
// it exists and is not self (the file being rescored). A comparison that
// cannot be made is a note, not a failure.
func compareWithBaseline(t *testing.T, root, self string, res *Results, fixtures []Fixture) {
	t.Helper()
	path := baselinePath(root)
	if self != "" && samePath(self, path) {
		return
	}
	base, err := ReadResults(path)
	if errors.Is(err, os.ErrNotExist) {
		t.Log("no bench/baseline.json; nothing to compare with")
		return
	}
	if err == nil {
		res.Comparison, err = Compare(base, res, fixtures)
	}
	if err != nil {
		t.Logf("note: no comparison with the baseline: %v", err)
	}
}

func summarize(t *testing.T, res interface{ Summary(io.Writer) }) {
	var b bytes.Buffer
	res.Summary(&b)
	t.Log("\n" + b.String())
}

// testWriter sends progress lines to the test log.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func TestOutPathRefusesBaseline(t *testing.T) {
	root := t.TempDir()
	testutil.WriteFiles(t, root, map[string]string{"bench/baseline.json": "{}", "bench/pruv-baseline.json": "{}"})
	if err := os.Symlink(filepath.Join(root, "bench"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{"bench/baseline.json", "bench/pruv-baseline.json", "bench/results/../baseline.json", filepath.Join(root, "alias", "baseline.json")} {
		if _, err := outPath(root, out); err == nil {
			t.Errorf("outPath(%q) accepted the baseline", out)
		}
	}
	if got, err := outPath(root, "bench/results/x.json"); err != nil || got != filepath.Join(root, "bench", "results", "x.json") {
		t.Errorf("outPath = %q, %v", got, err)
	}
}

func TestBaselineUpdateRefusals(t *testing.T) {
	for _, tc := range []struct {
		filter     []string
		dirty      bool
		incomplete int
		want       string
	}{
		{nil, false, 0, ""},
		{[]string{"ledger"}, false, 0, "SIFT_BENCH_FIXTURES"},
		{nil, true, 0, "uncommitted"},
		{nil, false, 2, "2 run(s) incomplete"},
	} {
		err := baselineUpdateErr(tc.filter, tc.dirty, tc.incomplete)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
