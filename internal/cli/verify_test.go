package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/olddognewflex/sift/internal/audit"
	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

var (
	accept = testutil.Decision(contract.VerdictAccept, contract.ClassDefect)
	reject = testutil.Decision(contract.VerdictReject, "")
	// fixedOne is Pruv's view after the fix: ARCH-001 still holds and the
	// changed loop bound no longer supports CORR-001.
	fixedOne = map[string]contract.ValidationDecision{"ARCH-001": accept, "CORR-001": reject}
)

// newVerifyCLI audits the fixture repository. The audit leaves ARCH-001
// supported_risk and CORR-001 confirmed. The clock advances a second per
// call, so later runs sort after it.
func newVerifyCLI(t *testing.T) (*cliEnv, string) {
	t.Helper()
	e := newCLI(t)
	e.now = testutil.Monotonic()
	if code, out, errs := e.sift("audit", e.repo); code != ExitOK {
		t.Fatalf("audit exit %d\n%s\n%s", code, out, errs)
	}
	return e, e.latest().ID
}

func (e *cliEnv) latest() *storage.Run {
	e.t.Helper()
	run, err := storage.Store{Root: e.runs}.Latest()
	if err != nil {
		e.t.Fatal(err)
	}
	return run
}

func (e *cliEnv) manifest(id string) *contract.Manifest {
	e.t.Helper()
	run, err := storage.Store{Root: e.runs}.Open(id)
	if err != nil {
		e.t.Fatal(err)
	}
	m, err := run.Manifest()
	if err != nil {
		e.t.Fatal(err)
	}
	return m
}

