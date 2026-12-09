// QA Author — adversarial tests
// Break-It dimensions covered: encoding & input (path traversal in finding
// IDs, case-colliding IDs, front-matter injection through titles), partial
// failure (interrupt, read and write errors partway through), idempotency
// & retries (re-runs, lost index, stale entries), time (UTC timestamps),
// authorization-ish boundaries (verify runs, foreign indexes).
package export

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

const runID = "20261101T100000Z-cccccc"

var (
	now1 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	now2 = time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
)

func at(t time.Time) func() time.Time { return func() time.Time { return t } }

func mkFinding(id string, cat contract.Category, d contract.FindingDraft, state contract.ValidationState) contract.Finding {
	return contract.Finding{
		FindingDraft: d, ID: id, Category: cat, ReportedBy: string(cat),
		SourceRevision: "rev1", State: state, StateReason: "passed the gate",
		EvidenceChecks: []contract.EvidenceCheck{{Index: 0, Status: contract.CheckVerified, Detail: "matches"}},
	}
}

// fixtureFindings mirrors the CLI fixture: ARCH-001 supported risk,
// CORR-001 confirmed, CORR-002 needs investigation, CORR-003 rejected.
func fixtureFindings() []contract.Finding {
	arch := testutil.ArchitectureReview().Findings[0]
	corr := testutil.CorrectnessReview().Findings
	return []contract.Finding{
		mkFinding("ARCH-001", contract.CategoryArchitecture, arch, contract.StateSupportedRisk),
		mkFinding("CORR-001", contract.CategoryCorrectness, corr[0], contract.StateConfirmed),
		mkFinding("CORR-002", contract.CategoryCorrectness, corr[1], contract.StateNeedsInvestigation),
		mkFinding("CORR-003", contract.CategoryCorrectness, corr[2], contract.StateRejected),
	}
}

func mustT(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// newRun builds an audit run by hand with the given final findings and
// validation records. verifies, when set, makes it a verify run.
func newRun(t *testing.T, findings []contract.Finding, decs []contract.DecisionRecord, verifies *contract.VerifyTarget) *storage.Run {
	t.Helper()
	// Nest the store so a path that escapes the run still lands inside
	// the test's directory, where tree() can see it.
	return newRunIn(t, filepath.Join(t.TempDir(), "outer", "runs"), runID, findings, decs, verifies)
}

// newRunIn is newRun for run id in the store at storeRoot.
func newRunIn(t *testing.T, storeRoot, runID string, findings []contract.Finding, decs []contract.DecisionRecord, verifies *contract.VerifyTarget) *storage.Run {
	t.Helper()
	store := storage.Store{Root: storeRoot}
	run, err := store.Create(runID)
	mustT(t, err)
	m := &contract.Manifest{
		Header: contract.NewHeader(contract.KindManifest, runID), Status: contract.RunCompleted,
		CreatedAt:  now1,
		Repository: contract.Repository{Path: "/repo", Commit: "rev1", SourceRevision: "rev1", DirtyPolicy: contract.DirtyRefuse},
		Harness:    contract.HarnessInfo{Name: "fake", Version: "1"},
		Verifies:   verifies,
	}
	mustT(t, run.WriteJSON(storage.ManifestFile, m))
	set := &contract.FindingSet{Header: contract.NewHeader(contract.KindFindings, runID), Findings: findings}
	if verifies == nil {
		mustT(t, run.WriteJSON(storage.CandidatesFile, set))
	}
	mustT(t, run.WriteJSON(storage.FindingsFile, set))
	if decs != nil {
		mustT(t, run.WriteJSON(storage.DecisionsFile, &contract.DecisionSet{Header: contract.NewHeader(contract.KindDecisions, runID), Decisions: decs}))
	}
	return run
}

func mkItem(f contract.Finding, s contract.Severity) report.Item {
	return report.Item{Finding: f, Severity: s, Confidence: contract.ConfidenceHigh}
}

// testRoot is the test directory that holds the run's store: three levels
// above the run.
func testRoot(run *storage.Run) string {
	return filepath.Dir(filepath.Dir(filepath.Dir(run.Dir)))
}

func fixtureRun(t *testing.T) *storage.Run { return newRun(t, fixtureFindings(), nil, nil) }

func opts(run *storage.Run, now time.Time, states ...contract.ValidationState) Options {
	return Options{Run: run, Target: contract.ExportMarkdown, States: states, Now: at(now)}
}

func readIndexT(t *testing.T, run *storage.Run) contract.ExportIndex {
	t.Helper()
	var x contract.ExportIndex
	mustT(t, run.ReadJSON(storage.ExportIndexFile, &x))
	return x
}

func entryIDs(x contract.ExportIndex) []string {
	ids := []string{}
	for _, e := range x.Entries {
		ids = append(ids, e.FindingID)
	}
	return ids
}

func itemIDs(items []Item) []string {
	ids := []string{}
	for _, it := range items {
		ids = append(ids, it.FindingID+":"+string(it.Action))
	}
	return ids
}

func readBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	mustT(t, err)
	return b
}

