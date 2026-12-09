package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// tktRun returns a run of a real repository directory and puts a fake tkt
// first on PATH: cfg succeeds, create runs the shell code create, edit
// succeeds. Each call's verb is appended to the returned log.
func tktRun(t *testing.T, create string) (*storage.Run, string) {
	t.Helper()
	runs, log := tktRuns(t, create, "repo")
	return runs[0], log
}

// tktRuns is tktRun for several runs in one store, sharing one fake tkt
// and log: one run per name in repos, in that order, each of a real
// repository directory. Equal names give runs of the same repository.
func tktRuns(t *testing.T, create string, repos ...string) ([]*storage.Run, string) {
	t.Helper()
	requireWrites(t)
	if runtime.GOOS == "windows" {
		t.Skip("the fake tkt is a shell script")
	}
	storeRoot := filepath.Join(t.TempDir(), "outer", "runs")
	dirs := map[string]string{}
	var runs []*storage.Run
	for i, name := range repos {
		run := newRunIn(t, storeRoot, fmt.Sprintf("20261101T1%d0000Z-cccccc", i), fixtureFindings(), nil, nil)
		if dirs[name] == "" {
			dirs[name] = t.TempDir()
		}
		m, err := run.Manifest()
		mustT(t, err)
		m.Repository.Path = dirs[name]
		mustT(t, run.WriteJSON(storage.ManifestFile, m))
		runs = append(runs, run)
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"$1\" >> '" + log + "'\ncase \"$1\" in\ncfg) echo markdown;;\ncreate) " + create + ";;\nedit) echo '{}';;\nesac\n"
	mustT(t, os.WriteFile(filepath.Join(dir, "tkt"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return runs, log
}

const createOK = `echo '{"key": "K-1"}'`

func tktOpts(run *storage.Run) Options {
	o := opts(run, now1, contract.StateConfirmed)
	o.Target = contract.ExportTkt
	return o
}

func calls(t *testing.T, log string) string {
	t.Helper()
	data, err := os.ReadFile(log)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	mustT(t, err)
	return strings.ReplaceAll(strings.TrimSpace(string(data)), "\n", " ")
}

func tktEntryOf(t *testing.T, run *storage.Run, id string) (contract.ExportEntry, bool) {
	t.Helper()
	if !run.Exists(storage.ExportIndexFile) {
		return contract.ExportEntry{}, false
	}
	return find(readIndexT(t, run).Entries, id, contract.ExportTkt)
}

func setHook(t *testing.T, p *func(), fn func()) {
	t.Helper()
	*p = fn
	t.Cleanup(func() { *p = nil })
}

// If tkt never starts, nothing was created, so the finding is not left
// pending.
func TestCreateNotStartedLeavesNothingPending(t *testing.T) {
	run, log := tktRun(t, createOK)
	lockedHook = func(*storage.Run) { os.Setenv("PATH", t.TempDir()) } // after the probe
	t.Cleanup(func() { lockedHook = nil })
	_, err := Run(context.Background(), tktOpts(run))
	if err == nil || !strings.Contains(err.Error(), "tkt create: could not start") || !strings.Contains(err.Error(), "no ticket was created") {
		t.Fatalf("err = %v", err)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); ok {
		t.Errorf("entry = %+v, want none", e)
	}
	if got := calls(t, log); got != "cfg" {
		t.Errorf("tkt calls = %q", got)
	}
}

// Ctrl-C between marking a create pending and starting it creates
// nothing and takes the mark back.
func TestCreateCancelledAfterMarker(t *testing.T) {
	run, log := tktRun(t, createOK)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setHook(t, &beforeCreate, cancel)
	if _, err := Run(ctx, tktOpts(run)); err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); ok {
		t.Errorf("entry = %+v, want none", e)
	}
	if got := calls(t, log); got != "cfg" {
		t.Errorf("tkt calls = %q, want no create", got)
	}
}

// If the mark cannot be taken back after Ctrl-C, the error says tkt never
// ran, so retrying the create is safe.
func TestCreateCancelledRestoreFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	run, log := tktRun(t, createOK)
	exportDir := run.Path(storage.ExportDir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	setHook(t, &beforeCreate, func() { cancel(); mustT(t, os.Chmod(exportDir, 0o555)) })
	t.Cleanup(func() { os.Chmod(exportDir, 0o755) })
	_, err := Run(ctx, tktOpts(run))
	if !errors.Is(err, context.Canceled) || err == context.Canceled ||
		!strings.Contains(err.Error(), "tkt create never ran for it, so `sift export --run "+run.ID+" --state confirmed --retry-pending` is safe") {
		t.Fatalf("err = %v", err)
	}
	if got := calls(t, log); got != "cfg" {
		t.Errorf("tkt calls = %q, want no create", got)
	}
}

// A ticket created but not recorded is named, with the --record command
// that records it, and the finding stays pending.
func TestCreateUnrecordedNamesKey(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	run, _ := tktRun(t, createOK)
	exportDir := run.Path(storage.ExportDir)
	setHook(t, &beforeCreate, func() { mustT(t, os.Chmod(exportDir, 0o555)) })
	t.Cleanup(func() { os.Chmod(exportDir, 0o755) })
	_, err := Run(context.Background(), tktOpts(run))
	if err == nil || !strings.Contains(err.Error(), "tkt created ticket K-1 for CORR-001, but it could not be recorded") ||
		!strings.Contains(err.Error(), "run `sift export --run "+run.ID+" --state confirmed --record CORR-001=K-1`") {
		t.Fatalf("err = %v", err)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || !e.Pending {
		t.Errorf("entry = %+v, want pending", e)
	}
}

// A timed-out create kills everything tkt started, without waiting for
// its children, and leaves the finding pending.
func TestCreateTimeoutKillsProcessGroup(t *testing.T) {
	run, _ := tktRun(t, "sleep 30 & sleep 30")
	oldT, oldW := tktTimeout, tktWaitDelay
	tktTimeout, tktWaitDelay = 300*time.Millisecond, 3*time.Second
	t.Cleanup(func() { tktTimeout, tktWaitDelay = oldT, oldW })
	start := time.Now()
	_, err := Run(context.Background(), tktOpts(run))
	if err == nil || !strings.Contains(err.Error(), "tkt create: timed out after 300ms") {
		t.Fatalf("err = %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v: tkt's children were not killed with it", d)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || !e.Pending {
		t.Errorf("entry = %+v, want pending", e)
	}
}

// A create that succeeded counts even if something it started keeps its
// output open past tktWaitDelay.
func TestCreateSucceedsDespiteLingeringChild(t *testing.T) {
	run, _ := tktRun(t, createOK+"; sleep 3 &")
	old := tktWaitDelay
	tktWaitDelay = 200 * time.Millisecond
	t.Cleanup(func() { tktWaitDelay = old })
	if _, err := Run(context.Background(), tktOpts(run)); err != nil {
		t.Fatal(err)
	}
	if e, ok := tktEntryOf(t, run, "CORR-001"); !ok || e.Key != "K-1" || !e.Labeled {
		t.Errorf("entry = %+v, want K-1", e)
	}
}