func (e *cliEnv) runIDs() []string {
	e.t.Helper()
	ids, err := storage.Store{Root: e.runs}.List()
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

// commitFix commits the fix for CORR-001.
func (e *cliEnv) commitFix() {
	e.t.Helper()
	testutil.WriteFiles(e.t, e.repo, map[string]string{"stats.go": testutil.FixedStatsSource})
	testutil.Git(e.t, e.repo, "add", "-A")
	testutil.Git(e.t, e.repo, "commit", "-q", "-m", "fix")
}

func (e *cliEnv) setConfig(old, new string) {
	e.t.Helper()
	data, err := os.ReadFile(e.cfgPath)
	if err != nil {
		e.t.Fatal(err)
	}
	cfg := strings.Replace(string(data), old, new, 1)
	if cfg == string(data) {
		e.t.Fatalf("config has no %q", old)
	}
	if err := os.WriteFile(e.cfgPath, []byte(cfg), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// hashTree maps every file under dir to its SHA-256.
func hashTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		out[p] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustContain(t *testing.T, what, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("%s missing %q:\n%s", what, w, got)
		}
	}
}

// statusJSON is sift status --json: its top-level keys, and the manifest.
type statusJSON struct {
	keys     map[string]json.RawMessage
	manifest contract.Manifest
}

func (e *cliEnv) statusJSON(args ...string) statusJSON {
	e.t.Helper()
	code, out, errs := e.sift(append([]string{"status", "--json"}, args...)...)
	if code != ExitOK {
		e.t.Fatalf("status --json %v: %d %s", args, code, errs)
	}
	var st statusJSON
	if err := json.Unmarshal([]byte(out), &st.keys); err != nil {
		e.t.Fatalf("status --json %v: %v\n%s", args, err, out)
	}
	if err := json.Unmarshal(st.keys["manifest"], &st.manifest); err != nil {
		e.t.Fatalf("status --json %v: manifest: %v", args, err)
	}
	return st
}

// wantVerifiedBy checks an audit run's verified_by is exactly ids ([] for
// none, never null or absent).
func wantVerifiedBy(t *testing.T, st statusJSON, ids ...string) {
	t.Helper()
	raw, ok := st.keys["verified_by"]
	want, _ := json.Marshal(append([]string{}, ids...))
	var got bytes.Buffer
	if !ok || json.Compact(&got, raw) != nil || got.String() != string(want) {
		t.Errorf("verified_by = %s (present %t), want %s", raw, ok, want)
	}
}

func TestVerifyStatusFindingsReport(t *testing.T) {
	e, auditID := newVerifyCLI(t)
	wantVerifiedBy(t, e.statusJSON())
	auditRev := e.manifest(auditID).Repository.SourceRevision
	auditDir := filepath.Join(e.runs, auditID)
	before := hashTree(t, auditDir)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)

	code, out, errs := e.sift("verify")
	if code != ExitOK {
		t.Fatalf("verify exit %d\n%s\n%s", code, out, errs)
	}
	verifyID := e.latest().ID
	if verifyID == auditID {
		t.Fatal("verify created no run")
	}
	mustContain(t, "verify stdout", out, "Run:     "+verifyID, "Status:  completed",
		"Verifies: "+auditID+" (2 finding(s))", "Outcomes: 1 fixed, 1 still_present", "Details: sift status --run "+verifyID)
	mustContain(t, "verify stderr", errs, "sift: cost estimate (verify, 2 findings): $")
	if after := hashTree(t, auditDir); !reflect.DeepEqual(before, after) {
		t.Error("verify changed the audit run's files")
	}

	// status: the verify run names the audit, and the audit its verifier.
	_, out, _ = e.sift("status")
	mustContain(t, "verify status", out, "Run:        "+verifyID, "Verifies:   "+auditID+" at "+auditRev+", 2 finding(s)", "Outcomes:   1 fixed, 1 still_present")
	if strings.Contains(out, "Findings:") || strings.Contains(out, "Verified by:") {
		t.Errorf("verify status shows audit-only lines:\n%s", out)
	}
	_, out, _ = e.sift("status", "--run", auditID)
	mustContain(t, "audit status", out, "Findings:", "Verified by: "+verifyID)
	if strings.Contains(out, "Verifies:") || strings.Contains(out, "Outcomes:") {
		t.Errorf("audit status shows verify-only lines:\n%s", out)
	}
	// A verify run has no verified_by key; its manifest holds the link.
	if st := e.statusJSON(); st.manifest.Verifies == nil || st.manifest.Verifies.Run != auditID {
		t.Errorf("verify status --json: verifies %+v", st.manifest.Verifies)
	} else if raw, ok := st.keys["verified_by"]; ok {
		t.Errorf("verify status --json has verified_by %s", raw)
	}
	wantVerifiedBy(t, e.statusJSON("--run", auditID), verifyID)

	// findings: the verify run's table has an OUTCOME column.
	_, out, _ = e.sift("findings")
	mustContain(t, "verify findings", out, "ID", "STATE", "OUTCOME", "TITLE")
	rows := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		f := strings.Fields(l)
		rows[f[0]] = strings.Join(f[1:6], " ")
	}
	if want := map[string]string{"ARCH-001": "architecture high high supported_risk still_present", "CORR-001": "correctness high high confirmed fixed"}; !reflect.DeepEqual(rows, want) {
		t.Errorf("verify findings rows = %v, want %v\n%s", rows, want, out)
	}
	_, out, _ = e.sift("findings", "--outcome", "fixed")
	if !strings.Contains(out, "CORR-001") || strings.Contains(out, "ARCH-001") {
		t.Errorf("--outcome fixed:\n%s", out)
	}
	// --state and --outcome combine; --state is the state at the audit.
	if _, out, _ = e.sift("findings", "--outcome", "fixed", "--state", "supported_risk"); strings.TrimSpace(out) != "No findings." {
		t.Errorf("--outcome fixed --state supported_risk:\n%s", out)
	}
	if _, out, _ = e.sift("findings", "--outcome", "still_present", "--state", "supported_risk"); !strings.Contains(out, "ARCH-001") || strings.Contains(out, "CORR-001") {
		t.Errorf("--outcome still_present --state supported_risk:\n%s", out)
	}
	code, out, errs = e.sift("findings", "--run", auditID, "--outcome", "fixed")
	if code != ExitError || out != "" || !strings.Contains(errs, "--outcome applies only to verify runs; run "+auditID+" is an audit run (see its verify runs with sift status --run "+auditID+")") {
		t.Errorf("--outcome on an audit run: %d\n%s\n%s", code, out, errs)
	}
	if _, out, _ = e.sift("findings", "--run", auditID); strings.Contains(out, "OUTCOME") || !strings.Contains(out, "CORR-003") {
		t.Errorf("audit findings:\n%s", out)
	}

	// findings --json carries the verification record, only on verify runs.
	_, out, _ = e.sift("findings", "--json")
	var items []struct {
		ID           string                       `json:"id"`
		Verification *contract.VerificationRecord `json:"verification"`
	}
	if err := json.Unmarshal([]byte(out), &items); err != nil || len(items) != 2 {
		t.Fatalf("verify findings --json: %v\n%s", err, out)
	}
	for _, it := range items {
		want := map[string]contract.VerifyOutcome{"ARCH-001": contract.OutcomeStillPresent, "CORR-001": contract.OutcomeFixed}[it.ID]
		if it.Verification == nil || it.Verification.Outcome != want {
			t.Errorf("%s verification = %+v, want outcome %s", it.ID, it.Verification, want)
		}
	}
	_, out, _ = e.sift("findings", "--json", "--run", auditID)
	var auditItems []map[string]any
	if err := json.Unmarshal([]byte(out), &auditItems); err != nil || len(auditItems) == 0 {
		t.Fatalf("audit findings --json: %v\n%s", err, out)
	}
	for _, it := range auditItems {
		if _, ok := it["verification"]; ok {
			t.Errorf("audit finding %v has a verification key", it["id"])
		}
	}

	// report: a verify run has one report.
	_, out, _ = e.sift("report")
	if paths := strings.Fields(out); len(paths) != 1 || !strings.HasSuffix(paths[0], filepath.Join(verifyID, "report", "verification.md")) {
		t.Errorf("report paths:\n%s", out)
	}

	// An explicit path, run and finding.
	code, out, errs = e.sift("verify", e.repo, "--run", auditID, "--finding", "CORR-001")
	if code != ExitOK {
		t.Fatalf("explicit verify exit %d\n%s\n%s", code, out, errs)
	}
	second := e.latest()
	mustContain(t, "explicit verify stdout", out, "Verifies: "+auditID+" (1 finding(s))", "Outcomes: 1 fixed")
	if m := e.manifest(second.ID); m.Verifies == nil || !slices.Equal(m.Verifies.Findings, []string{"CORR-001"}) {
		t.Errorf("explicit verify: verifies %+v", m.Verifies)
	}
	var set contract.VerificationSet
	if err := second.ReadJSON(storage.VerificationFile, &set); err != nil || len(set.Records) != 1 || set.Records[0].FindingID != "CORR-001" {
		t.Errorf("explicit verify records: %v %+v", err, set.Records)
	}
	wantVerifiedBy(t, e.statusJSON("--run", auditID), verifyID, second.ID)
}