func absent(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s should not exist: %v", p, err)
	}
}

// tree lists every path under root with its size and mode, so a test can
// prove nothing was created, removed or rewritten anywhere under it.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	mustT(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = info.Mode().String() + " " + strconv.FormatInt(info.Size(), 10) + " " + info.ModTime().String()
		return nil
	}))
	return out
}

func sameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, v := range after {
		if before[p] != v {
			t.Errorf("export touched %s (%q, was %q)", p, v, before[p])
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("export removed %s", p)
		}
	}
}

// cancelOn is a Log writer that cancels its context once a note contains
// marker: a hook into the export loop between documents.
type cancelOn struct {
	marker string
	cancel context.CancelFunc
	log    strings.Builder
}

func (c *cancelOn) Write(p []byte) (int, error) {
	c.log.Write(p)
	if strings.Contains(string(p), c.marker) {
		c.cancel()
	}
	return len(p), nil
}

// funcWriter runs fn on every note.
type funcWriter func(string)

func (f funcWriter) Write(p []byte) (int, error) { f(string(p)); return len(p), nil }

// ---------------------------------------------------------------------------
// Unsafe and colliding IDs

func TestRunRefusesUnsafeFindingIDBeforeAnyWrite(t *testing.T) {
	unsafe := []string{
		"../../../pwn",  // escapes the run directory
		"x/../../index", // cleans to <run>/index.md
		"a/b",           // a subdirectory of export/
		".hidden",       // a dot file
		"..",            // the parent directory
		"-",             // empty-ish: no letter or digit
		"_x",            // must start with a letter or digit
		"CORR 001",      // whitespace
		"CORR-001\n",    // trailing newline ($ must not match before it)
		"CORR-009.md",   // a dot inside the name
	}
	for _, id := range unsafe {
		for _, dry := range []bool{false, true} {
			t.Run(strconv.Quote(id)+"/dry="+strconv.FormatBool(dry), func(t *testing.T) {
				fs := fixtureFindings()
				// A second confirmed finding with the crafted ID. CORR-001
				// is safe and confirmed, so a lazy check would write it
				// first.
				bad := fs[2]
				bad.ID, bad.State = id, contract.StateConfirmed
				fs[2] = bad
				run := newRun(t, fs, nil, nil)
				root := testRoot(run)
				before := tree(t, root)
				o := opts(run, now1, contract.StateConfirmed)
				o.DryRun = dry
				res, err := Run(context.Background(), o)
				// Keep going on acceptance, to show what was written.
				if err == nil {
					t.Errorf("unsafe ID %q was accepted: %v", id, itemIDs(res.Items))
				} else {
					for _, want := range []string{strconv.Quote(id), "cannot be used as a file name", "nothing was exported"} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("error should contain %q: %v", want, err)
						}
					}
				}
				if len(res.Items) != 0 {
					t.Errorf("refused export reported items: %+v", res.Items)
				}
				absent(t, run.Path(storage.ExportDir))
				sameTree(t, before, tree(t, root))
			})
		}
	}
}

func TestRunIgnoresUnsafeIDOutsideSelection(t *testing.T) {
	fs := fixtureFindings()
	fs[3].ID = "../../../pwn" // CORR-003 is rejected: never exported
	run := newRun(t, fs, nil, nil)
	res, err := Run(context.Background(), writeOrPreview(opts(run, now1, contract.StateConfirmed)))
	if err != nil {
		t.Fatalf("an unselected finding's ID must not block the export: %v", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"CORR-001:" + string(writeAction())}) {
		t.Errorf("items = %v", got)
	}
}

