// QA Author — adversarial tests for the tkt export target
// Break-It dimensions covered: partial failure (create and label errors,
// the second of two creates failing), idempotency & retries (re-runs,
// label retry, cross-run reuse, shared fingerprints), interrupts (Ctrl-C
// during a create), encoding & input (titles starting with -, empty flag
// values), environment (tkt missing, unconfigured, cwd of every call).
package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

// fakeTktScript stands in for tkt. Every call appends its cwd and
// arguments to $D/log, each followed by NUL, then RS (issue bodies hold
// newlines). cfg succeeds only where ./.sdlc/config.toml exists. create
// prints {"key": "FAKE-<n>"}; it fails while $D/fail-create exists or when
// n is the number in $D/fail-create-at, prints plain text while
// $D/garble-create exists, and waits for $D/release while
// $D/block exists (touching $D/blocked). edit fails while $D/fail-label
// exists, and waits like create while $D/block-edit exists.
const fakeTktScript = `#!/bin/sh
D='%DIR%'
{ printf '%s\000' "$(pwd -P)"; for a in "$@"; do printf '%s\000' "$a"; done; printf '\036'; } >> "$D/log"
case "$1" in
cfg)
  if [ -f ./.sdlc/config.toml ]; then cat "$D/provider" 2>/dev/null || echo markdown; exit 0; fi
  echo "tkt: no .sdlc/config.toml found" >&2; echo "searched upwards" >&2; exit 2;;
create)
  n=$(( $(cat "$D/count" 2>/dev/null || echo 0) + 1 )); echo "$n" > "$D/count"
  if [ -f "$D/block" ]; then : > "$D/blocked"; while [ ! -f "$D/release" ]; do sleep 0.02; done; fi
  if [ -f "$D/fail-create" ] || [ "$(cat "$D/fail-create-at" 2>/dev/null)" = "$n" ]; then echo "tkt: provider exploded" >&2; exit 3; fi
  if [ -f "$D/garble-create" ]; then echo "Created FAKE-$n"; exit 0; fi
  printf '{\n  "key": "FAKE-%s",\n  "summary": "x"\n}\n' "$n"; exit 0;;
edit)
  if [ -f "$D/block-edit" ]; then : > "$D/blocked"; while [ ! -f "$D/release" ]; do sleep 0.02; done; fi
  if [ -f "$D/fail-label" ]; then echo "tkt: label refused" >&2; exit 4; fi
  printf '{"key": "%s"}\n' "$2"; exit 0;;
esac
echo "fake tkt: unexpected call" >&2; exit 9
`

type tktFake struct {
	t   *testing.T
	dir string
}

type tktCall struct {
	cwd  string
	args []string
}

// newTktCLI is newCLI with a clock that advances a second per call, so a
// test's audits get run IDs in creation order (IDs have second resolution;
// two audits in one second would sort at random).
func newTktCLI(t *testing.T) *cliEnv {
	e := newCLI(t)
	e.now = testutil.Monotonic()
	return e
}