// The --outcome value is checked before anything is read, as --state is.
func TestFindingsBadOutcome(t *testing.T) {
	e := newCLI(t)
	code, out, errs := e.sift("findings", "--outcome", "gone")
	if code != ExitError || out != "" || !strings.Contains(errs, "--outcome must be one of [fixed still_present cannot_tell unverified]") {
		t.Errorf("bad --outcome: %d\n%s\n%s", code, out, errs)
	}
}

func TestVerifyExitCodes(t *testing.T) {
	type tc struct {
		name string
		// setup prepares the env after the audit and returns the verify
		// arguments and the context to run in.
		setup func(t *testing.T, e *cliEnv, auditID string) ([]string, context.Context)
		code  int
		// stderr must contain each of these; "<run>" is the new run's ID.
		stderr []string
		// status is the new run's status; empty means no run is created.
		status contract.RunStatus
	}
	bg := context.Background()
	for _, c := range []tc{
		{"pruv fails for one finding", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			e.commitFix()
			e.h.Responders["pruv"] = testutil.VerifyPruv(map[string]contract.ValidationDecision{"ARCH-001": accept})
			return nil, bg
		}, ExitPartial, []string{"verify finished with incomplete results (see status); list the unverified findings with `sift findings --run <run> --outcome unverified`"}, contract.RunPartial},
		{"pruv fails for every finding", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			e.commitFix()
			e.h.Responders["pruv"] = testutil.VerifyPruv(nil)
			return nil, bg
		}, ExitError, []string{"sift: verify failed (see status)"}, contract.RunFailed},
		{"refused: finding not established", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			return []string{"--finding", "CORR-003"}, bg
		}, ExitError, []string{"CORR-003 is rejected; only confirmed or supported_risk findings can be verified"}, ""},
		{"refused: verify run", func(t *testing.T, e *cliEnv, auditID string) ([]string, context.Context) {
			e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
			if code, out, errs := e.sift("verify"); code != ExitOK {
				t.Fatalf("first verify: %d\n%s\n%s", code, out, errs)
			}
			return []string{"--run", e.latest().ID}, bg
		}, ExitError, []string{"is a verify run; verify the audit run it checks"}, ""},
		{"refused: dirty tree", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			testutil.WriteFiles(t, e.repo, map[string]string{"stats.go": testutil.FixedStatsSource})
			return nil, bg
		}, ExitError, []string{"--dirty=head"}, ""},
		{"refused: over budget", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			e.commitFix()
			// 2 findings × $0.30 = $0.60.
			e.setConfig("budget_usd: 15", "budget_usd: 0.5")
			return nil, bg
		}, ExitError, []string{"sift: cost estimate (verify, 2 findings): $0.60", "exceeds the run budget $0.50"}, ""},
		{"interrupted mid-run", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			e.commitFix()
			e.setConfig("max_parallel_agents: 2", "max_parallel_agents: 1")
			ctx, cancel := context.WithCancel(bg)
			t.Cleanup(cancel)
			// Findings are verified in ID order; the interrupt arrives
			// with ARCH-001's decision, before CORR-001 starts.
			answer := testutil.VerifyPruv(fixedOne)
			e.h.Responders["pruv"] = func(req harness.Request, n int) (json.RawMessage, error) {
				out, err := answer(req, n)
				if testutil.FindingID(req) == "ARCH-001" {
					cancel()
				}
				return out, err
			}
			return nil, ctx
		}, ExitInterrupted, []string{"sift: verify interrupted"}, contract.RunInterrupted},
		{"interrupted before a run", func(t *testing.T, e *cliEnv, _ string) ([]string, context.Context) {
			e.commitFix()
			e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
			ctx, cancel := context.WithCancel(bg)
			cancel()
			return nil, ctx
		}, ExitInterrupted, []string{"sift: verify interrupted before a run was created"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, auditID := newVerifyCLI(t)
			args, ctx := c.setup(t, e, auditID)
			runs, calls := e.runIDs(), len(e.h.Calls())
			code, out, errs := e.siftCtx(ctx, append([]string{"verify"}, args...)...)
			if code != c.code {
				t.Fatalf("exit %d, want %d\n%s\n%s", code, c.code, out, errs)
			}
			after := e.runIDs()
			if c.status == "" {
				if len(after) != len(runs) || len(e.h.Calls()) != calls || out != "" {
					t.Errorf("refusal created %d run(s), made %d agent call(s), printed %q", len(after)-len(runs), len(e.h.Calls())-calls, out)
				}
				mustContain(t, "stderr", errs, c.stderr...)
				return
			}
			if len(after) != len(runs)+1 {
				t.Fatalf("runs %v → %v; want one new run", runs, after)
			}
			id := after[len(after)-1]
			for _, w := range c.stderr {
				mustContain(t, "stderr", errs, strings.ReplaceAll(w, "<run>", id))
			}
			mustContain(t, "stdout", out, "Run:     "+id, "Status:  "+string(c.status))
			if m := e.manifest(id); m.Status != c.status || m.Verifies == nil || m.Verifies.Run != auditID {
				t.Errorf("run %s: status %s, verifies %+v", id, m.Status, m.Verifies)
			}
		})
	}
}