func TestRunRefusesCaseCollidingIDs(t *testing.T) {
	for _, dry := range []bool{false, true} {
		t.Run("dry="+strconv.FormatBool(dry), func(t *testing.T) {
			fs := fixtureFindings()
			fs[2].ID, fs[2].State = "corr-001", contract.StateConfirmed
			run := newRun(t, fs, nil, nil)
			root := testRoot(run)
			before := tree(t, root)
			o := opts(run, now1, contract.StateConfirmed)
			o.DryRun = dry
			res, err := Run(context.Background(), o)
			if err == nil {
				t.Fatalf("CORR-001 and corr-001 share a file on case-insensitive filesystems; export should refuse: %+v", res)
			}
			for _, want := range []string{`"CORR-001"`, `"corr-001"`, "differ only in letter case", "nothing was exported"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error should contain %q: %v", want, err)
				}
			}
			absent(t, run.Path(storage.ExportDir))
			sameTree(t, before, tree(t, root))
		})
	}
}

// ---------------------------------------------------------------------------
// Interrupts and failures partway through

var threeStates = []contract.ValidationState{contract.StateConfirmed, contract.StateSupportedRisk, contract.StateNeedsInvestigation}

func TestRunInterruptedAfterFirstDocument(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	// ARCH-001 is first in ID order. A stale copy makes Run log a note
	// just before writing it; the hook cancels there, so ARCH-001 is
	// written and nothing after it is.
	mustT(t, run.WriteFile("export/ARCH-001.md", []byte("stale\n")))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hook := &cancelOn{marker: "export/ARCH-001.md differs", cancel: cancel}
	o := opts(run, now1, threeStates...)
	o.Log = hook
	res, err := Run(ctx, o)
	// The CLI relies on the bare error to know the index was saved.
	if err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled itself", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:wrote"}) {
		t.Errorf("items = %v, want only ARCH-001 written", got)
	}
	if string(readBytes(t, run.Path("export/ARCH-001.md"))) == "stale\n" {
		t.Error("ARCH-001.md was not written")
	}
	absent(t, run.Path("export/CORR-001.md"))
	absent(t, run.Path("export/CORR-002.md"))
	x := readIndexT(t, run)
	if got := entryIDs(x); !slices.Equal(got, []string{"ARCH-001"}) {
		t.Errorf("index entries = %v, want only the document written", got)
	}
}

func TestRunPreCancelledWritesNothing(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, opts(run, now1, threeStates...))
	if err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(res.Items) != 0 {
		t.Errorf("items = %+v", res.Items)
	}
	absent(t, run.Path(storage.ExportDir))
}

func TestRunReadFailurePartwayRecordsEarlierDocuments(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	// CORR-001.md is a directory: reading it fails after ARCH-001 is
	// written.
	mustT(t, os.MkdirAll(run.Path("export/CORR-001.md"), 0o755))
	res, err := Run(context.Background(), opts(run, now1, threeStates...))
	if err == nil || !strings.Contains(err.Error(), "read export/CORR-001.md") {
		t.Fatalf("err = %v, want a read error naming export/CORR-001.md", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("a read failure is not an interrupt: %v", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:wrote"}) {
		t.Errorf("items = %v", got)
	}
	x := readIndexT(t, run) // ReadJSON validates the index
	if got := entryIDs(x); !slices.Equal(got, []string{"ARCH-001"}) {
		t.Errorf("index entries = %v, want only ARCH-001", got)
	}
	absent(t, run.Path("export/CORR-002.md"))
}

func TestRunWriteFailurePartwayRecordsEarlierDocuments(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	// Stale copies of both documents make Run log a note before each
	// write. Just before CORR-001 is written, its path becomes a
	// non-empty directory, so the rename onto it fails.
	mustT(t, run.WriteFile("export/ARCH-001.md", []byte("stale\n")))
	mustT(t, run.WriteFile("export/CORR-001.md", []byte("stale\n")))
	o := opts(run, now1, threeStates...)
	o.Log = funcWriter(func(note string) {
		if !strings.Contains(note, "export/CORR-001.md differs") {
			return
		}
		p := run.Path("export/CORR-001.md")
		mustT(t, os.Remove(p))
		mustT(t, os.MkdirAll(filepath.Join(p, "keep"), 0o755))
	})
	res, err := Run(context.Background(), o)
	if err == nil || !strings.Contains(err.Error(), "write export/CORR-001.md") {
		t.Fatalf("err = %v, want a write error naming export/CORR-001.md", err)
	}
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:wrote"}) {
		t.Errorf("items = %v", got)
	}
	x := readIndexT(t, run)
	if got := entryIDs(x); !slices.Equal(got, []string{"ARCH-001"}) {
		t.Errorf("index entries = %v, want only ARCH-001", got)
	}
	absent(t, run.Path("export/CORR-002.md"))
	// The failed atomic write leaves no temporary file behind.
	entries, err := os.ReadDir(run.Path(storage.ExportDir))
	mustT(t, err)
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("temporary file left behind: %s", e.Name())
		}
	}
}

