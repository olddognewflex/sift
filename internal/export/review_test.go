package export

// Tests for the PR #39 review: writes stay inside the run, file names
// cannot collide across --state selections, fingerprint components have
// unambiguous boundaries, and a damaged index is never overwritten.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// outside returns an empty directory outside every run, holding one
// unrelated file, and a function that fails the test if anything in it
// changed: a new file, a temporary leftover, or a rewritten byte.
func outside(t *testing.T) (dir string, check func()) {
	t.Helper()
	dir = t.TempDir()
	victim := filepath.Join(dir, "CORR-001.md")
	mustT(t, os.WriteFile(victim, []byte("unrelated\n"), 0o644))
	before := tree(t, dir)
	return dir, func() {
		t.Helper()
		sameTree(t, before, tree(t, dir))
		if got := string(readBytes(t, victim)); got != "unrelated\n" {
			t.Errorf("file outside the run was rewritten: %q", got)
		}
	}
}

func TestRunRefusesSymlinkedExportDir(t *testing.T) {
	for _, dry := range []bool{false, true} {
		t.Run(map[bool]string{false: "write", true: "dry"}[dry], func(t *testing.T) {
			run := fixtureRun(t)
			ext, check := outside(t)
			mustT(t, os.Symlink(ext, run.Path(storage.ExportDir)))
			o := opts(run, now1, contract.StateConfirmed, contract.StateSupportedRisk)
			o.DryRun = dry
			res, err := Run(context.Background(), o)
			if err == nil {
				t.Errorf("export through a symlink out of the run succeeded: %v", itemIDs(res.Items))
			}
			check()
		})
	}
}

func TestRunRefusesSymlinkedDocument(t *testing.T) {
	run := fixtureRun(t)
	ext, check := outside(t)
	mustT(t, os.MkdirAll(run.Path(storage.ExportDir), 0o755))
	link := run.Path("export/CORR-001.md")
	mustT(t, os.Symlink(filepath.Join(ext, "CORR-001.md"), link))
	if _, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed)); err == nil {
		t.Error("export through a symlinked document out of the run succeeded")
	}
	check()
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink should be left as it was: %v %v", info, err)
	}
}

func TestRunRefusesSymlinkedIndex(t *testing.T) {
	run := fixtureRun(t)
	ext, check := outside(t)
	mustT(t, os.MkdirAll(run.Path(storage.ExportDir), 0o755))
	mustT(t, os.Symlink(filepath.Join(ext, "CORR-001.md"), run.Path(storage.ExportIndexFile)))
	if _, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed)); err == nil {
		t.Error("export with an index symlinked out of the run succeeded")
	}
	check()
	absent(t, run.Path("export/CORR-001.md"))
}

func TestRunRefusesCaseCollisionAcrossStates(t *testing.T) {
	fs := fixtureFindings()
	// CORR-001 is confirmed; corr-001 is a supported risk. Each --state
	// selection holds only one of them, but both name the same file on a
	// case-insensitive filesystem.
	fs[2].ID, fs[2].State = "corr-001", contract.StateSupportedRisk
	run := newRun(t, fs, nil, nil)
	root := testRoot(run)
	before := tree(t, root)
	for _, state := range []contract.ValidationState{contract.StateConfirmed, contract.StateSupportedRisk} {
		res, err := Run(context.Background(), opts(run, now1, state))
		if err == nil {
			t.Errorf("--state %s: export succeeded: %v", state, itemIDs(res.Items))
			continue
		}
		for _, want := range []string{`"CORR-001"`, `"corr-001"`, "differ only in letter case", "nothing was exported"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("--state %s: error should contain %q: %v", state, want, err)
			}
		}
	}
	absent(t, run.Path(storage.ExportDir))
	sameTree(t, before, tree(t, root))
}