// lockedBuffer is a bytes.Buffer safe for concurrent use.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) snapshot() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// The cost estimate is on stderr before verify calls any agent (ADR 0007).
func TestVerifyEstimateBeforeAgents(t *testing.T) {
	e, _ := newVerifyCLI(t)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
	var stderr lockedBuffer
	var once sync.Once
	var atFirstCall string
	e.h.Before = func(context.Context, harness.Request) error {
		once.Do(func() { atFirstCall = stderr.snapshot() })
		return nil
	}
	d := Deps{Stdout: io.Discard, Stderr: &stderr, Version: "test", Stdin: strings.NewReader(""), Interactive: func() bool { return false },
		NewHarness: func(config.Config) (harness.Harness, error) { return e.h, nil }, Now: e.now}
	if code := Execute(context.Background(), d, []string{"--config", e.cfgPath, "verify"}); code != ExitOK {
		t.Fatalf("verify exit %d\n%s", code, stderr.snapshot())
	}
	once.Do(func() { t.Fatal("verify called no agent") })
	const line = "sift: cost estimate (verify, 2 findings): $0.60\n"
	if !strings.Contains(atFirstCall, line) {
		t.Errorf("stderr at the first agent call lacks %q:\n%s\n--- full stderr:\n%s", line, atFirstCall, stderr.snapshot())
	}
}

