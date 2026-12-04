package export

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

const (
	fpA = "sift-aaaaaaaaaaaa"
	fpB = "sift-bbbbbbbbbbbb"
	fpP = "sift-999999999999"
	fpQ = "sift-888888888888"
)

// addRun creates run id in the store at root, for repository repo, with
// the given export entries (none: no index). verify makes it a verify run.
func addRun(t *testing.T, root, id, repo string, verify bool, entries ...contract.ExportEntry) *storage.Run {
	t.Helper()
	run, err := storage.Store{Root: root}.Create(id)
	mustT(t, err)
	m := &contract.Manifest{
		Header: contract.NewHeader(contract.KindManifest, id), Status: contract.RunCompleted, CreatedAt: now1,
		Repository: contract.Repository{Path: repo, Commit: "rev1", SourceRevision: "rev1", DirtyPolicy: contract.DirtyRefuse},
		Harness:    contract.HarnessInfo{Name: "fake", Version: "1"},
	}
	if verify {
		m.Verifies = &contract.VerifyTarget{Run: "20200101T000000Z-000000", SourceRevision: "rev1", SnapshotDigest: "d", Findings: []string{"CORR-001"}, FindingsSHA256: "sha"}
	}
	mustT(t, run.WriteJSON(storage.ManifestFile, m))
	if entries != nil {
		mustT(t, run.WriteJSON(storage.ExportIndexFile, &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, id), Entries: entries}))
	}
	return run
}

func tktEntry(id, fp, key string) contract.ExportEntry {
	return contract.ExportEntry{FindingID: id, Fingerprint: fp, Target: contract.ExportTkt, Key: key, Labeled: true, ExportedAt: now1}
}

func TestPriorTickets(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	const r1, r2, r3, r4, r5, self = "20261101T000001Z-000001", "20261101T000002Z-000002", "20261101T000003Z-000003",
		"20261101T000004Z-000004", "20261101T000005Z-000005", "20261101T000009Z-000009"
	// r1, the earliest, wins fpA over r2.
	pend := func(id, fp string) contract.ExportEntry {
		return contract.ExportEntry{FindingID: id, Fingerprint: fp, Target: contract.ExportTkt, Pending: true, ExportedAt: now1}
	}
	// Pending creates are reported, but a ticket beats a pending create,
	// whichever run is earlier.
	addRun(t, root, r1, "/repo", false, tktEntry("CORR-001", fpA, "OLD-1"), pend("CORR-007", fpQ), pend("CORR-008", fpP))
	unlabeled := tktEntry("CORR-002", fpA, "NEW-1")
	unlabeled.Labeled = false
	other := tktEntry("CORR-003", fpB, "REUSED-1")
	other.SourceRun, other.Labeled = "20200101T000000Z-aaaaaa", false
	addRun(t, root, r2, "/repo/", false, unlabeled, other, pend("CORR-005", fpA), tktEntry("CORR-008", fpP, "LATER-1"))
	// Different repository, a verify run, a markdown entry: all ignored.
	addRun(t, root, r3, "/elsewhere", false, tktEntry("CORR-009", "sift-cccccccccccc", "X-1"))
	addRun(t, root, r4, "/repo", true, tktEntry("CORR-009", "sift-dddddddddddd", "X-2"))
	addRun(t, root, r5, "/repo", false, contract.ExportEntry{FindingID: "CORR-009", Fingerprint: "sift-eeeeeeeeeeee", Target: contract.ExportMarkdown, File: "export/CORR-009.md", ExportedAt: now1})
	run := addRun(t, root, self, "/repo", false, tktEntry("CORR-009", "sift-ffffffffffff", "SELF-1"))
	var log strings.Builder
	got, err := priorTickets(run, "/repo", &log)
	mustT(t, err)
	want := map[string]priorTicket{
		fpA: {key: "OLD-1", origin: r1, labeled: true},
		fpB: {key: "REUSED-1", origin: "20200101T000000Z-aaaaaa"},
		fpP: {key: "LATER-1", origin: r2, labeled: true},
		fpQ: {origin: r1, pending: true},
	}
	if len(got) != len(want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for fp, w := range want {
		if got[fp] != w {
			t.Errorf("%s: got %+v, want %+v", fp, got[fp], w)
		}
	}
	if log.Len() != 0 {
		t.Errorf("unexpected notes: %s", log.String())
	}
}

func TestPriorTicketsSkipsBadIndexes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	const r1, r2, self = "20261101T000001Z-000001", "20261101T000002Z-000002", "20261101T000009Z-000009"
	corrupt := addRun(t, root, r1, "/repo", false)
	mustT(t, corrupt.WriteFile(storage.ExportIndexFile, []byte(`{"kind":`)))
	run := addRun(t, root, self, "/repo", false)
	if runtime.GOOS != "windows" {
		// An index that is a symbolic link out of its run is refused, even
		// though it is a valid index.
		linked := addRun(t, root, r2, "/repo", false)
		outside := filepath.Join(t.TempDir(), "index.json")
		data, err := storage.EncodeJSON(storage.ExportIndexFile, &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, r2), Entries: []contract.ExportEntry{tktEntry("CORR-001", fpA, "LINK-1")}})
		mustT(t, err)
		mustT(t, os.WriteFile(outside, data, 0o644))
		mustT(t, os.MkdirAll(linked.Path(storage.ExportDir), 0o755))
		mustT(t, os.Symlink(outside, linked.Path(storage.ExportIndexFile)))
	}
	var log strings.Builder
	got, err := priorTickets(run, "/repo", &log)
	mustT(t, err)
	if len(got) != 0 {
		t.Errorf("got %+v, want nothing", got)
	}
	if !strings.Contains(log.String(), "sift: ignoring run "+r1+"'s export index") {
		t.Errorf("corrupt index should be noted: %q", log.String())
	}
	if runtime.GOOS != "windows" && !strings.Contains(log.String(), "sift: ignoring run "+r2+"'s export index") {
		t.Errorf("symlinked index should be noted: %q", log.String())
	}
}
