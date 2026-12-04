// QA Author — adversarial tests
// Break-It dimensions covered: encoding & input (path traversal and
// case-colliding finding IDs), partial failure (interrupt and read error
// partway through), idempotency (summary counts on re-runs, lost index),
// error propagation (exit codes, messages naming the ID).
package cli

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/storage"
)

// editFindings rewrites the run's final findings, the file export reads
// states from.
func editFindings(t *testing.T, run *storage.Run, edit func(fs []contract.Finding)) {
	t.Helper()
	var set contract.FindingSet
	if err := run.ReadJSON(storage.FindingsFile, &set); err != nil {
		t.Fatal(err)
	}
	edit(set.Findings)
	if err := run.WriteJSON(storage.FindingsFile, &set); err != nil {
		t.Fatal(err)
	}
}

func findingByID(t *testing.T, fs []contract.Finding, id string) *contract.Finding {
	t.Helper()
	for i := range fs {
		if fs[i].ID == id {
			return &fs[i]
		}
	}
	t.Fatalf("no finding %s", id)
	return nil
}

// dirTree records every path under root with its size and mtime.
func dirTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[rel] = strconv.FormatInt(info.Size(), 10) + " " + info.ModTime().String()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for p, v := range after {
		if before[p] != v {
			t.Errorf("export touched %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("export removed %s", p)
		}
	}
}

func TestExportRefusesUnsafeFindingID(t *testing.T) {
	for _, id := range []string{"../../../pwn", "a/b", ".hidden", "-", "x/../../index"} {
		t.Run(strconv.Quote(id), func(t *testing.T) {
			e := newCLI(t)
			run := e.audited()
			// CORR-002 becomes a confirmed finding with a crafted ID.
			editFindings(t, run, func(fs []contract.Finding) {
				f := findingByID(t, fs, "CORR-002")
				f.ID, f.State = id, contract.StateConfirmed
			})
			root := filepath.Dir(e.cfgPath) // holds the runs directory
			before := dirTree(t, root)
			for _, args := range [][]string{{"export", "--dry-run"}, {"export"}} {
				code, out, errs := e.sift(args...)
				if code != ExitError {
					t.Fatalf("%v: exit %d, want %d\n%s\n%s", args, code, ExitError, out, errs)
				}
				if !strings.Contains(errs, "finding ID "+strconv.Quote(id)) || !strings.Contains(errs, "nothing was exported") {
					t.Errorf("%v: error should name the ID %q:\n%s", args, id, errs)
				}
				if strings.Contains(out, "wrote") || strings.Contains(out, "would write") {
					t.Errorf("%v: refused export printed rows:\n%s", args, out)
				}
				if _, err := os.Stat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
					t.Errorf("%v: export/ was created: %v", args, err)
				}
				assertSameTree(t, before, dirTree(t, root))
			}
		})
	}
}

func TestExportRefusesCaseCollidingIDs(t *testing.T) {
	e := newCLI(t)
	e.setExportTarget("markdown") // only Markdown names files after IDs
	run := e.audited()
	editFindings(t, run, func(fs []contract.Finding) {
		f := findingByID(t, fs, "CORR-002")
		f.ID, f.State = "corr-001", contract.StateConfirmed
	})
	root := filepath.Dir(e.cfgPath)
	before := dirTree(t, root)
	for _, args := range [][]string{{"export", "--dry-run"}, {"export"}} {
		code, out, errs := e.sift(args...)
		if code != ExitError || !strings.Contains(errs, `finding IDs "CORR-001" and "corr-001"`) || !strings.Contains(errs, "differ only in letter case") {
			t.Errorf("%v: %d\n%s\n%s", args, code, out, errs)
		}
		if _, err := os.Stat(run.Path(storage.ExportDir)); !os.IsNotExist(err) {
			t.Errorf("%v: export/ was created: %v", args, err)
		}
		assertSameTree(t, before, dirTree(t, root))
	}
}

// cancellingWriter cancels when stderr receives marker, standing in for a
// Ctrl-C between two documents.
type cancellingWriter struct {
	bytes.Buffer
	marker string
	cancel context.CancelFunc
}

func (w *cancellingWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.marker) {
		w.cancel()
	}
	return w.Buffer.Write(p)
}

