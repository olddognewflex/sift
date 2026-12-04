// QA Author — adversarial tests for the tkt export target, second pass
// Break-It dimensions covered: idempotency (a fingerprint that changes, a
// ticket created by a third run), encoding & input (hostile titles and
// claims, --record argument forms), boundaries (--record outside the
// selected states, a title with nothing printable), environment
// (TKT_CONFIG, a repository path with spaces reached through a symbolic
// link, a repository deleted after its audit).
package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/testutil"
)

// createCalls returns the arguments of every tkt create the fake saw.
func (f *tktFake) createCalls() [][]string {
	var out [][]string
	for _, c := range f.calls() {
		if len(c.args) > 0 && c.args[0] == "create" {
			out = append(out, c.args)
		}
	}
	return out
}

// A keyed finding whose fingerprint changed says it no longer uses its
// ticket, and gets one for its new fingerprint.
func TestExportTktFingerprintChangedNote(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	old := tktEntries(t, run)["CORR-001"].Fingerprint
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Title = "Max ignores the final element"
	})
	f.reset()
	code, out, errs := e.sift("export")
	en := tktEntries(t, run)["CORR-001"]
	note := "sift: CORR-001's fingerprint changed from " + old + " to " + en.Fingerprint + "; it no longer uses FAKE-1\n"
	if code != ExitOK || !strings.Contains(errs, note) || en.Fingerprint == old || en.Key != "FAKE-2" || !en.Labeled ||
		!regexp.MustCompile(`(?m)^created +FAKE-2 +CORR-001 +`+en.Fingerprint).MatchString(out) {
		t.Errorf("export: %d\n%s\n%s\nentry %+v, want FAKE-2 and the note %q", code, out, errs, en, note)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg", "create", "edit FAKE-2"}) {
		t.Errorf("tkt calls = %v", got)
	}
}

// Once a third run has created the ticket a first run's failed create may
// have filed, a second run reuses it with or without --retry-pending, and
// the first run's own pending entry is resolved by --retry-pending without
// another create.
func TestExportTktRetryPendingReusesThirdRunTicket(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	first := e.audited()
	e.failPending(f, first, "CORR-001")
	second, third := e.audited(), e.audited()
	if code, out, errs := e.sift("export", "--run", third.ID, "--retry-pending"); code != ExitOK || !strings.Contains(out, "1 created") {
		t.Fatalf("third run: %d\n%s\n%s", code, out, errs)
	}
	f.reset()
	for _, args := range [][]string{{"--dry-run"}, nil, {"--retry-pending"}} {
		code, out, errs := e.sift(append([]string{"export", "--run", second.ID}, args...)...)
		if code != ExitOK || !regexp.MustCompile(`(?m)^(would reuse|reused|unchanged) +FAKE-2 +CORR-001`).MatchString(out) {
			t.Errorf("second run %v: %d\n%s\n%s", args, code, out, errs)
		}
	}
	if en := tktEntries(t, second)["CORR-001"]; en.Key != "FAKE-2" || en.SourceRun != third.ID || en.Pending || !en.Labeled {
		t.Errorf("second run entry = %+v, want FAKE-2 from %s", en, third.ID)
	}
	// The first run's own pending entry still needs a decision.
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitError || !regexp.MustCompile(`(?m)^pending +- +CORR-001`).MatchString(out) {
		t.Errorf("first run: %d\n%s\n%s", code, out, errs)
	}
	if code, out, errs := e.sift("export", "--run", first.ID, "--retry-pending"); code != ExitOK || !regexp.MustCompile(`(?m)^reused +FAKE-2 +CORR-001`).MatchString(out) {
		t.Errorf("first run --retry-pending: %d\n%s\n%s", code, out, errs)
	}
	if en := tktEntries(t, first)["CORR-001"]; en.Key != "FAKE-2" || en.SourceRun != third.ID || en.Pending {
		t.Errorf("first run entry = %+v, want FAKE-2 from %s", en, third.ID)
	}
	if got := f.createCalls(); len(got) != 0 {
		t.Errorf("tkt create was called %d time(s), want none", len(got))
	}
}