// ---------------------------------------------------------------------------
// Selection, dry runs, idempotency

func TestRunStateFiltering(t *testing.T) {
	requireWrites(t)
	cases := []struct {
		states []contract.ValidationState
		want   []string
	}{
		{[]contract.ValidationState{contract.StateSupportedRisk}, []string{"ARCH-001:wrote"}},
		{[]contract.ValidationState{contract.StateNeedsInvestigation}, []string{"CORR-002:wrote"}},
		{[]contract.ValidationState{contract.StateUnvalidated}, []string{}},
		// Sorted by ID whatever the order of the states.
		{[]contract.ValidationState{contract.StateNeedsInvestigation, contract.StateConfirmed, contract.StateSupportedRisk, contract.StateUnvalidated},
			[]string{"ARCH-001:wrote", "CORR-001:wrote", "CORR-002:wrote"}},
	}
	for _, c := range cases {
		run := fixtureRun(t)
		res, err := Run(context.Background(), opts(run, now1, c.states...))
		if err != nil {
			t.Fatalf("%v: %v", c.states, err)
		}
		if got := itemIDs(res.Items); !slices.Equal(got, c.want) {
			t.Errorf("%v: items = %v, want %v", c.states, got, c.want)
		}
		absent(t, run.Path("export/CORR-003.md"))
		if len(c.want) == 0 {
			absent(t, run.Path(storage.ExportDir))
		}
	}
	run := fixtureRun(t)
	for _, bad := range [][]contract.ValidationState{{contract.StateRejected}, {contract.StateConfirmed, contract.StateCandidate}, nil} {
		if _, err := Run(context.Background(), opts(run, now1, bad...)); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
	absent(t, run.Path(storage.ExportDir))
}

func TestRunDryRunWritesNothing(t *testing.T) {
	run := fixtureRun(t)
	o := opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk)
	o.DryRun = true
	res, err := Run(context.Background(), o)
	mustT(t, err)
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:would write", "CORR-001:would write"}) {
		t.Errorf("dry run items = %v", got)
	}
	absent(t, run.Path(storage.ExportDir))

	// The rest compares a dry run with a real export.
	requireWrites(t)
	_, err = Run(context.Background(), opts(run, now1, contract.StateConfirmed))
	mustT(t, err)
	index := readBytes(t, run.Path(storage.ExportIndexFile))
	res, err = Run(context.Background(), o)
	mustT(t, err)
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:would write", "CORR-001:unchanged"}) {
		t.Errorf("dry run after export: items = %v", got)
	}
	absent(t, run.Path("export/ARCH-001.md"))
	if got := readBytes(t, run.Path(storage.ExportIndexFile)); string(got) != string(index) {
		t.Errorf("dry run changed the index:\n%s", got)
	}

	// Even with the index lost, a dry run must not recreate it.
	mustT(t, os.Remove(run.Path(storage.ExportIndexFile)))
	if _, err := Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	absent(t, run.Path(storage.ExportIndexFile))
}

func TestRunRerunIsIdempotent(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	_, err := Run(context.Background(), opts(run, now1, threeStates...))
	mustT(t, err)
	index := readBytes(t, run.Path(storage.ExportIndexFile))
	doc := readBytes(t, run.Path("export/CORR-001.md"))
	// A later clock must not bump exported_at for unchanged documents.
	res, err := Run(context.Background(), opts(run, now2, threeStates...))
	mustT(t, err)
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"ARCH-001:unchanged", "CORR-001:unchanged", "CORR-002:unchanged"}) {
		t.Errorf("re-run items = %v", got)
	}
	if got := readBytes(t, run.Path(storage.ExportIndexFile)); string(got) != string(index) {
		t.Errorf("re-run changed the index:\n%s\nwas:\n%s", got, index)
	}
	if got := readBytes(t, run.Path("export/CORR-001.md")); string(got) != string(doc) {
		t.Error("re-run changed the document")
	}
	for _, e := range readIndexT(t, run).Entries {
		if !e.ExportedAt.Equal(now1) {
			t.Errorf("%s exported_at = %v, want %v", e.FindingID, e.ExportedAt, now1)
		}
	}
}