// --finding values are trimmed; an empty one is refused rather than
// widening the selection to every finding.
func TestVerifyFindingFlag(t *testing.T) {
	e, _ := newVerifyCLI(t)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
	const refusal = "--finding needs a finding ID; omit it to verify every confirmed or supported_risk finding"
	both := []string{"ARCH-001", "CORR-001"}
	for _, tc := range []struct {
		name string
		args []string
		want []string // nil: refused
	}{
		{"comma-separated", []string{"--finding", "CORR-001,ARCH-001"}, both},
		{"repeated", []string{"--finding", "CORR-001", "--finding", "ARCH-001"}, both},
		{"duplicate", []string{"--finding", "CORR-001", "--finding", "CORR-001,CORR-001"}, []string{"CORR-001"}},
		{"space after comma", []string{"--finding", "CORR-001, ARCH-001"}, both},
		{"empty", []string{"--finding", ""}, nil},
		{"blank", []string{"--finding", " "}, nil},
		{"empty entry", []string{"--finding", "CORR-001,,ARCH-001"}, nil},
		{"empty repeat", []string{"--finding", "CORR-001", "--finding", ""}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runs, calls := e.runIDs(), len(e.h.Calls())
			code, out, errs := e.sift(append([]string{"verify"}, tc.args...)...)
			if tc.want == nil {
				if code != ExitError || out != "" || !strings.Contains(errs, refusal) {
					t.Errorf("exit %d\n%s\n%s", code, out, errs)
				}
				if len(e.runIDs()) != len(runs) || len(e.h.Calls()) != calls {
					t.Errorf("refusal created a run or called an agent")
				}
				return
			}
			if code != ExitOK {
				t.Fatalf("exit %d\n%s\n%s", code, out, errs)
			}
			if m := e.manifest(e.latest().ID); m.Verifies == nil || !slices.Equal(m.Verifies.Findings, tc.want) {
				t.Errorf("verifies %+v, want findings %v", m.Verifies, tc.want)
			}
		})
	}
}

// A partial verify run shows its unverified findings, and the command the
// exit hint names lists exactly them.
func TestVerifyPartialDisplay(t *testing.T) {
	e, _ := newVerifyCLI(t)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(map[string]contract.ValidationDecision{"ARCH-001": accept})
	if code, out, errs := e.sift("verify"); code != ExitPartial {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	id := e.latest().ID
	_, out, _ := e.sift("status")
	mustContain(t, "status", out, "Status:     partial", "Outcomes:   1 still_present, 1 unverified")
	code, out, errs := e.sift("findings", "--run", id, "--outcome", "unverified")
	if code != ExitOK {
		t.Fatalf("findings exit %d\n%s", code, errs)
	}
	var ids []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && (strings.HasPrefix(f[0], "ARCH-") || strings.HasPrefix(f[0], "CORR-")) {
			ids = append(ids, f[0])
		}
	}
	if !slices.Equal(ids, []string{"CORR-001"}) || !strings.Contains(out, "unverified") {
		t.Errorf("--outcome unverified lists %v, want [CORR-001]:\n%s", ids, out)
	}
}