// --record for a finding of the run outside the selected states is
// refused, pointing at --state, before tkt is run or anything is written.
func TestExportTktRecordOutsideSelectedStates(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	before := dirTree(t, e.runs)
	code, out, errs := e.sift("export", "--run", run.ID, "--record", "CORR-002=FAKE-7")
	if code != ExitError || !strings.Contains(errs, "--record CORR-002=FAKE-7: finding CORR-002 is not among the findings of run "+run.ID+" being exported (see --state)") {
		t.Errorf("default --state: %d\n%s\n%s", code, out, errs)
	}
	assertSameTree(t, before, dirTree(t, e.runs))
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
	// Selected, it is recorded.
	if code, out, errs := e.sift("export", "--run", run.ID, "--state=needs_investigation", "--record", "CORR-002=FAKE-7"); code != ExitOK || !regexp.MustCompile(`(?m)^recorded +FAKE-7 +CORR-002`).MatchString(out) {
		t.Errorf("--state=needs_investigation: %d\n%s\n%s", code, out, errs)
	}
}

// --record values: surrounding blanks are ignored; a key with = or a
// blank in it, an empty ID or key, and two keys for one finding are
// refused without running tkt or writing anything.
func TestExportTktRecordArgumentForms(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	e.failPending(f, run, "CORR-001")
	before := dirTree(t, e.runs)
	for _, tc := range []struct {
		records []string
		want    string
	}{
		{[]string{"CORR-001=FAKE=1"}, `"FAKE=1" is not a ticket key`},
		{[]string{"CORR-001=FAKE 1"}, `"FAKE 1" is not a ticket key`},
		{[]string{"CORR-001=--help"}, `"--help" is not a ticket key`},
		{[]string{"CORR-001=" + strings.Repeat("K", 201)}, "is not a ticket key"},
		{[]string{"=FAKE-1"}, `--record needs <finding-id>=<ticket-key>, once per finding; got "=FAKE-1"`},
		{[]string{" =FAKE-1"}, "--record needs <finding-id>=<ticket-key>"},
		{[]string{"CORR-001="}, "--record needs <finding-id>=<ticket-key>"},
		{[]string{"CORR-001= "}, "--record needs <finding-id>=<ticket-key>"},
		{[]string{"CORR-001=FAKE-1,CORR-001=FAKE-2"}, `once per finding; got "CORR-001=FAKE-2"`},
		{[]string{"CORR-001=FAKE-1", "CORR-001=FAKE-2"}, "once per finding"},
	} {
		args := []string{"export", "--run", run.ID}
		for _, r := range tc.records {
			args = append(args, "--record", r)
		}
		if code, out, errs := e.sift(args...); code != ExitError || !strings.Contains(errs, tc.want) {
			t.Errorf("%q: %d\n%s\n%s\nwant %q", tc.records, code, out, errs, tc.want)
		}
	}
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
	assertSameTree(t, before, dirTree(t, e.runs))
	for _, records := range [][]string{{" CORR-001 = FAKE-1 "}, {"CORR-001=FAKE-1\n"}, {"CORR-001=FAKE-1", "CORR-001=FAKE-1"}} {
		args := []string{"export", "--run", run.ID, "--dry-run"}
		for _, r := range records {
			args = append(args, "--record", r)
		}
		if code, out, errs := e.sift(args...); code != ExitOK || !regexp.MustCompile(`(?m)^would record +FAKE-1 +CORR-001`).MatchString(out) {
			t.Errorf("%q: %d\n%s\n%s", records, code, out, errs)
		}
	}
}