func TestRunKeepsEntriesOutsideSelection(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk))
	mustT(t, err)
	index := readBytes(t, run.Path(storage.ExportIndexFile))
	_, err = Run(context.Background(), opts(run, now2, contract.StateConfirmed))
	mustT(t, err)
	if got := readBytes(t, run.Path(storage.ExportIndexFile)); string(got) != string(index) {
		t.Errorf("a narrower export dropped or changed entries:\n%s\nwas:\n%s", got, index)
	}
}

func TestRunReplacesEntryWhenFingerprintChanges(t *testing.T) {
	requireWrites(t)
	fs := fixtureFindings()
	run := newRun(t, fs, nil, nil)
	_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
	mustT(t, err)
	oldFP := readIndexT(t, run).Entries[0].Fingerprint

	fs[1].Title = "Max ignores the final element"
	mustT(t, run.WriteJSON(storage.FindingsFile, &contract.FindingSet{Header: contract.NewHeader(contract.KindFindings, runID), Findings: fs}))
	res, err := Run(context.Background(), opts(run, now2, contract.StateConfirmed))
	mustT(t, err)
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"CORR-001:wrote"}) {
		t.Errorf("items = %v", got)
	}
	x := readIndexT(t, run)
	if len(x.Entries) != 1 {
		t.Fatalf("entries = %+v, want one replaced entry", x.Entries)
	}
	e := x.Entries[0]
	if e.Fingerprint == oldFP || e.Fingerprint != Fingerprint(fs[1]) || !e.ExportedAt.Equal(now2) {
		t.Errorf("entry = %+v, want fingerprint %s at %v (was %s)", e, Fingerprint(fs[1]), now2, oldFP)
	}
	if !strings.Contains(string(readBytes(t, run.Path("export/CORR-001.md"))), "labels: [sift, "+e.Fingerprint+"]") {
		t.Error("document label does not carry the new fingerprint")
	}
}

func TestRunLostIndexRecordsWithoutRewriting(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
	mustT(t, err)
	docPath := run.Path("export/CORR-001.md")
	doc := readBytes(t, docPath)
	old := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	mustT(t, os.Chtimes(docPath, old, old))
	if err := os.Remove(run.Path(storage.ExportIndexFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), opts(run, now2, contract.StateConfirmed))
	mustT(t, err)
	if got := itemIDs(res.Items); !slices.Equal(got, []string{"CORR-001:unchanged"}) {
		t.Errorf("items = %v, want unchanged", got)
	}
	info, err := os.Stat(docPath)
	mustT(t, err)
	if !info.ModTime().Equal(old) {
		t.Errorf("document was rewritten: mtime %v, want %v", info.ModTime(), old)
	}
	if got := readBytes(t, docPath); string(got) != string(doc) {
		t.Error("document bytes changed")
	}
	x := readIndexT(t, run)
	if len(x.Entries) != 1 {
		t.Fatalf("entries = %+v", x.Entries)
	}
	if e := x.Entries[0]; e.FindingID != "CORR-001" || e.File != "export/CORR-001.md" || e.Fingerprint != res.Items[0].Fingerprint || !e.ExportedAt.Equal(now2) {
		t.Errorf("recovered entry = %+v", e)
	}
}

func TestRunExportedAtIsUTC(t *testing.T) {
	requireWrites(t)
	run := fixtureRun(t)
	zone := time.FixedZone("UTC+5", 5*3600)
	local := time.Date(2026, 11, 1, 17, 0, 0, 0, zone)
	_, err := Run(context.Background(), opts(run, local, contract.StateConfirmed))
	mustT(t, err)
	raw := string(readBytes(t, run.Path(storage.ExportIndexFile)))
	if !strings.Contains(raw, `"exported_at": "2026-11-01T12:00:00Z"`) {
		t.Errorf("exported_at should be stored in UTC:\n%s", raw)
	}
}

// ---------------------------------------------------------------------------
// Runs and indexes that are not ours

