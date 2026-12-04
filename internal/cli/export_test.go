package cli

import (
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/export"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

// audited runs the fixture audit and returns its run: CORR-001 confirmed,
// ARCH-001 a supported risk, CORR-002 needs investigation, CORR-003
// rejected.
func (e *cliEnv) audited() *storage.Run {
	e.t.Helper()
	store := storage.Store{Root: e.runs}
	before, err := store.List()
	if err != nil {
		e.t.Fatal(err)
	}
	if code, out, errs := e.sift("audit", e.repo); code != ExitOK {
		e.t.Fatalf("audit exit %d\n%s\n%s", code, out, errs)
	}
	after, err := store.List()
	if err != nil {
		e.t.Fatal(err)
	}
	for _, id := range after {
		if !slices.Contains(before, id) {
			run, err := store.Open(id)
			if err != nil {
				e.t.Fatal(err)
			}
			return run
		}
	}
	e.t.Fatal("audit created no run")
	return nil
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exportIndex(t *testing.T, run *storage.Run) contract.ExportIndex {
	t.Helper()
	var x contract.ExportIndex
	if err := run.ReadJSON(storage.ExportIndexFile, &x); err != nil {
		t.Fatal(err)
	}
	return x
}

// setExportTarget rewrites export.target in the test config.
func (e *cliEnv) setExportTarget(target string) {
	e.t.Helper()
	data, err := os.ReadFile(e.cfgPath)
	if err != nil {
		e.t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^  target: .*$`)
	if !line.Match(data) {
		e.t.Fatal("config has no export target line")
	}
	cfg := line.ReplaceAllLiteralString(string(data), "  target: "+target)
	if err := os.WriteFile(e.cfgPath, []byte(cfg), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// WritesSupported reports whether sift export can write on this platform
// (export.WritesSupported; simulate a platform without with
// -tags sift_nolock).
var WritesSupported = export.WritesSupported

// requireWrites skips a test that needs a successful writing export.
func requireWrites(t *testing.T) {
	t.Helper()
	if !WritesSupported() {
		t.Skip("this platform cannot lock a run, so sift export is dry-run only (export.WritesSupported is false)")
	}
}

// exportArgs is "export" plus args, with --dry-run where writes are
// unsupported: for checks a dry run reaches the same way.
func exportArgs(args ...string) []string {
	out := append([]string{"export"}, args...)
	if !WritesSupported() {
		out = append(out, "--dry-run")
	}
	return out
}

// TestExportNativeFallback runs only where writes are unsupported: sift
// export exits 1 with the platform's refusal and writes nothing, and
// --dry-run works.
func TestExportNativeFallback(t *testing.T) {
	if WritesSupported() {
		t.Skip("this platform can export; see -tags sift_nolock for the fallback")
	}
	e := newCLI(t)
	run := e.audited()
	code, out, errs := e.sift("export")
	if code != ExitError || !strings.Contains(errs, "cannot serialize export index updates on "+runtime.GOOS) ||
		!strings.Contains(errs, "exporting is not supported here (use --dry-run to preview)") {
		t.Errorf("export: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Lstat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("refused export created %s: %v", storage.ExportDir, err)
	}
	code, out, errs = e.sift("export", "--dry-run")
	if code != ExitOK || !strings.Contains(out, "would write") || !strings.Contains(out, "Nothing was written.") {
		t.Errorf("export --dry-run: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Lstat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("dry run created %s: %v", storage.ExportDir, err)
	}
}

var fingerprintRE = regexp.MustCompile(`sift-[0-9a-f]{12}`)

func TestExportDefaultWritesConfirmed(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	code, out, errs := e.sift("export")
	if code != ExitOK {
		t.Fatalf("export exit %d\n%s\n%s", code, out, errs)
	}
	doc := run.Path("export/CORR-001.md")
	fp := fingerprintRE.FindString(out)
	for _, want := range []string{"wrote", doc, "CORR-001", "Max skips the last element", "Exported 1 finding(s) to markdown (" + run.Path("export") + "): 1 written, 0 unchanged."} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if fp == "" {
		t.Fatalf("output has no fingerprint:\n%s", out)
	}
	if strings.Contains(out, "Note:") {
		t.Errorf("a completed run needs no note:\n%s", out)
	}
	entries, err := os.ReadDir(run.Path(storage.ExportDir))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Errorf("export/ should hold CORR-001.md and index.json, has %v", entries)
	}
	body := readFile(t, doc)
	wantPrefix := "---\ntype: Bug\npriority: High\nlabels: [sift, " + fp + "]\n---\n# Max skips the last element\n\n**Confirmed defect** ·"
	if !strings.HasPrefix(body, wantPrefix) {
		t.Errorf("document should start with %q:\n%s", wantPrefix, body)
	}
	for _, want := range []string{"## Problem\n", "## Locations\n", "- `stats.go:6`", "<details><summary>Evidence and validation</summary>", "fingerprint `" + fp + "`", "run `" + run.ID + "`"} {
		if !strings.Contains(body, want) {
			t.Errorf("document missing %q:\n%s", want, body)
		}
	}

	x := exportIndex(t, run)
	if len(x.Entries) != 1 {
		t.Fatalf("index entries = %+v", x.Entries)
	}
	if en := x.Entries[0]; en.FindingID != "CORR-001" || en.Fingerprint != fp || en.Target != contract.ExportMarkdown ||
		en.File != "export/CORR-001.md" || en.ExportedAt.IsZero() {
		t.Errorf("index entry = %+v", en)
	}
	if x.RunID != run.ID {
		t.Errorf("index run_id = %q, want %q", x.RunID, run.ID)
	}
}

func TestExportRerunIsIdempotent(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export exit %d\n%s\n%s", code, out, errs)
	}
	doc, index := readFile(t, run.Path("export/CORR-001.md")), readFile(t, run.Path(storage.ExportIndexFile))
	code, out, errs := e.sift("export")
	if code != ExitOK || !strings.Contains(out, "unchanged") || strings.Contains(out, "wrote") {
		t.Fatalf("re-export: %d\n%s\n%s", code, out, errs)
	}
	if got := readFile(t, run.Path("export/CORR-001.md")); got != doc {
		t.Errorf("re-export changed the document:\n%s\nwas:\n%s", got, doc)
	}
	if got := readFile(t, run.Path(storage.ExportIndexFile)); got != index {
		t.Errorf("re-export changed the index:\n%s\nwas:\n%s", got, index)
	}

	// A hand-edited document is regenerated, and its entry is replaced,
	// not duplicated.
	if err := os.WriteFile(run.Path("export/CORR-001.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, errs = e.sift("export")
	if code != ExitOK || !strings.Contains(out, "wrote") || !strings.Contains(errs, "export/CORR-001.md differs from the generated document; overwriting it") {
		t.Fatalf("export over an edit: %d\n%s\n%s", code, out, errs)
	}
	if got := readFile(t, run.Path("export/CORR-001.md")); got != doc {
		t.Errorf("edited document was not regenerated:\n%s", got)
	}
	if x := exportIndex(t, run); len(x.Entries) != 1 {
		t.Errorf("index entries = %+v", x.Entries)
	}
}

func TestExportStates(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export exit %d\n%s\n%s", code, out, errs)
	}
	code, out, errs := e.sift("export", "--state", "confirmed,supported_risk")
	if code != ExitOK || !strings.Contains(out, "Exported 2 finding(s)") {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	if !regexp.MustCompile(`(?m)^unchanged .*CORR-001`).MatchString(out) || !regexp.MustCompile(`(?m)^wrote .*ARCH-001`).MatchString(out) {
		t.Errorf("actions:\n%s", out)
	}
	arch := readFile(t, run.Path("export/ARCH-001.md"))
	if !strings.HasPrefix(arch, "---\ntype: Story\npriority: High\n") || !strings.Contains(arch, "**Supported risk** ·") {
		t.Errorf("ARCH-001 document:\n%s", arch)
	}
	x := exportIndex(t, run)
	if len(x.Entries) != 2 || x.Entries[0].FindingID != "ARCH-001" || x.Entries[1].FindingID != "CORR-001" {
		t.Errorf("index entries = %+v", x.Entries)
	}
	if x.Entries[0].Fingerprint == x.Entries[1].Fingerprint {
		t.Errorf("distinct findings share a fingerprint: %+v", x.Entries)
	}

	if code, out, _ := e.sift("export", "--state", "needs_investigation", "--state", "unvalidated"); code != ExitOK || !strings.Contains(out, "CORR-002") {
		t.Errorf("needs_investigation: %d\n%s", code, out)
	}
	if code, out, _ := e.sift("export", "--state", "unvalidated"); code != ExitOK || !strings.Contains(out, "No unvalidated findings to export.") {
		t.Errorf("no matches: %d\n%s", code, out)
	}
}

// TestExportRejectsBadStates needs no write, so it runs on every platform.
func TestExportRejectsBadStates(t *testing.T) {
	e := newCLI(t)
	e.audited()
	bad := map[string]string{
		"great":              `"great" is not one of`,
		"rejected":           "rejected findings are not exported",
		"confirmed,rejected": "rejected findings are not exported",
		"candidate":          "candidate findings are not exported",
		"":                   "at least one state is required",
	}
	for state, want := range bad {
		if code, _, errs := e.sift("export", "--state", state); code != ExitError || !strings.Contains(errs, "--state") || !strings.Contains(errs, want) {
			t.Errorf("--state %q: %d %s", state, code, errs)
		}
	}
}

func TestExportDryRun(t *testing.T) {
	e := newCLI(t)
	run := e.audited()
	code, out, errs := e.sift("export", "--dry-run", "--state", "confirmed,supported_risk")
	if code != ExitOK || !strings.Contains(out, "would write") || !strings.Contains(out, "Nothing was written") {
		t.Fatalf("dry run: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("dry run created %s: %v", storage.ExportDir, err)
	}
	// The rest compares dry runs with a real export.
	requireWrites(t)
	if code, _, _ := e.sift("export"); code != ExitOK {
		t.Fatal("export failed")
	}
	index := readFile(t, run.Path(storage.ExportIndexFile))
	code, out, _ = e.sift("export", "--dry-run", "--state", "confirmed,supported_risk")
	if code != ExitOK || !regexp.MustCompile(`(?m)^unchanged .*CORR-001`).MatchString(out) || !regexp.MustCompile(`(?m)^would write .*ARCH-001`).MatchString(out) {
		t.Errorf("dry run after export: %d\n%s", code, out)
	}
	if _, err := os.Stat(run.Path("export/ARCH-001.md")); !os.IsNotExist(err) {
		t.Errorf("dry run wrote ARCH-001.md: %v", err)
	}
	if got := readFile(t, run.Path(storage.ExportIndexFile)); got != index {
		t.Errorf("dry run changed the index")
	}
}

func TestExportRunSelection(t *testing.T) {
	e := newCLI(t)
	// Run IDs sort by time, then randomly within a second, so order the
	// two audits by ID: second is the one sift sees as the latest.
	first, second := e.audited(), e.audited()
	if first.ID > second.ID {
		first, second = second, first
	}
	if code, out, errs := e.sift(exportArgs("--run", first.ID)...); code != ExitOK || !strings.Contains(out, first.Path("export/CORR-001.md")) {
		t.Fatalf("--run: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(second.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("--run %s also exported %s", first.ID, second.ID)
	}

	// A verify run is newer than either audit: the default skips it, and
	// naming it is refused.
	verifyID := "29991231T000000Z-abcdef"
	vrun, err := storage.Store{Root: e.runs}.Create(verifyID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := second.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	m.RunID = verifyID
	m.Verifies = &contract.VerifyTarget{Run: second.ID, SourceRevision: m.Repository.SourceRevision,
		SnapshotDigest: "digest", Findings: []string{"CORR-001"}, FindingsSHA256: "sha"}
	if err := vrun.WriteJSON(storage.ManifestFile, m); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := e.sift(exportArgs()...); code != ExitOK || !strings.Contains(out, second.Path("export/CORR-001.md")) {
		t.Errorf("default should export the latest audit run: %d\n%s\n%s", code, out, errs)
	}
	code, _, errs := e.sift(exportArgs("--run", verifyID)...)
	if code != ExitError || !strings.Contains(errs, "is a verify run (of "+second.ID+")") || !strings.Contains(errs, "sift export --run "+second.ID) {
		t.Errorf("verify run: %d %s", code, errs)
	}
	if _, err := os.Stat(vrun.Path(storage.ExportDir)); !os.IsNotExist(err) {
		t.Errorf("verify run was exported: %v", err)
	}
	if code, _, errs := e.sift("export", "--run", "20200101T000000Z-abcdef"); code != ExitError || !strings.Contains(errs, "not found") {
		t.Errorf("unknown run: %d %s", code, errs)
	}
}

func TestExportIncompleteRunNotes(t *testing.T) {
	e := newCLI(t)
	run := e.audited()
	m, err := run.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	m.Status = contract.RunPartial
	if err := run.WriteJSON(storage.ManifestFile, m); err != nil {
		t.Fatal(err)
	}
	code, out, errs := e.sift(exportArgs()...)
	if code != ExitOK || !strings.HasPrefix(out, "Note: run "+run.ID+" is partial; findings may be incomplete.\n\n") || !strings.Contains(out, "CORR-001") {
		t.Errorf("partial run: %d\n%s\n%s", code, out, errs)
	}
}

func TestExportConfigTarget(t *testing.T) {
	e := newCLI(t)
	run := e.audited()
	e.setExportTarget("markdown")
	if code, out, errs := e.sift(exportArgs()...); code != ExitOK || !strings.Contains(out, "to markdown") {
		t.Fatalf("target markdown: %d\n%s\n%s", code, out, errs)
	}
	if _, err := os.Stat(run.Path("export/CORR-001.md")); WritesSupported() && err != nil {
		t.Error(err)
	}
	e.setExportTarget("jira")
	code, _, errs := e.sift("export")
	if code != ExitError || !strings.Contains(errs, `export.target: "jira" is not one of [markdown tkt]`) {
		t.Errorf("target jira: %d %s", code, errs)
	}
}

func TestExportRejectsForeignIndex(t *testing.T) {
	e := newCLI(t)
	run := e.audited()
	other := &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, "20200101T000000Z-abcdef"), Entries: []contract.ExportEntry{}}
	if err := run.WriteJSON(storage.ExportIndexFile, other); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := e.sift(exportArgs()...); code != ExitError || !strings.Contains(errs, "belongs to run 20200101T000000Z-abcdef") {
		t.Errorf("foreign index: %d %s", code, errs)
	}
	if err := os.WriteFile(run.Path(storage.ExportIndexFile), []byte(`{"kind":"export_index"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, errs := e.sift(exportArgs()...); code != ExitError || !strings.Contains(errs, storage.ExportIndexFile) {
		t.Errorf("invalid index: %d %s", code, errs)
	}
}

// With origin on GitHub, exported locations link to the audited commit,
// without the remote's credentials; without a remote they stay plain.
func TestExportLinksToRemote(t *testing.T) {
	requireWrites(t)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	e := newTktCLI(t)
	e.setExportTarget("markdown")
	run := e.audited()
	commit := strings.TrimSpace(testutil.Git(t, e.repo, "rev-parse", "HEAD"))
	link := "](https://github.com/o/r/blob/" + commit + "/stats.go#L"
	var outs []string
	sift := func(args ...string) (int, string) {
		t.Helper()
		code, out, errs := e.sift(args...)
		outs = append(outs, out, errs)
		return code, out
	}
	if code, out := sift("export", "--run", run.ID); code != ExitOK || !regexp.MustCompile(`(?m)^wrote +.*CORR-001`).MatchString(out) {
		t.Fatalf("export without a remote: %d\n%s", code, out)
	}
	doc := run.Path("export/CORR-001.md")
	if strings.Contains(readFile(t, doc), "](http") {
		t.Errorf("no remote, yet the document links:\n%s", readFile(t, doc))
	}
	testutil.Git(t, e.repo, "remote", "add", "origin", "https://x:s3cret@github.com/o/r.git")
	for i, want := range []string{"wrote", "unchanged"} {
		if code, out := sift("export", "--run", run.ID); code != ExitOK || !regexp.MustCompile(`(?m)^`+want+` +.*CORR-001`).MatchString(out) {
			t.Errorf("export %d with a remote: %d, want %s\n%s", i+1, code, want, out)
		}
	}
	if got := readFile(t, doc); !strings.Contains(got, link) || strings.Contains(got, "s3cret") {
		t.Errorf("document:\n%s", got)
	}
	f := fakeTkt(t)
	e.configureTkt()
	e.setExportTarget("tkt")
	if code, out := sift("export", "--run", run.ID); code != ExitOK {
		t.Fatalf("tkt export: %d\n%s", code, out)
	}
	calls := f.createCalls()
	if len(calls) != 1 {
		t.Fatalf("creates = %q", calls)
	}
	body := ""
	for _, a := range calls[0] {
		if b, ok := strings.CutPrefix(a, "--body="); ok {
			body = b
		}
	}
	if !strings.Contains(body, link) || strings.Contains(strings.Join(calls[0], " "), "s3cret") {
		t.Errorf("tkt create body:\n%s", body)
	}
	for _, o := range outs {
		if strings.Contains(o, "s3cret") {
			t.Errorf("output leaks the remote's credentials:\n%s", o)
		}
	}
}