// Hostile titles and claims reach tkt as exactly one summary and one body
// argument each, never as flags or shell code.
func TestExportTktHostileTitlesAndClaims(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	pwned := filepath.Join(e.repo, "pwned")
	long := strings.TrimSpace(strings.Repeat("long ", 10000))
	for _, tc := range []struct{ title, claim, summary string }{
		// Titles without letters or digits all share one fingerprint, so
		// each of these has a word.
		{"-- a", "--body=evil --type=Story", "-- a"},
		{"-b", "-", "-b"},
		{"=c=", "=x=", "=c="},
		{"--type=Story --summary=x", "--priority=Highest", "--type=Story --summary=x"},
		{`"dq" 'sq' $(touch ` + pwned + `) ; touch ` + pwned + ` | cat`, "`touch " + pwned + "`", `"dq" 'sq' $(touch ` + pwned + `) ; touch ` + pwned + ` | cat`},
		{"Ünïcödé — 🐛 汉字", "claim ✓", "Ünïcödé — 🐛 汉字"},
		{"line one\r\nline two", "a\r\nb", "line one line two"},
		{"  padded\ttitle\v ", "x", "padded title"},
		{long, "y", long},
	} {
		editFindings(t, run, func(fs []contract.Finding) {
			c := findingByID(t, fs, "CORR-001")
			c.Title, c.Claim = tc.title, tc.claim
		})
		f.reset()
		if code, out, errs := e.sift("export", "--run", run.ID); code != ExitOK {
			t.Errorf("%.40q: %d\n%.400s\n%.400s", tc.title, code, out, errs)
			continue
		}
		creates := f.createCalls()
		if len(creates) != 1 {
			t.Errorf("%.40q: %d creates, want 1", tc.title, len(creates))
			continue
		}
		c := creates[0]
		if len(c) != 6 || c[1] != "--json" || c[2] != "--type=Bug" || c[3] != "--summary="+tc.summary || c[4] != "--priority=High" ||
			!strings.HasPrefix(c[5], "--body=") || !strings.Contains(c[5], "## Problem\n\n"+strings.TrimSpace(tc.claim)+"\n") {
			t.Errorf("%.40q: create args = %.600q", tc.title, c)
		}
	}
	if _, err := os.Stat(pwned); !os.IsNotExist(err) {
		t.Errorf("a title ran shell code: %v", err)
	}
}

// A title with nothing printable in it is never sent to tkt as an empty
// summary: trackers require one, so the create would fail (or file a
// ticket nobody can find) and leave the finding pending for good.
func TestExportTktNeverSendsEmptySummary(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-001").Title = "\x00\x07\x1b"
	})
	code, out, errs := e.sift("export", "--run", run.ID)
	for _, c := range f.createCalls() {
		if slices.Contains(c, "--summary=") {
			t.Errorf("tkt create got an empty summary (exit %d):\n%q\n%q", code, out, errs)
		}
	}
}