func TestRunRefusesVerifyRun(t *testing.T) {
	fs := fixtureFindings()[1:2] // CORR-001, confirmed
	run := newRun(t, fs, nil, &contract.VerifyTarget{
		Run: "20261001T000000Z-dddddd", SourceRevision: "rev1", SnapshotDigest: "digest",
		Findings: []string{"CORR-001"}, FindingsSHA256: "sha",
	})
	_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed))
	if err == nil || !strings.Contains(err.Error(), "is a verify run (of 20261001T000000Z-dddddd)") {
		t.Fatalf("err = %v, want a verify-run refusal", err)
	}
	absent(t, run.Path(storage.ExportDir))
}

func TestRunRefusesForeignIndex(t *testing.T) {
	run := fixtureRun(t)
	foreign := &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, "20200101T000000Z-abcdef"), Entries: []contract.ExportEntry{}}
	mustT(t, run.WriteJSON(storage.ExportIndexFile, foreign))
	index := readBytes(t, run.Path(storage.ExportIndexFile))
	_, err := Run(context.Background(), writeOrPreview(opts(run, now1, contract.StateConfirmed)))
	if err == nil || !strings.Contains(err.Error(), "belongs to run 20200101T000000Z-abcdef") {
		t.Fatalf("err = %v, want a foreign-index refusal", err)
	}
	absent(t, run.Path("export/CORR-001.md"))
	if got := readBytes(t, run.Path(storage.ExportIndexFile)); string(got) != string(index) {
		t.Error("foreign index was rewritten")
	}
}

// ---------------------------------------------------------------------------
// Document content

func TestRunAdjustedSeverityDrivesPriority(t *testing.T) {
	requireWrites(t)
	fs := fixtureFindings() // every fixture finding is raw high severity
	raise := testutil.Decisions["CORR-001"]
	raise.AdjustedSeverity = contract.SeverityCritical
	lower := testutil.Decisions["ARCH-001"]
	lower.AdjustedSeverity = contract.SeverityLow
	decs := []contract.DecisionRecord{
		{FindingID: "CORR-001", Validator: "pruv", ValidatorVersion: "3", Decision: &raise, FinalState: contract.StateConfirmed, GateReason: "passed"},
		{FindingID: "ARCH-001", Validator: "pruv", ValidatorVersion: "3", Decision: &lower, FinalState: contract.StateSupportedRisk, GateReason: "passed"},
	}
	run := newRun(t, fs, decs, nil)
	_, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk))
	mustT(t, err)
	cases := map[string][2]string{
		"export/CORR-001.md": {"priority: Highest\n", "**Confirmed defect** · critical severity ·"},
		"export/ARCH-001.md": {"priority: Low\n", "**Supported risk** · low severity ·"},
	}
	for rel, want := range cases {
		doc := string(readBytes(t, run.Path(rel)))
		for _, w := range want {
			if !strings.Contains(doc, w) {
				t.Errorf("%s should contain %q (validator-adjusted severity):\n%s", rel, w, doc)
			}
		}
		if strings.Contains(doc, "priority: High\n") || strings.Contains(doc, "· high severity ·") {
			t.Errorf("%s uses the raw severity:\n%s", rel, doc)
		}
	}
}

func TestDocumentTitleCannotInjectFrontMatter(t *testing.T) {
	f := fpFinding()
	f.Title = "Evil\n---\npriority: Highest\r\n# Second title"
	f.State, f.SourceRevision, f.ReportedBy = contract.StateSupportedRisk, "rev1", "correctness"
	it := mkItem(f, contract.SeverityLow)
	doc := Document(it, report.IssueInfo{RunID: runID, Fingerprint: "sift-0123456789ab"})
	want := "---\ntype: Story\npriority: Low\nlabels: [sift, sift-0123456789ab]\n---\n# Evil --- priority: Highest # Second title\n\n"
	if !strings.HasPrefix(doc, want) {
		t.Errorf("a multi-line title must stay on the # line:\n%s", doc)
	}
}

func TestFingerprintGolden(t *testing.T) {
	// Pinned: a change to the hash input (version tag, separators, path
	// normalisation, title normalisation) must change this value, and must
	// be deliberate, because trackers dedupe issues on it. The value is
	// the first 12 hex digits of the SHA-256 of the length-prefixed input
	// documented on Fingerprint, computed independently with
	//   printf 'sift-fp-v2\n11:correctness\n26:max skips the last element\n12:stats/max.go\n14:stats/stats.go\n' | shasum -a 256
	const want = "sift-82710f920260"
	if got := Fingerprint(fpFinding()); got != want {
		t.Errorf("Fingerprint(fpFinding()) = %s, want %s", got, want)
	}
}