// fakeTkt puts the fake tkt first on PATH, in front of TestMain's stub.
func fakeTkt(t *testing.T) *tktFake {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tkt is a shell script")
	}
	f := &tktFake{t: t, dir: t.TempDir()}
	bin := filepath.Join(f.dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "tkt"), []byte(strings.Replace(fakeTktScript, "%DIR%", f.dir, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

// set creates (on) or removes a control file.
func (f *tktFake) set(name string, on bool, content string) {
	f.t.Helper()
	p := filepath.Join(f.dir, name)
	var err error
	if on {
		err = os.WriteFile(p, []byte(content), 0o644)
	} else if err = os.Remove(p); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *tktFake) calls() []tktCall {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "log"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var out []tktCall
	for _, rec := range strings.Split(string(data), "\x1e") {
		if rec == "" {
			continue
		}
		fields := strings.Split(strings.TrimSuffix(rec, "\x00"), "\x00")
		out = append(out, tktCall{cwd: fields[0], args: fields[1:]})
	}
	return out
}

// verbs lists each call's verb, and the key for edit.
func (f *tktFake) verbs() []string {
	var out []string
	for _, c := range f.calls() {
		v := c.args[0]
		if v == "edit" {
			v += " " + c.args[1]
		}
		out = append(out, v)
	}
	return out
}

// reset forgets the calls so far.
func (f *tktFake) reset() { f.set("log", false, "") }

// configureTkt gives the repository a tkt config, excluded from Git so the
// tree stays clean for later audits.
func (e *cliEnv) configureTkt() {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Join(e.repo, ".sdlc"), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.repo, ".sdlc", "config.toml"), []byte("[ticketing]\nprovider = \"jira\"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	exclude := filepath.Join(e.repo, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		e.t.Fatal(err)
	}
	old, _ := os.ReadFile(exclude)
	if err := os.WriteFile(exclude, append(old, "\n.sdlc/\n"...), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// tktEntries returns the run's tkt index entries by finding ID.
func tktEntries(t *testing.T, run *storage.Run) map[string]contract.ExportEntry {
	t.Helper()
	out := map[string]contract.ExportEntry{}
	for _, en := range exportIndex(t, run).Entries {
		if en.Target == contract.ExportTkt {
			out[en.FindingID] = en
		}
	}
	return out
}

func repoPath(t *testing.T, run *storage.Run) string {
	t.Helper()
	m, err := run.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.Repository.Path
}

// assertCwds checks that every tkt call ran in the audited repository.
func (e *cliEnv) assertCwds(f *tktFake) {
	e.t.Helper()
	want, err := filepath.EvalSymlinks(e.repo)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, c := range f.calls() {
		if c.cwd != want {
			e.t.Errorf("tkt %v ran in %s, want %s", c.args, c.cwd, want)
		}
	}
}

func TestExportTktCreatesLabelsAndDedupes(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	code, out, errs := e.sift("export")
	if code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	data, err := report.Load(run)
	if err != nil {
		t.Fatal(err)
	}
	var corr report.Item
	for _, it := range data.Items {
		if it.ID == "CORR-001" {
			corr = it
		}
	}
	fp := fingerprintRE.FindString(out)
	body := report.IssueBody(corr, report.IssueInfo{RunID: run.ID, Fingerprint: fp})
	if !strings.Contains(body, "fingerprint `"+fp+"`") || !strings.Contains(body, "run `"+run.ID+"`") {
		t.Fatalf("issue body lacks the fingerprint or run:\n%s", body)
	}
	want := [][]string{
		{"cfg", "ticketing.provider"},
		{"create", "--json", "--type=Bug", "--summary=Max skips the last element", "--priority=High", "--body=" + body},
		{"edit", "FAKE-1", "--json", "--add-label=sift", "--add-label=" + fp},
	}
	calls := f.calls()
	if len(calls) != len(want) {
		t.Fatalf("tkt calls = %q, want %q", calls, want)
	}
	for i, c := range calls {
		if !slices.Equal(c.args, want[i]) {
			t.Errorf("call %d = %q, want %q", i, c.args, want[i])
		}
	}
	e.assertCwds(f)
	repo := repoPath(t, run)
	if !regexp.MustCompile(`(?m)^created +FAKE-1 +CORR-001 +`+fp+` +Max skips the last element$`).MatchString(out) ||
		!strings.HasSuffix(out, "Exported 1 finding(s) to tkt ("+repo+"): 1 created, 0 reused, 0 labeled, 0 unchanged.\n") {
		t.Errorf("output:\n%s", out)
	}
	en := tktEntries(t, run)["CORR-001"]
	if en.Key != "FAKE-1" || !en.Labeled || en.File != "" || en.SourceRun != "" || en.Fingerprint != fp || en.ExportedAt.IsZero() {
		t.Errorf("index entry = %+v", en)
	}
	if entries, _ := os.ReadDir(run.Path(storage.ExportDir)); len(entries) != 1 {
		t.Errorf("export/ should hold only index.json: %v", entries)
	}

	// Re-run: nothing to create or label.
	index := readFile(t, run.Path(storage.ExportIndexFile))
	f.reset()
	code, out, errs = e.sift("export")
	if code != ExitOK || !strings.HasSuffix(out, "0 created, 0 reused, 0 labeled, 1 unchanged.\n") || !regexp.MustCompile(`(?m)^unchanged +FAKE-1 +CORR-001`).MatchString(out) {
		t.Errorf("re-run: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("re-run tkt calls = %v", got)
	}
	if got := readFile(t, run.Path(storage.ExportIndexFile)); got != index {
		t.Errorf("re-run changed the index:\n%s", got)
	}

	// A new audit of the same repository reuses the ticket.
	second := e.audited()
	if second.ID <= run.ID {
		t.Fatalf("second audit %s does not sort after %s", second.ID, run.ID)
	}
	f.reset()
	code, out, errs = e.sift("export", "--run", second.ID)
	if code != ExitOK || !strings.HasSuffix(out, "0 created, 1 reused, 0 labeled, 0 unchanged.\n") || !regexp.MustCompile(`(?m)^reused +FAKE-1 +CORR-001`).MatchString(out) {
		t.Errorf("new run: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("new run tkt calls = %v, want no create or edit", got)
	}
	if en := tktEntries(t, second)["CORR-001"]; en.Key != "FAKE-1" || en.SourceRun != run.ID || !en.Labeled {
		t.Errorf("new run entry = %+v, want FAKE-1 from %s", en, run.ID)
	}
	e.assertCwds(f)
}

func TestExportTktUnconfiguredFallsBackToMarkdown(t *testing.T) {
	e := newTktCLI(t)
	f := fakeTkt(t)
	run := e.audited()
	code, out, errs := e.sift(exportArgs()...)
	if code != ExitOK || !strings.Contains(out, "to markdown (") {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	note := "sift: exporting to markdown: tkt is not configured for " + repoPath(t, run) + ": tkt: no .sdlc/config.toml found (set export.target to choose explicitly)\n"
	if !strings.Contains(errs, note) {
		t.Errorf("stderr should hold %q:\n%s", note, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want only the probe", got)
	}
	e.assertCwds(f)
	if _, err := os.Stat(run.Path("export/CORR-001.md")); WritesSupported() && err != nil {
		t.Error(err)
	}
}

func TestExportTktCreateFailureLeavesPending(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	// tkt fails after "creating" the ticket (the counter still advances),
	// as a multi-step create can.
	f.set("fail-create", true, "")
	code, out, errs := e.sift("export")
	want := "create ticket for CORR-001: tkt create: exit status 3: tkt: provider exploded; a ticket may have been created: check tkt (summary \"Max skips the last element\"): if it was, run `sift export --run " + run.ID + " --state confirmed --record CORR-001=<KEY>`, otherwise `sift export --run " + run.ID + " --state confirmed --retry-pending`; exported 0 before failing"
	if code != ExitError || !strings.Contains(errs, want) {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, run)["CORR-001"]; !en.Pending || en.Key != "" || en.Labeled {
		t.Errorf("entry = %+v, want pending", en)
	}
	f.set("fail-create", false, "")
	for _, args := range [][]string{{"export"}, {"export", "--dry-run"}} {
		f.reset()
		code, out, errs = e.sift(args...)
		if code != ExitError || !regexp.MustCompile(`(?m)^pending +- +CORR-001`).MatchString(out) ||
			!strings.Contains(errs, "sift: skipping CORR-001: an earlier create of its ticket failed and may have filed a ticket; check tkt for a ticket like \"Max skips the last element\" (the failed create may have used an earlier title): if it exists, run sift export --run "+run.ID+" --state confirmed --record CORR-001=<KEY>; if not, sift export --run "+run.ID+" --state confirmed --retry-pending\n") ||
			!strings.Contains(errs, "skipped 1 finding(s) with a pending create (CORR-001): check tkt for their tickets, then run sift export --run "+run.ID+" --state confirmed with --record") || !strings.Contains(out, ", 1 skipped (pending).") {
			t.Errorf("%v: %d\n%s\n%s", args, code, out, errs)
		}
		if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
			t.Errorf("%v: tkt calls = %v, want no create", args, got)
		}
	}
	f.reset()
	if code, out, errs := e.sift("export", "--dry-run", "--retry-pending"); code != ExitOK || !regexp.MustCompile(`(?m)^would create +- +CORR-001`).MatchString(out) {
		t.Errorf("dry run --retry-pending: %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = e.sift("export", "--retry-pending")
	if code != ExitOK || !strings.Contains(out, "1 created, 0 reused, 0 labeled, 0 unchanged.") {
		t.Errorf("--retry-pending: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "cfg", "create", "edit FAKE-2"}) {
		t.Errorf("tkt calls = %v", got)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Pending || en.Key != "FAKE-2" || !en.Labeled {
		t.Errorf("entry = %+v, want FAKE-2", en)
	}
}

func TestExportTktUnusableCreateOutput(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	f.set("garble-create", true, "")
	code, out, errs := e.sift("export")
	if code != ExitError || !strings.Contains(errs, "tkt create printed no usable ticket key") || !strings.Contains(errs, "a ticket may have been created: check tkt") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create"}) {
		t.Errorf("tkt calls = %v", got)
	}
	if en := tktEntries(t, run)["CORR-001"]; !en.Pending || en.Key != "" {
		t.Errorf("entry = %+v, want pending", en)
	}
}

func TestExportTktRefusesOversizedBody(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	// CORR-001 comes second: the size check must refuse before ARCH-001's
	// ticket is created.
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Claim = strings.Repeat("x", 101<<10)
	})
	code, out, errs := e.sift("export", "--state", "confirmed,supported_risk")
	if code != ExitError || !strings.Contains(errs, "finding CORR-001's issue is ") || !strings.Contains(errs, "over the 102400 bytes tkt can be passed in one argument; nothing was exported (to export the others, leave out its confirmed state with --state)") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
	if _, err := os.Stat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("refused export wrote %s: %v", storage.ExportDir, err)
	}
}

func TestExportTktSecondCreateFails(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	f.set("fail-create-at", true, "2\n")
	// ARCH-001 comes first, then CORR-001.
	code, out, errs := e.sift("export", "--state", "confirmed,supported_risk")
	if code != ExitError || !strings.Contains(errs, "create ticket for CORR-001: ") || !strings.Contains(errs, "exported 1 before failing") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	// The row done before the failure is still printed.
	if !regexp.MustCompile(`(?m)^created +FAKE-1 +ARCH-001`).MatchString(out) {
		t.Errorf("stdout should show ARCH-001's ticket:\n%s", out)
	}
	en := tktEntries(t, run)
	if len(en) != 2 || en["ARCH-001"].Key != "FAKE-1" || !en["ARCH-001"].Labeled || !en["CORR-001"].Pending {
		t.Errorf("entries = %+v, want ARCH-001 recorded and CORR-001 pending", en)
	}
	f.set("fail-create-at", false, "")
	f.reset()
	if code, out, errs := e.sift("export", "--state", "confirmed,supported_risk", "--retry-pending"); code != ExitOK || !strings.Contains(out, "1 created, 0 reused, 0 labeled, 1 unchanged.") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create", "edit FAKE-3"}) {
		t.Errorf("rerun tkt calls = %v", got)
	}
}

func TestExportTktLabelFailureRetried(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	f.set("fail-label", true, "")
	code, out, errs := e.sift("export")
	if code != ExitError || !strings.Contains(errs, "label ticket for CORR-001: tkt edit: exit status 4: tkt: label refused; ticket FAKE-1 was created and recorded, and a rerun adds its labels") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Key != "FAKE-1" || en.Labeled {
		t.Errorf("entry = %+v, want FAKE-1 unlabelled", en)
	}
	f.set("fail-label", false, "")
	f.reset()
	if code, out, _ := e.sift("export", "--dry-run"); code != ExitOK || !regexp.MustCompile(`(?m)^would label +FAKE-1 +CORR-001`).MatchString(out) ||
		!strings.Contains(out, "0 would be created, 0 would be reused, 1 would be labeled, 0 unchanged. Nothing was exported.") {
		t.Errorf("dry run: %d\n%s", code, out)
	}
	code, out, errs = e.sift("export")
	if code != ExitOK || !regexp.MustCompile(`(?m)^labeled +FAKE-1 +CORR-001`).MatchString(out) || !strings.Contains(out, "0 created, 0 reused, 1 labeled, 0 unchanged.") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "cfg", "edit FAKE-1"}) {
		t.Errorf("tkt calls = %v, want the label retried without a create", got)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Key != "FAKE-1" || !en.Labeled {
		t.Errorf("entry = %+v", en)
	}
}

func TestExportTktTargetWithoutTkt(t *testing.T) {
	for _, configured := range []bool{false, true} {
		e := newTktCLI(t)
		f := fakeTkt(t)
		run := e.audited()
		e.setExportTarget("tkt")
		want := "export.target is tkt, but tkt is not configured for " + repoPath(t, run) + ": tkt: no .sdlc/config.toml found; nothing was exported"
		if configured {
			// Configured, but tkt itself is gone.
			e.configureTkt()
			t.Setenv("PATH", t.TempDir())
			want = "export.target is tkt, but tkt is not on PATH; nothing was exported"
		}
		before := dirTree(t, e.runs)
		code, out, errs := e.sift("export")
		if code != ExitError || !strings.Contains(errs, want) {
			t.Errorf("configured=%v: %d\n%s\n%s", configured, code, out, errs)
		}
		assertSameTree(t, before, dirTree(t, e.runs))
		if got := f.verbs(); len(got) > 1 {
			t.Errorf("tkt calls = %v", got)
		}
		// With nothing to export, tkt is not needed.
		if code, out, errs := e.sift("export", "--state", "unvalidated"); code != ExitOK || !strings.Contains(out, "No unvalidated findings to export.") {
			t.Errorf("configured=%v, no findings: %d\n%s\n%s", configured, code, out, errs)
		}
	}
}

func TestExportAutoWithoutTkt(t *testing.T) {
	e := newTktCLI(t)
	run := e.audited()
	t.Setenv("PATH", t.TempDir())
	code, out, errs := e.sift(exportArgs()...)
	if code != ExitOK || !strings.Contains(out, "to markdown (") ||
		!strings.Contains(errs, "sift: exporting to markdown: tkt is not on PATH (set export.target to choose explicitly)\n") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(run.Path("export/CORR-001.md")); WritesSupported() && err != nil {
		t.Error(err)
	}
}

func TestExportMarkdownTargetNeverCallsTkt(t *testing.T) {
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	e.audited()
	e.setExportTarget("markdown")
	if code, out, errs := e.sift(exportArgs()...); code != ExitOK || !strings.Contains(out, "to markdown (") || strings.Contains(errs, "exporting to markdown") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
}

func TestExportTktDryRun(t *testing.T) {
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	before := dirTree(t, e.runs)
	code, out, errs := e.sift("export", "--dry-run")
	if code != ExitOK || !regexp.MustCompile(`(?m)^would create +- +CORR-001`).MatchString(out) ||
		!strings.HasSuffix(out, "Dry run: would export 1 finding(s) to tkt ("+repoPath(t, run)+"): 1 would be created, 0 would be reused, 0 would be labeled, 0 unchanged. Nothing was exported.\n") {
		t.Errorf("dry run: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want only the probe", got)
	}
	assertSameTree(t, before, dirTree(t, e.runs))

	requireWrites(t)
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	second := e.audited()
	f.reset()
	if code, out, errs := e.sift("export", "--dry-run", "--run", second.ID); code != ExitOK || !regexp.MustCompile(`(?m)^would reuse +FAKE-1 +CORR-001`).MatchString(out) {
		t.Errorf("dry run in a new run: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v", got)
	}
}

// TestExportTktNoLock runs only where writes are unsupported (or with
// -tags sift_nolock): the export is refused before any create or edit.
func TestExportTktNoLock(t *testing.T) {
	if WritesSupported() {
		t.Skip("this platform can export; see -tags sift_nolock")
	}
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	code, out, errs := e.sift("export")
	if code != ExitError || !strings.Contains(errs, "cannot serialize export index updates") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create or edit", got)
	}
	if _, err := os.Stat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("refused export wrote %s: %v", storage.ExportDir, err)
	}
	if code, out, _ := e.sift("export", "--dry-run"); code != ExitOK || !strings.Contains(out, "would create") {
		t.Errorf("dry run: %d\n%s", code, out)
	}
}

func TestExportTktInterruptedDuringCreate(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	f.set("block", true, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type result struct {
		code      int
		out, errs string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errs := e.siftCtx(ctx, "export")
		done <- result{code, out, errs}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for _, err := os.Stat(filepath.Join(f.dir, "blocked")); err != nil; _, err = os.Stat(filepath.Join(f.dir, "blocked")) {
		if time.Now().After(deadline) {
			t.Fatal("tkt create never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel() // Ctrl-C while the ticket is being created
	f.set("release", true, "")
	r := <-done
	if r.code != ExitInterrupted || !strings.Contains(r.errs, "export interrupted; exports so far are recorded in "+run.Path(storage.ExportIndexFile)) ||
		!regexp.MustCompile(`(?m)^created +FAKE-1 +CORR-001`).MatchString(r.out) {
		t.Errorf("export: %d\n%s\n%s", r.code, r.out, r.errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create"}) {
		t.Errorf("tkt calls = %v, want no label after the interrupt", got)
	}
	if n := strings.Count(r.errs, "sift: waiting for tkt create to finish; press Ctrl-C again to abort (may leave an unrecorded ticket)\n"); n != 1 {
		t.Errorf("the wait should be announced once, got %d:\n%s", n, r.errs)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Key != "FAKE-1" || en.Labeled {
		t.Errorf("entry = %+v, want FAKE-1 recorded unlabelled", en)
	}
	f.set("block", false, "")
	f.reset()
	if code, out, errs := e.sift("export"); code != ExitOK || !strings.Contains(out, "0 created, 0 reused, 1 labeled, 0 unchanged.") {
		t.Errorf("rerun: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "edit FAKE-1"}) {
		t.Errorf("rerun tkt calls = %v", got)
	}
}

// A tkt export of another run of the repository waits for the one in
// progress; Ctrl-C while it waits exits 130 with nothing exported, and
// exporting it again afterwards reuses the first one's ticket.
func TestExportTktWaitingForOtherRunInterruptedExits130(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	first, second := e.audited(), e.audited()
	f.set("block", true, "")
	type result struct {
		code      int
		out, errs string
	}
	done := make(chan result, 1)
	go func() {
		code, out, errs := e.sift("export", "--run", first.ID)
		done <- result{code, out, errs}
	}()
	deadline := time.Now().Add(20 * time.Second)
	for _, err := os.Stat(filepath.Join(f.dir, "blocked")); err != nil; _, err = os.Stat(filepath.Join(f.dir, "blocked")) {
		if time.Now().After(deadline) {
			t.Fatal("tkt create never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer f.set("release", true, "") // never leave the first export blocked

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	// Ctrl-C as soon as the second export says it is waiting.
	errw := &cancellingWriter{marker: "waiting for another tkt export", cancel: cancel}
	d := Deps{Stdout: &out, Stderr: errw, Version: "test", Stdin: strings.NewReader(""), Interactive: func() bool { return false },
		NewHarness: func(config.Config) (harness.Harness, error) { return e.h, nil }, Now: e.now}
	code := Execute(ctx, d, []string{"--config", e.cfgPath, "export", "--run", second.ID})
	stdout, stderr := out.String(), errw.String()
	if code != ExitInterrupted || !strings.Contains(stderr, "sift: waiting for another tkt export of "+repoPath(t, second)+" to finish") ||
		!strings.Contains(stderr, "export interrupted before anything was written") || strings.Contains(stderr, "recorded in") {
		t.Errorf("second export: %d\n%s\n%s", code, stdout, stderr)
	}
	if _, err := os.Stat(second.Path(storage.ExportIndexFile)); !os.IsNotExist(err) {
		t.Errorf("the interrupted export wrote %s: %v", storage.ExportIndexFile, err)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create", "cfg"}) {
		t.Errorf("tkt calls = %v, want only the first export's create", got)
	}
	f.set("release", true, "")
	if r := <-done; r.code != ExitOK || !strings.Contains(r.out, "1 created") {
		t.Errorf("first export: %d\n%s\n%s", r.code, r.out, r.errs)
	}
	f.set("block", false, "")
	f.set("release", false, "")
	f.reset()
	if code, out, errs := e.sift("export", "--run", second.ID); code != ExitOK || !strings.Contains(out, "0 created, 1 reused") {
		t.Errorf("second export again: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); slices.Contains(got, "create") {
		t.Errorf("tkt calls = %v, want no create", got)
	}
}

func TestExportTktTitleStartingWithDash(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Title = "-rf --type=Story\x1b[0m  every\x00thing"
	})
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	calls := f.calls()
	if len(calls) < 2 || calls[1].args[0] != "create" || !slices.Contains(calls[1].args, "--summary=-rf --type=Story[0m everything") || !slices.Contains(calls[1].args, "--type=Bug") {
		t.Errorf("create call = %q", calls)
	}
}

func TestExportTktSharedFingerprintSharesTicket(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	code, out, errs := e.sift("export", "--state", "confirmed,needs_investigation")
	if code != ExitOK || !strings.Contains(out, "1 created, 1 reused, 0 labeled, 0 unchanged.") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create", "edit FAKE-1"}) {
		t.Errorf("tkt calls = %v, want one ticket", got)
	}
	en := tktEntries(t, run)
	if en["CORR-001"].Key != "FAKE-1" || en["CORR-002"].Key != "FAKE-1" || en["CORR-002"].SourceRun != "" || !en["CORR-002"].Labeled {
		t.Errorf("entries = %+v", en)
	}
}

// Findings that share a fingerprint share a ticket even when exported by
// separate invocations.
func TestExportTktSharedFingerprintAcrossInvocations(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	f.reset()
	code, out, errs := e.sift("export", "--state", "needs_investigation")
	if code != ExitOK || !regexp.MustCompile(`(?m)^reused +FAKE-1 +CORR-002`).MatchString(out) {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no second ticket", got)
	}
	if en := tktEntries(t, run)["CORR-002"]; en.Key != "FAKE-1" || en.SourceRun != "" || !en.Labeled {
		t.Errorf("entry = %+v", en)
	}
}

// A run whose own ticket was reused by a later run, and that then lost
// its index entry, reuses the ticket without naming itself as its source.
func TestExportTktOwnTicketBackFromLaterRun(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitOK {
		t.Fatalf("export A: %d\n%s\n%s", code, out, errs)
	}
	second := e.audited()
	if code, out, errs := e.sift("export", "--run", second.ID); code != ExitOK || !strings.Contains(out, "1 reused") {
		t.Fatalf("export B: %d\n%s\n%s", code, out, errs)
	}
	if err := os.Remove(first.Path(storage.ExportIndexFile)); err != nil {
		t.Fatal(err)
	}
	f.reset()
	for i := 0; i < 2; i++ {
		if code, out, errs := e.sift("export", "--run", first.ID); code != ExitOK {
			t.Errorf("export A again (%d): %d\n%s\n%s", i, code, out, errs)
		}
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
	if en := tktEntries(t, first)["CORR-001"]; en.Key != "FAKE-1" || en.SourceRun != "" {
		t.Errorf("entry = %+v, want FAKE-1 with no source_run", en)
	}
}

// A label failure on a ticket this export did not create says so.
func TestExportTktLabelFailureOnReusedTicket(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	f.set("fail-label", true, "")
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitError {
		t.Fatalf("export A: %d\n%s\n%s", code, out, errs)
	}
	second := e.audited()
	code, out, errs := e.sift("export", "--run", second.ID)
	if code != ExitError || !strings.Contains(errs, "; ticket FAKE-1 is recorded, and a rerun adds its labels") || strings.Contains(errs, "was created") {
		t.Errorf("export B: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, second)["CORR-001"]; en.Key != "FAKE-1" || en.SourceRun != first.ID || en.Labeled {
		t.Errorf("entry = %+v", en)
	}
}

// failPending exports run with tkt create failing, which leaves finding
// id pending, and then lets creates succeed again.
func (e *cliEnv) failPending(f *tktFake, run *storage.Run, id string, args ...string) {
	e.t.Helper()
	f.set("fail-create", true, "")
	if code, out, errs := e.sift(append([]string{"export", "--run", run.ID}, args...)...); code != ExitError || !strings.Contains(errs, "create ticket for "+id) {
		e.t.Fatalf("failing export: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(e.t, run)[id]; !en.Pending {
		e.t.Fatalf("%s entry = %+v, want pending", id, en)
	}
	f.set("fail-create", false, "")
	f.reset()
}

// A pending create blocks the other findings in the run that share its
// fingerprint.
func TestExportTktPendingBlocksSharedFingerprint(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	both := "--state=confirmed,needs_investigation"
	e.failPending(f, run, "CORR-001", both)
	code, out, errs := e.sift("export", both)
	fp := tktEntries(t, run)["CORR-001"].Fingerprint
	if code != ExitError || !regexp.MustCompile(`(?m)^pending +- +CORR-002`).MatchString(out) ||
		!strings.Contains(errs, "sift: skipping CORR-002: a create for its fingerprint "+fp+" in run "+run.ID+" failed") ||
		!strings.Contains(errs, "skipped 2 finding(s) with a pending create (CORR-001, CORR-002)") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
	if code, out, errs := e.sift("export", both, "--retry-pending"); code != ExitOK || !strings.Contains(out, "1 created, 1 reused") {
		t.Errorf("--retry-pending: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "cfg", "create", "edit FAKE-2"}) {
		t.Errorf("tkt calls = %v, want one ticket", got)
	}
}

// A pending create in another run of the repository blocks the
// fingerprint here too, until --retry-pending creates it in this run.
func TestExportTktPendingInAnotherRunBlocks(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	e.failPending(f, first, "CORR-001")
	second := e.audited()
	code, out, errs := e.sift("export", "--run", second.ID)
	if code != ExitError || !regexp.MustCompile(`(?m)^pending +- +CORR-001`).MatchString(out) || !strings.Contains(errs, " in run "+first.ID+" failed") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
	if code, out, errs := e.sift("export", "--run", second.ID, "--retry-pending"); code != ExitOK || !strings.Contains(out, "1 created") {
		t.Errorf("--retry-pending: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, second)["CORR-001"]; en.Key != "FAKE-2" || en.SourceRun != "" || en.Pending {
		t.Errorf("entry = %+v, want FAKE-2 recorded here", en)
	}
	if en := tktEntries(t, first)["CORR-001"]; !en.Pending {
		t.Errorf("the other run's entry = %+v, want it left pending", en)
	}
}

// A pending entry stays pending when its finding's fingerprint changes.
func TestExportTktStalePendingStaysPending(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	e.failPending(f, run, "CORR-001")
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Title = "Max ignores the final element"
	})
	if code, out, errs := e.sift("export"); code != ExitError || !regexp.MustCompile(`(?m)^pending +- +CORR-001`).MatchString(out) {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
}

func TestExportTktRecord(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	e.failPending(f, run, "CORR-001")
	index := readFile(t, run.Path(storage.ExportIndexFile))
	refused := map[string][]string{
		`"-bad" is not a ticket key`:               {"--record", "CORR-001=-bad"},
		"finding NOPE-1 is not among the findings": {"--record", "NOPE-1=X-1"},
		"--record needs <finding-id>=<ticket-key>": {"--record", "CORR-001"},
	}
	for want, args := range refused {
		if code, out, errs := e.sift(append([]string{"export"}, args...)...); code != ExitError || !strings.Contains(errs, want) {
			t.Errorf("%v: %d\n%s\n%s", args, code, out, errs)
		}
	}
	// Refused before tkt is even probed.
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
	code, out, errs := e.sift("export", "--dry-run", "--record", "CORR-001=FAKE-1")
	if code != ExitOK || !regexp.MustCompile(`(?m)^would record +FAKE-1 +CORR-001`).MatchString(out) || !strings.Contains(out, ", 1 would be recorded. Nothing was exported.") {
		t.Errorf("dry run: %d\n%s\n%s", code, out, errs)
	}
	if got := readFile(t, run.Path(storage.ExportIndexFile)); got != index {
		t.Errorf("refused or dry-run exports changed the index:\n%s", got)
	}
	if got := f.verbs(); slices.ContainsFunc(got, func(v string) bool { return v != "cfg" }) {
		t.Errorf("tkt calls = %v, want only probes", got)
	}
	code, out, errs = e.sift("export", "--record", "CORR-001=FAKE-1")
	if code != ExitOK || !regexp.MustCompile(`(?m)^recorded +FAKE-1 +CORR-001`).MatchString(out) || !strings.Contains(out, "0 created, 0 reused, 0 labeled, 0 unchanged, 1 recorded.") {
		t.Errorf("--record: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Key != "FAKE-1" || !en.Labeled || en.Pending {
		t.Errorf("entry = %+v, want FAKE-1 labelled", en)
	}
	f.reset()
	if code, out, errs := e.sift("export", "--record", "CORR-001=OTHER-9"); code != ExitError || !strings.Contains(errs, "CORR-001 already has ticket FAKE-1; nothing was exported") {
		t.Errorf("conflicting key: %d\n%s\n%s", code, out, errs)
	}
	e.setExportTarget("markdown")
	for _, flag := range []string{"--record=CORR-001=FAKE-1", "--retry-pending"} {
		if code, out, errs := e.sift("export", flag); code != ExitError || !strings.Contains(errs, "--record and --retry-pending apply only to the tkt target, and this export goes to markdown") {
			t.Errorf("markdown target, %s: %d\n%s\n%s", flag, code, out, errs)
		}
	}
	if got := f.verbs(); slices.ContainsFunc(got, func(v string) bool { return v != "cfg" }) {
		t.Errorf("tkt calls = %v, want only probes", got)
	}
}

func TestExportTktRefusesNULBeforeAnyCreate(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	// CORR-001 comes after ARCH-001, which must not be created either.
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Claim = "a\x00b"
	})
	code, out, errs := e.sift("export", "--state", "confirmed,supported_risk")
	if code != ExitError || !strings.Contains(errs, "finding CORR-001's issue contains a NUL byte, which cannot be passed to tkt; nothing was exported (to export the others, leave out its confirmed state with --state)") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v, want no create", got)
	}
}

// A key given with --record serves every finding with its fingerprint, in
// either order, so --retry-pending creates nothing for them.
func TestExportTktRecordSharedFingerprint(t *testing.T) {
	requireWrites(t)
	both := "--state=confirmed,needs_investigation"
	for _, pendingID := range []string{"CORR-002", "CORR-001"} {
		t.Run(pendingID, func(t *testing.T) {
			e := newTktCLI(t)
			f := fakeTkt(t)
			e.configureTkt()
			run := e.audited()
			editFindings(t, run, func(fs []contract.Finding) {
				findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
			})
			state := "--state=confirmed"
			if pendingID == "CORR-002" {
				state = "--state=needs_investigation"
			}
			e.failPending(f, run, pendingID, state)
			other := map[string]string{"CORR-001": "CORR-002", "CORR-002": "CORR-001"}[pendingID]
			for _, retry := range []bool{true, false} {
				args := []string{"export", both, "--dry-run", "--record", pendingID + "=FAKE-1"}
				if retry {
					args = append(args, "--retry-pending")
				}
				code, out, errs := e.sift(args...)
				if code != ExitOK || !regexp.MustCompile(`(?m)^would reuse +FAKE-1 +`+other).MatchString(out) || !regexp.MustCompile(`(?m)^would record +FAKE-1 +`+pendingID).MatchString(out) {
					t.Errorf("retry=%v dry run: %d\n%s\n%s", retry, code, out, errs)
				}
			}
			code, out, errs := e.sift("export", both, "--record", pendingID+"=FAKE-1", "--retry-pending")
			if code != ExitOK || !regexp.MustCompile(`(?m)^reused +FAKE-1 +`+other).MatchString(out) || !regexp.MustCompile(`(?m)^recorded +FAKE-1 +`+pendingID).MatchString(out) {
				t.Errorf("export: %d\n%s\n%s", code, out, errs)
			}
			if got := f.verbs(); slices.Contains(got, "create") {
				t.Errorf("tkt calls = %v, want no create", got)
			}
		})
	}
}

// A key given with --record alone unblocks the other findings with its
// fingerprint.
func TestExportTktRecordUnblocksSibling(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	e.failPending(f, run, "CORR-002", "--state=needs_investigation")
	code, out, errs := e.sift("export", "--state=confirmed,needs_investigation", "--record", "CORR-002=FAKE-1")
	if code != ExitOK || !regexp.MustCompile(`(?m)^reused +FAKE-1 +CORR-001`).MatchString(out) || strings.Contains(out, "pending") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); slices.Contains(got, "create") {
		t.Errorf("tkt calls = %v, want no create", got)
	}
}

// --record warns, but goes ahead, when the key belongs to another
// fingerprint or the fingerprint already has another ticket.
func TestExportTktRecordWarnsOnKnownKeys(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	fp := tktEntries(t, first)["CORR-001"].Fingerprint
	_, _, errs := e.sift("export", "--run", first.ID, "--state=needs_investigation", "--record", "CORR-002=FAKE-1")
	if !strings.Contains(errs, "sift: warning: --record CORR-002=FAKE-1: FAKE-1 is already the ticket of CORR-001 in this run, which has fingerprint "+fp+"\n") {
		t.Errorf("same run:\n%s", errs)
	}
	second := e.audited()
	_, _, errs = e.sift("export", "--run", second.ID, "--state=needs_investigation", "--record", "CORR-002=FAKE-1")
	if !strings.Contains(errs, "sift: warning: --record CORR-002=FAKE-1: FAKE-1 is already the ticket of fingerprint "+fp+" in run "+first.ID+"\n") {
		t.Errorf("other run:\n%s", errs)
	}
	code, out, errs := e.sift("export", "--run", second.ID, "--record", "CORR-001=OTHER-1")
	if code != ExitOK || !strings.Contains(errs, "sift: warning: --record CORR-001=OTHER-1: fingerprint "+fp+" already has ticket FAKE-1\n") {
		t.Errorf("known fingerprint: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, second)["CORR-001"]; en.Key != "OTHER-1" {
		t.Errorf("entry = %+v, want the recorded key despite the warning", en)
	}
}

// Ctrl-C while a label is being added waits for it without warning of an
// unrecorded ticket, which only a create can leave.
func TestExportTktInterruptedDuringLabel(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	e.audited()
	f.set("block-edit", true, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan string, 1)
	go func() {
		_, _, errs := e.siftCtx(ctx, "export")
		done <- errs
	}()
	deadline := time.Now().Add(20 * time.Second)
	for _, err := os.Stat(filepath.Join(f.dir, "blocked")); err != nil; _, err = os.Stat(filepath.Join(f.dir, "blocked")) {
		if time.Now().After(deadline) {
			t.Fatal("tkt edit never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	f.set("release", true, "")
	if errs := <-done; !strings.Contains(errs, "sift: waiting for tkt edit to finish; press Ctrl-C again to abort\n") {
		t.Errorf("stderr:\n%s", errs)
	}
}

func TestExportRefusesEmptyRun(t *testing.T) {
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	e.audited()
	before := dirTree(t, e.runs)
	for _, args := range [][]string{{"export", "--run", ""}, {"export", "--run="}, {"export", "--run", "  "}} {
		code, out, errs := e.sift(args...)
		if code != ExitError || !strings.Contains(errs, "--run needs a run ID; omit it to export the latest audit run") {
			t.Errorf("%q: %d\n%s\n%s", args, code, out, errs)
		}
	}
	assertSameTree(t, before, dirTree(t, e.runs))
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
}

func TestFindingsRefusesEmptyState(t *testing.T) {
	e := newTktCLI(t)
	e.audited()
	for _, args := range [][]string{{"findings", "--state", ""}, {"findings", "--state="}} {
		if code, out, errs := e.sift(args...); code != ExitError || !strings.Contains(errs, "--state must be one of") {
			t.Errorf("%q: %d\n%s\n%s", args, code, out, errs)
		}
	}
}

// One key given for two findings with different fingerprints warns, but
// both are recorded.
func TestExportTktRecordSameKeyTwice(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	code, out, errs := e.sift("export", "--run", run.ID, "--state=confirmed,needs_investigation", "--record", "CORR-001=FAKE-9", "--record", "CORR-002=FAKE-9")
	en := tktEntries(t, run)
	want := "sift: warning: --record: FAKE-9 is given for CORR-001 and CORR-002, which have different fingerprints " + en["CORR-001"].Fingerprint + " and " + en["CORR-002"].Fingerprint + "\n"
	if code != ExitOK || !strings.Contains(errs, want) || en["CORR-001"].Key != "FAKE-9" || en["CORR-002"].Key != "FAKE-9" {
		t.Errorf("export: %d\n%s\n%s\n%+v", code, out, errs, en)
	}
}

// A sibling reusing a recorded key that an earlier run created keeps that
// run as its origin and its labels.
func TestExportTktRecordKeepsOrigin(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	second := e.audited()
	editFindings(t, second, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	code, out, errs := e.sift("export", "--run", second.ID, "--state=confirmed,needs_investigation", "--record", "CORR-002=FAKE-1")
	if en := tktEntries(t, second)["CORR-001"]; code != ExitOK || en.Key != "FAKE-1" || en.SourceRun != first.ID || !en.Labeled {
		t.Errorf("export: %d\n%s\n%s\nCORR-001 = %+v, want FAKE-1 from %s, labelled", code, out, errs, en, first.ID)
	}
}

// Recording a finding's own key again after its fingerprint changed does
// not warn that the key belongs to the finding itself.
func TestExportTktRecordOwnKeyNoWarning(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	if code, out, errs := e.sift("export", "--run", run.ID); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Title = "A different title"
	})
	code, out, errs := e.sift("export", "--run", run.ID, "--record", "CORR-001=FAKE-1")
	if code != ExitOK || strings.Contains(errs, "warning") || tktEntries(t, run)["CORR-001"].Key != "FAKE-1" {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
}

// tkt can create tickets for a provider whose adapter has no edit, but
// never label them, so such a provider counts as unusable before anything
// is created: auto exports to Markdown, and target tkt refuses.
func TestExportTktProviderWithoutLabels(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	f.set("provider", true, "jira\n")
	run := e.audited()
	reason := `tkt provider "jira" cannot add labels (tkt edit is not supported for it)`
	e.setExportTarget("tkt")
	before := dirTree(t, e.runs)
	for _, args := range [][]string{{"export"}, {"export", "--dry-run"}} {
		f.reset()
		code, out, errs := e.sift(args...)
		if code != ExitError || !strings.Contains(errs, "export.target is tkt, but "+reason+"; nothing was exported") {
			t.Errorf("%v: %d\n%s\n%s", args, code, out, errs)
		}
		if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
			t.Errorf("%v: tkt calls = %v, want only cfg", args, got)
		}
	}
	assertSameTree(t, before, dirTree(t, e.runs))
	e.setExportTarget("")
	f.reset()
	code, out, errs := e.sift("export")
	if code != ExitOK || !strings.Contains(errs, "sift: exporting to markdown: "+reason+" (set export.target to choose explicitly)") || !strings.Contains(out, "to markdown") {
		t.Errorf("auto: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("auto: tkt calls = %v, want only cfg", got)
	}
	if _, err := os.Stat(run.Path("export/CORR-001.md")); err != nil {
		t.Errorf("auto did not write Markdown: %v", err)
	}
}

// Recovery commands repeat the export's --state, so running one as
// printed resolves the failed finding and exports nothing else.
func TestExportTktRecoveryKeepsStates(t *testing.T) {
	requireWrites(t)
	for _, mode := range []string{"record", "retry-pending"} {
		t.Run(mode, func(t *testing.T) {
			e := newTktCLI(t)
			f := fakeTkt(t)
			e.configureTkt()
			run := e.audited()
			f.set("fail-create", true, "")
			code, out, errs := e.sift("export", "--run", run.ID, "--state", "supported_risk")
			prefix := "sift export --run " + run.ID + " --state supported_risk"
			if code != ExitError || !strings.Contains(errs, "`"+prefix+" --record ARCH-001=<KEY>`") || !strings.Contains(errs, "`"+prefix+" --retry-pending`") {
				t.Fatalf("failing export: %d\n%s\n%s", code, out, errs)
			}
			f.set("fail-create", false, "")
			f.reset()
			cmd := regexp.MustCompile("`(" + regexp.QuoteMeta(prefix) + " --" + mode + "[^`]*)`").FindStringSubmatch(errs)
			if cmd == nil {
				t.Fatalf("no --%s command in:\n%s", mode, errs)
			}
			code, out, errs = e.sift(strings.Fields(strings.ReplaceAll(cmd[1], "<KEY>", "FAKE-1"))[1:]...)
			row := map[string]string{"record": `(?m)^recorded +FAKE-1 +ARCH-001`, "retry-pending": `(?m)^created +FAKE-2 +ARCH-001`}[mode]
			if code != ExitOK || !regexp.MustCompile(row).MatchString(out) || strings.Contains(out, "CORR-001") {
				t.Errorf("%s: %d\n%s\n%s", cmd[1], code, out, errs)
			}
			en := tktEntries(t, run)
			if _, ok := en["CORR-001"]; ok || en["ARCH-001"].Pending || en["ARCH-001"].Key == "" {
				t.Errorf("entries = %+v, want only ARCH-001, keyed", en)
			}
		})
	}
}

// Finding IDs that differ only in letter case get a ticket each: only
// Markdown names files after them.
func TestExportTktCaseDistinctIDs(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		x := findingByID(t, fs, "CORR-002")
		x.ID, x.State = "corr-001", contract.StateConfirmed
	})
	code, out, errs := e.sift("export", "--run", run.ID)
	if code != ExitOK || !regexp.MustCompile(`(?m)^created +FAKE-1 +CORR-001`).MatchString(out) || !regexp.MustCompile(`(?m)^created +FAKE-2 +corr-001`).MatchString(out) {
		t.Errorf("tkt: %d\n%s\n%s", code, out, errs)
	}
	if got := len(f.createCalls()); got != 2 {
		t.Errorf("creates = %d, want 2", got)
	}
	e.setExportTarget("markdown")
	if code, out, errs := e.sift("export", "--run", run.ID); code != ExitError || !strings.Contains(errs, "differ only in letter case") {
		t.Errorf("markdown: %d\n%s\n%s", code, out, errs)
	}
}