// tkt finds its configuration through TKT_CONFIG too, so Sift passes the
// environment through, for the probe and for every create and edit.
func TestExportTktHonoursTktConfig(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(dir, "log")
	// This fake is configured only through TKT_CONFIG; it logs each call's
	// verb and TKT_CONFIG.
	script := `#!/bin/sh
echo "$1 ${TKT_CONFIG-unset}" >> '` + log + `'
[ -n "$TKT_CONFIG" ] && [ -f "$TKT_CONFIG" ] || { echo "tkt: no config" >&2; exit 2; }
case "$1" in
cfg) echo markdown;;
create) echo '{"key": "ENV-1"}';;
edit) echo '{}';;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "tkt"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := e.audited()
	if code, out, errs := e.sift("export", "--dry-run"); code != ExitOK || !strings.Contains(errs, "tkt is not configured for") || !strings.Contains(out, "to markdown") {
		t.Errorf("without TKT_CONFIG: %d\n%s\n%s", code, out, errs)
	}
	cfg := filepath.Join(dir, "board", "config.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[ticketing]\nprovider = \"jira\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TKT_CONFIG", cfg) // read only by the fake above, first on PATH
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := e.sift("export"); code != ExitOK || !regexp.MustCompile(`(?m)^created +ENV-1 +CORR-001`).MatchString(out) {
		t.Errorf("with TKT_CONFIG: %d\n%s\n%s", code, out, errs)
	}
	if got, want := readFile(t, log), "cfg "+cfg+"\ncreate "+cfg+"\nedit "+cfg+"\n"; got != want {
		t.Errorf("tkt calls:\n%s\nwant\n%s", got, want)
	}
	if en := tktEntries(t, run)["CORR-001"]; en.Key != "ENV-1" || !en.Labeled {
		t.Errorf("entry = %+v", en)
	}
}

// A repository whose path has spaces, audited once through a symbolic
// link and once directly, is one repository: tkt runs in its real path,
// and the second audit reuses the first one's ticket.
func TestExportTktRepoPathWithSpacesAndSymlink(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	parent := t.TempDir()
	real := filepath.Join(parent, "my repo")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, real, "init", "-q")
	testutil.WriteFiles(t, real, map[string]string{"go.mod": "module example.com/stats\n", "stats.go": testutil.StatsSource})
	testutil.Git(t, real, "add", "-A")
	testutil.Git(t, real, "commit", "-q", "-m", "initial")
	link := filepath.Join(parent, "link to repo")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	e.repo = link
	e.configureTkt()
	first := e.audited()
	if code, out, errs := e.sift("export", "--run", first.ID); code != ExitOK || !strings.Contains(out, "1 created") {
		t.Fatalf("export through the link: %d\n%s\n%s", code, out, errs)
	}
	e.assertCwds(f)
	e.repo = real
	second := e.audited()
	if a, b := repoPath(t, first), repoPath(t, second); a != b {
		t.Errorf("recorded repository paths differ: %q and %q", a, b)
	}
	f.reset()
	if code, out, errs := e.sift("export", "--run", second.ID); code != ExitOK || !regexp.MustCompile(`(?m)^reused +FAKE-1 +CORR-001`).MatchString(out) {
		t.Errorf("export directly: %d\n%s\n%s", code, out, errs)
	}
	if got := f.verbs(); !slices.Equal(got, []string{"cfg"}) {
		t.Errorf("tkt calls = %v", got)
	}
	e.assertCwds(f)
}

// A repository deleted after its audit: automatic export falls back to
// markdown, saying why; export.target tkt refuses. Neither runs tkt.
func TestExportTktRepoDeletedAfterAudit(t *testing.T) {
	requireWrites(t)
	e := newTktCLI(t)
	f := fakeTkt(t)
	e.configureTkt()
	run := e.audited()
	repo := repoPath(t, run)
	if err := os.RemoveAll(e.repo); err != nil {
		t.Fatal(err)
	}
	code, out, errs := e.sift("export")
	if code != ExitOK || !strings.Contains(errs, "sift: exporting to markdown: repository "+repo+" does not exist (set export.target to choose explicitly)\n") ||
		!strings.Contains(out, "to markdown (") {
		t.Errorf("auto: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(run.Path("export/CORR-001.md")); err != nil {
		t.Error(err)
	}
	e.setExportTarget("tkt")
	before := dirTree(t, e.runs)
	if code, out, errs := e.sift("export", "--state=needs_investigation"); code != ExitError || !strings.Contains(errs, "export.target is tkt, but repository "+repo+" does not exist; nothing was exported") {
		t.Errorf("tkt: %d\n%s\n%s", code, out, errs)
	}
	assertSameTree(t, before, dirTree(t, e.runs))
	if got := f.calls(); len(got) != 0 {
		t.Errorf("tkt calls = %q, want none", got)
	}
	if _, ok := tktEntries(t, run)["CORR-002"]; ok {
		t.Error("refused export recorded an entry")
	}
}