// A partial verify run with no unverified finding (a verification task
// failure) gets no hint to list unverified findings.
func TestVerifyPartialHintNeedsUnverified(t *testing.T) {
	e, _ := newVerifyCLI(t)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
	if code, out, errs := e.sift("verify"); code != ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	run := e.latest()
	m := *e.manifest(run.ID)
	m.Status = contract.RunPartial
	err := runExit(context.Background(), "verify", &audit.Result{Run: run, Manifest: m}, nil)
	var ec *ExitCodeError
	if !errors.As(err, &ec) || ec.Code != ExitPartial || err.Error() != "verify finished with incomplete results (see status)" {
		t.Errorf("runExit = %v", err)
	}
}

// A path overrides the repository the audit recorded; a path that is not
// a repository or lacks the audited commit is refused.
func TestVerifyPath(t *testing.T) {
	e, auditID := newVerifyCLI(t)
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
	// The repository moved: a clone with the fix, while the recorded path
	// still has the audited code (where no agent would run).
	moved := filepath.Join(t.TempDir(), "moved")
	testutil.Git(t, filepath.Dir(moved), "clone", "-q", e.repo, moved)
	testutil.WriteFiles(t, moved, map[string]string{"stats.go": testutil.FixedStatsSource})
	testutil.Git(t, moved, "commit", "-q", "-am", "fix")

	code, out, errs := e.sift("verify", moved)
	if code != ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	m := e.manifest(e.latest().ID)
	want, _ := filepath.EvalSymlinks(moved)
	got, _ := filepath.EvalSymlinks(m.Repository.Path)
	if got != want || m.Verifies == nil || m.Verifies.Run != auditID {
		t.Errorf("repository %s, verifies %+v; want %s", m.Repository.Path, m.Verifies, want)
	}
	mustContain(t, "stdout", out, "Outcomes: 1 fixed, 1 still_present")

	for _, tc := range []struct{ name, path, want string }{
		{"not a repository", t.TempDir(), "not inside a Git repository"},
		{"lacks the audited commit", testutil.StatsRepo(t), "cannot verify run " + auditID},
	} {
		runs, calls := e.runIDs(), len(e.h.Calls())
		code, out, errs := e.sift("verify", tc.path)
		if code != ExitError || out != "" || !strings.Contains(errs, tc.want) {
			t.Errorf("%s: exit %d\n%s\n%s", tc.name, code, out, errs)
		}
		if len(e.runIDs()) != len(runs) || len(e.h.Calls()) != calls {
			t.Errorf("%s: refusal created a run or called an agent", tc.name)
		}
	}
}

// An explicitly empty --run must not fall back to the latest audit, which in a
// shared runs directory may belong to another repository.
func TestVerifyEmptyRun(t *testing.T) {
	e, _ := newVerifyCLI(t)
	e.commitFix()
	e.h.Responders["pruv"] = testutil.VerifyPruv(fixedOne)
	const refusal = "--run needs a run ID; omit it to verify the latest audit run"
	for _, args := range [][]string{{"--run", ""}, {"--run="}, {"--run", "  "}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			runs, calls := e.runIDs(), len(e.h.Calls())
			code, out, errs := e.sift(append([]string{"verify"}, args...)...)
			if code != ExitError || out != "" || !strings.Contains(errs, refusal) {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
			if len(e.runIDs()) != len(runs) || len(e.h.Calls()) != calls {
				t.Errorf("refusal created %d run(s) and made %d agent call(s)", len(e.runIDs())-len(runs), len(e.h.Calls())-calls)
			}
		})
	}
	// Omitting --run still selects the latest audit.
	if code, out, errs := e.sift("verify"); code != ExitOK {
		t.Errorf("verify without --run: exit %d\n%s\n%s", code, out, errs)
	}
}

// An explicitly empty --outcome gets the enum error instead of listing every
// finding, even when the run exists.
func TestFindingsEmptyOutcome(t *testing.T) {
	e, audit := newVerifyCLI(t)
	for _, args := range [][]string{{"--outcome", ""}, {"--outcome="}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, out, errs := e.sift(append([]string{"findings", "--run", audit}, args...)...)
			if code != ExitError || out != "" || !strings.Contains(errs, "--outcome must be one of [fixed still_present cannot_tell unverified]") {
				t.Errorf("exit %d\n%s\n%s", code, out, errs)
			}
		})
	}
}