func TestRunRefusesFileIndexedForAnotherFinding(t *testing.T) {
	run := fixtureRun(t)
	// The index records export/corr-001.md for a finding corr-001 that is
	// no longer in the run. Writing CORR-001's document would replace it
	// on a case-insensitive filesystem.
	x := &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, runID), Entries: []contract.ExportEntry{{
		FindingID: "corr-001", Fingerprint: "sift-0123456789ab", Target: contract.ExportMarkdown,
		File: "export/corr-001.md", ExportedAt: now1,
	}}}
	mustT(t, run.WriteJSON(storage.ExportIndexFile, x))
	mustT(t, run.WriteFile("export/corr-001.md", []byte("kept\n")))
	root := testRoot(run)
	before := tree(t, root)
	_, err := Run(context.Background(), writeOrPreview(opts(run, now2, contract.StateConfirmed)))
	if err == nil {
		t.Fatal("export over a file indexed for another finding succeeded")
	}
	for _, want := range []string{`"CORR-001"`, `"corr-001"`, "export/CORR-001.md", "nothing was exported"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should contain %q: %v", want, err)
		}
	}
	sameTree(t, before, tree(t, root))
}

func TestFingerprintPathBoundaries(t *testing.T) {
	joined, split := fpFinding(), fpFinding()
	joined.Locations = []contract.Location{{Path: "a\nb", StartLine: 1, EndLine: 1}}
	split.Locations = []contract.Location{{Path: "a", StartLine: 1, EndLine: 1}, {Path: "b", StartLine: 1, EndLine: 1}}
	if a, b := Fingerprint(joined), Fingerprint(split); a == b {
		t.Errorf("paths [a\\nb] and [a, b] share fingerprint %s", a)
	}
	// The title cannot borrow from the paths either.
	titled, pathed := fpFinding(), fpFinding()
	titled.Title, titled.Locations = "x", []contract.Location{{Path: "y", StartLine: 1, EndLine: 1}}
	pathed.Title, pathed.Locations = "x\ny", nil
	if a, b := Fingerprint(titled), Fingerprint(pathed); a == b {
		t.Errorf("title and path boundaries are ambiguous: both %s", a)
	}
}

func TestRunRefusesIndexWithoutEntries(t *testing.T) {
	damaged := map[string]string{
		"null":    `{"kind":"export_index","schema_version":1,"run_id":"` + runID + `","entries":null}`,
		"missing": `{"kind":"export_index","schema_version":1,"run_id":"` + runID + `"}`,
	}
	for name, doc := range damaged {
		t.Run(name, func(t *testing.T) {
			run := fixtureRun(t)
			mustT(t, os.MkdirAll(run.Path(storage.ExportDir), 0o755))
			mustT(t, os.WriteFile(run.Path(storage.ExportIndexFile), []byte(doc), 0o644))
			_, err := Run(context.Background(), writeOrPreview(opts(run, now1, contract.StateConfirmed)))
			if err == nil || !strings.Contains(err.Error(), "entries") {
				t.Errorf("err = %v, want a refusal naming entries", err)
			}
			if got := string(readBytes(t, run.Path(storage.ExportIndexFile))); got != doc {
				t.Errorf("damaged index was overwritten: %s", got)
			}
			absent(t, run.Path("export/CORR-001.md"))
		})
	}
	t.Run("empty array", func(t *testing.T) {
		requireWrites(t)
		run := fixtureRun(t)
		mustT(t, os.MkdirAll(run.Path(storage.ExportDir), 0o755))
		mustT(t, os.WriteFile(run.Path(storage.ExportIndexFile),
			[]byte(`{"kind":"export_index","schema_version":1,"run_id":"`+runID+`","entries":[]}`), 0o644))
		if _, err := Run(context.Background(), opts(run, now1, contract.StateConfirmed)); err != nil {
			t.Fatal(err)
		}
		if got := entryIDs(readIndexT(t, run)); len(got) != 1 || got[0] != "CORR-001" {
			t.Errorf("index entries = %v", got)
		}
	})
}