func TestExportInterruptedReportsWrittenRows(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	// A stale ARCH-001.md (first in ID order) makes export note that it is
	// overwriting it; the interrupt lands right then.
	if err := run.WriteFile("export/ARCH-001.md", []byte("stale\n")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	errw := &cancellingWriter{marker: "export/ARCH-001.md differs", cancel: cancel}
	d := Deps{Stdout: &out, Stderr: errw, Version: "test", Stdin: strings.NewReader(""), Interactive: func() bool { return false },
		NewHarness: func(config.Config) (harness.Harness, error) { return e.h, nil }}
	code := Execute(ctx, d, []string{"--config", e.cfgPath, "export", "--state", "confirmed,supported_risk,needs_investigation"})
	stdout, stderr := out.String(), errw.String()
	if code != ExitInterrupted {
		t.Fatalf("exit %d, want %d\n%s\n%s", code, ExitInterrupted, stdout, stderr)
	}
	rows := []string{}
	for _, l := range strings.Split(stdout, "\n") {
		if strings.HasPrefix(l, "wrote") || strings.HasPrefix(l, "unchanged") {
			rows = append(rows, l)
		}
	}
	if len(rows) != 1 || !strings.Contains(rows[0], run.Path("export/ARCH-001.md")) || !strings.Contains(rows[0], "ARCH-001") {
		t.Errorf("rows = %q, want only ARCH-001 written:\n%s", rows, stdout)
	}
	wantSummary := "Exported 1 finding(s) to markdown (" + run.Path("export") + "): 1 written, 0 unchanged.\n"
	if !strings.Contains(stdout, wantSummary) {
		t.Errorf("stdout missing %q:\n%s", wantSummary, stdout)
	}
	wantErr := "sift: export interrupted; exports so far are recorded in " + run.Path(storage.ExportIndexFile) + ": context canceled"
	if !strings.Contains(stderr, wantErr) {
		t.Errorf("stderr missing %q:\n%s", wantErr, stderr)
	}
	if got := exportIndex(t, run); len(got.Entries) != 1 || got.Entries[0].FindingID != "ARCH-001" {
		t.Errorf("index entries = %+v, want only ARCH-001", got.Entries)
	}
	for _, rel := range []string{"export/CORR-001.md", "export/CORR-002.md"} {
		if _, err := os.Stat(run.Path(rel)); !os.IsNotExist(err) {
			t.Errorf("%s written after the interrupt: %v", rel, err)
		}
	}
}

func TestExportReadFailurePartway(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	if err := os.MkdirAll(run.Path("export/CORR-001.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errs := e.sift("export", "--state", "confirmed,supported_risk")
	if code != ExitError || !strings.Contains(errs, "read export/CORR-001.md") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	x := exportIndex(t, run) // validated on read
	if len(x.Entries) != 1 || x.Entries[0].FindingID != "ARCH-001" {
		t.Errorf("index entries = %+v, want ARCH-001 only", x.Entries)
	}
	if _, err := os.Stat(run.Path("export/ARCH-001.md")); err != nil {
		t.Errorf("ARCH-001.md: %v", err)
	}
}

func TestExportSharedFingerprintNote(t *testing.T) {
	e := newCLI(t)
	run := e.audited()
	if _, _, errs := e.sift("export", "--dry-run", "--state", "confirmed,needs_investigation"); strings.Contains(errs, "share fingerprint") {
		t.Fatalf("distinct findings reported as sharing a fingerprint:\n%s", errs)
	}
	requireWrites(t)
	// Same category, title and path as CORR-001; only the line differs.
	editFindings(t, run, func(fs []contract.Finding) {
		findingByID(t, fs, "CORR-002").Title = "Max skips the last element"
	})
	code, out, errs := e.sift("export", "--state", "confirmed,needs_investigation")
	if code != ExitOK {
		t.Fatalf("exit %d\n%s\n%s", code, out, errs)
	}
	fps := fingerprintRE.FindAllString(out, -1)
	if len(fps) != 2 || fps[0] != fps[1] {
		t.Fatalf("both rows should carry one fingerprint: %v\n%s", fps, out)
	}
	want := "sift: CORR-001 and CORR-002 share fingerprint " + fps[0] + "; trackers will treat them as one issue\n"
	if strings.Count(errs, "share fingerprint") != 1 || !strings.Contains(errs, want) {
		t.Errorf("stderr should hold exactly %q:\n%s", want, errs)
	}
	if !strings.Contains(out, "2 written, 0 unchanged.") {
		t.Errorf("both documents should still be written:\n%s", out)
	}
}

func TestExportSummaryCounts(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	dir := run.Path("export")
	steps := []struct {
		name string
		prep func()
		args []string
		want string
	}{
		{"dry run, nothing exported", nil, []string{"export", "--dry-run", "--state", "confirmed,supported_risk"},
			"Dry run: would export 2 finding(s) to markdown (" + dir + "): 2 would be written, 0 unchanged. Nothing was written.\n"},
		{"first export", nil, []string{"export", "--state", "confirmed,supported_risk"},
			"Exported 2 finding(s) to markdown (" + dir + "): 2 written, 0 unchanged.\n"},
		{"re-run", nil, []string{"export", "--state", "confirmed,supported_risk"},
			"Exported 2 finding(s) to markdown (" + dir + "): 0 written, 2 unchanged.\n"},
		{"dry run, all exported", nil, []string{"export", "--dry-run", "--state", "confirmed,supported_risk"},
			"Dry run: would export 2 finding(s) to markdown (" + dir + "): 0 would be written, 2 unchanged. Nothing was written.\n"},
		{"dry run, one edited", func() {
			if err := os.WriteFile(run.Path("export/ARCH-001.md"), []byte("edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, []string{"export", "--dry-run", "--state", "confirmed,supported_risk"},
			"Dry run: would export 2 finding(s) to markdown (" + dir + "): 1 would be written, 1 unchanged. Nothing was written.\n"},
		{"one edited", nil, []string{"export", "--state", "confirmed,supported_risk"},
			"Exported 2 finding(s) to markdown (" + dir + "): 1 written, 1 unchanged.\n"},
	}
	for _, s := range steps {
		if s.prep != nil {
			s.prep()
		}
		code, out, errs := e.sift(s.args...)
		if code != ExitOK {
			t.Fatalf("%s: exit %d\n%s\n%s", s.name, code, out, errs)
		}
		if !strings.HasSuffix(out, s.want) {
			t.Errorf("%s: output should end with %q:\n%s", s.name, s.want, out)
		}
	}
}

func TestExportLostIndexRecordsWithoutRewriting(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	if code, out, errs := e.sift("export"); code != ExitOK {
		t.Fatalf("export: %d\n%s\n%s", code, out, errs)
	}
	doc := readFile(t, run.Path("export/CORR-001.md"))
	if err := os.Remove(run.Path(storage.ExportIndexFile)); err != nil {
		t.Fatal(err)
	}
	code, out, errs := e.sift("export")
	if code != ExitOK || !strings.Contains(out, "0 written, 1 unchanged.") || strings.Contains(errs, "overwriting") {
		t.Fatalf("re-export after a lost index: %d\n%s\n%s", code, out, errs)
	}
	if !slices.ContainsFunc(strings.Split(out, "\n"), func(l string) bool { return strings.HasPrefix(l, "unchanged") && strings.Contains(l, "CORR-001") }) {
		t.Errorf("CORR-001 should be reported unchanged:\n%s", out)
	}
	if got := readFile(t, run.Path("export/CORR-001.md")); got != doc {
		t.Error("document changed")
	}
	x := exportIndex(t, run)
	if len(x.Entries) != 1 || x.Entries[0].FindingID != "CORR-001" || x.Entries[0].File != "export/CORR-001.md" {
		t.Errorf("index entries = %+v", x.Entries)
	}
}

// An export cancelled before its first document writes no index, so the
// interrupt message must not point at one.
func TestExportCancelledBeforeFirstDocumentClaimsNoIndex(t *testing.T) {
	requireWrites(t)
	e := newCLI(t)
	run := e.audited()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, out, errs := e.siftCtx(ctx, "export")
	if code != ExitInterrupted {
		t.Errorf("exit %d, want %d\n%s\n%s", code, ExitInterrupted, out, errs)
	}
	if strings.Contains(out+errs, "recorded in") {
		t.Errorf("nothing was written, but the output claims an index records it:\nstdout: %s\nstderr: %s", out, errs)
	}
	if _, err := os.Stat(run.Path(storage.ExportIndexFile)); !os.IsNotExist(err) {
		t.Errorf("%s should not exist: %v", storage.ExportIndexFile, err)
	}
}
