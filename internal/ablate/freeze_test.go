package ablate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/source"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

var clock = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

// fakeCommit is the base revision in the spec fixtures; fixture replaces
// it with the fixture repository's commit.
const fakeCommit = "0123456789abcdef0123456789abcdef01234567"

// instructionFiles is a repository with every inventory kind, so that A,
// B and C keep different files.
var instructionFiles = map[string]string{
	"go.mod":                        "module example.com/x\n",
	"AGENTS.md":                     "# Agents\n",
	"internal/AGENTS.md":            "# Internal\n",
	".claude/skills/fix/SKILL.md":   "# Fix\n",
	".cursor/rules/style.md":        "# Style\n",
	"docs/design/architecture.md":   "# Architecture\n",
	"internal/x.go":                 "package x\n",
	"docs/notes/meeting-minutes.md": "# Minutes\n",
}

// fixture writes spec, with fakeCommit replaced by the commit of a new
// repository holding files, and returns Options for it (on macOS, so
// probes are allowed).
func fixture(t *testing.T, spec string, files map[string]string) (Options, string) {
	t.Helper()
	repo := testutil.GitRepo(t, files)
	st, err := source.Inspect(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "spec.yaml")
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(spec, fakeCommit, st.Commit)), 0o644); err != nil {
		t.Fatal(err)
	}
	return Options{
		SpecPath: path, RepoPath: repo, Config: config.Default(),
		Store: storage.Store{Root: filepath.Join(dir, "runs")}, AllowExec: true,
		SiftVersion: "test", Now: func() time.Time { return clock }, GOOS: "darwin",
	}, st.Commit
}

// start runs Start on spec in a fixture repository; path is the spec file.
func start(t *testing.T, spec string, allowExec bool) (res *Result, path string, err error) {
	t.Helper()
	opts, _ := fixture(t, spec, instructionFiles)
	opts.AllowExec = allowExec
	res, err = Start(context.Background(), opts)
	return res, opts.SpecPath, err
}

func TestStartFreezesBeforeAnythingRuns(t *testing.T) {
	res, path, err := start(t, validSpec, true)
	if err != nil {
		t.Fatal(err)
	}
	m, err := res.Run.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	a := m.Ablation
	if a == nil || a.SpecPath != storage.AblationSpecFile || len(a.SpecSHA256) != 64 || !a.FrozenAt.Equal(clock) {
		t.Fatalf("ablation section = %+v", a)
	}
	// Over the default $15 budget with the caps in the high end; with no
	// Preflight the run proceeds unchecked.
	if m.Cost == nil || m.Cost.Estimate.Kind != "ablation" || m.Cost.Approval != contract.ApprovalUnchecked {
		t.Errorf("cost = %+v", m.Cost)
	}
	want, _ := os.ReadFile(path)
	got, err := os.ReadFile(res.Run.Path(a.SpecPath))
	if err != nil || string(got) != string(want) {
		t.Fatalf("frozen copy differs from the user's bytes: %v\n%s", err, got)
	}
	if fi, err := os.Stat(res.Run.Path(a.SpecPath)); err != nil || fi.Mode().Perm()&0o277 != 0 {
		t.Errorf("frozen copy is writable or not owner-only: %v %v", fi.Mode(), err)
	}
	if m.Status != contract.RunCompleted || len(m.Tasks) != 1 || m.Tasks[0].ID != "freeze" {
		t.Errorf("manifest status %s, tasks %+v", m.Status, m.Tasks)
	}
}

// The acceptance test: editing the original after the freeze changes
// nothing a later stage reads.
func TestFrozenSpecSurvivesEditsToTheOriginal(t *testing.T) {
	res, path, err := start(t, validSpec, true)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(validSpec, "model: claude-sonnet-5-5", "model: claude-opus-5-5", 1)
	if edited == validSpec {
		t.Fatal("the edit changed nothing; fix the fixture")
	}
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	spec, err := LoadFrozen(res.Run)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Judge.Model != "claude-sonnet-5-5" {
		t.Errorf("LoadFrozen read the edited original: judge %s", spec.Judge.Model)
	}
}

func TestLoadFrozenRefusesTampering(t *testing.T) {
	tests := []struct {
		name   string
		tamper func(t *testing.T, run *storage.Run)
		want   string
	}{
		{"edited copy", func(t *testing.T, run *storage.Run) {
			p := run.Path(storage.AblationSpecFile)
			os.Chmod(p, 0o644)
			data, _ := os.ReadFile(p)
			// Still a valid spec: only the hash can catch it.
			if err := os.WriteFile(p, append(data, "replicates: 10\n"...), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "refusing a modified spec"},
		{"malformed recorded hash", func(t *testing.T, run *storage.Run) {
			data, _ := os.ReadFile(run.Path(storage.ManifestFile))
			m, _ := run.Manifest()
			bad := strings.Replace(string(data), m.Ablation.SpecSHA256, "not-a-hash", 1)
			if err := os.WriteFile(run.Path(storage.ManifestFile), []byte(bad), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "ablation.spec_sha256"},
		{"removed copy", func(t *testing.T, run *storage.Run) {
			if err := os.Remove(run.Path(storage.AblationSpecFile)); err != nil {
				t.Fatal(err)
			}
		}, "read frozen spec"},
		{"manifest points elsewhere", func(t *testing.T, run *storage.Run) {
			m, _ := run.Manifest()
			m.Ablation.SpecPath = "spec.yaml"
			if err := run.WriteJSON(storage.ManifestFile, m); err != nil {
				t.Fatal(err)
			}
		}, "frozen spec path"},
		{"symlink out of the run", func(t *testing.T, run *storage.Run) {
			outside := filepath.Join(t.TempDir(), "spec.yaml")
			os.WriteFile(outside, []byte(validSpec), 0o644)
			p := run.Path(storage.AblationSpecFile)
			os.Remove(p)
			if err := os.Symlink(outside, p); err != nil {
				t.Fatal(err)
			}
		}, "read frozen spec"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, _, err := start(t, validSpec, true)
			if err != nil {
				t.Fatal(err)
			}
			tt.tamper(t, res.Run)
			if _, err := LoadFrozen(res.Run); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("LoadFrozen error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestFreezeNeverReplacesAFrozenSpec(t *testing.T) {
	res, _, err := start(t, validSpec, true)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Replace(validSpec, "claude-sonnet-5-5", "claude-opus-5-5", 1)
	if _, _, err := Freeze(res.Run, []byte(other), clock); err == nil || !strings.Contains(err.Error(), "already has a frozen") {
		t.Fatalf("second Freeze: %v", err)
	}
	if spec, err := LoadFrozen(res.Run); err != nil || spec.Judge.Model != "claude-sonnet-5-5" {
		t.Fatalf("frozen spec changed: %v %v", spec.Judge.Model, err)
	}
}

func TestStartRefusalsCreateNoRun(t *testing.T) {
	for name, tt := range map[string]struct {
		spec      string
		allowExec bool
		want      string
	}{
		"probes without --allow-exec": {validSpec, false, "--allow-exec"},
		"invalid spec":                {validSpec + "bogus: 1\n", true, "field bogus not found"},
	} {
		t.Run(name, func(t *testing.T) {
			res, path, err := start(t, tt.spec, tt.allowExec)
			if err == nil || res != nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Start = %v, %v; want refusal mentioning %q", res, err, tt.want)
			}
			if ids, _ := (storage.Store{Root: filepath.Join(filepath.Dir(path), "runs")}).List(); len(ids) != 0 {
				t.Errorf("refusal left runs %v", ids)
			}
		})
	}
	t.Run("runs directory inside the repository", func(t *testing.T) {
		opts, _ := fixture(t, validSpec, instructionFiles)
		store := storage.Store{Root: filepath.Join(opts.RepoPath, "runs")}
		opts.Store = store
		_, err := Start(context.Background(), opts)
		if err == nil || !strings.Contains(err.Error(), "inside the audited repository") {
			t.Fatalf("Start = %v", err)
		}
		if ids, _ := store.List(); len(ids) != 0 {
			t.Errorf("refusal left runs %v", ids)
		}
	})
	// A judge-only spec needs no --allow-exec.
	judgeOnly := validSpec[:strings.Index(validSpec, "    probes:")]
	judgeOnly = strings.Replace(judgeOnly, "        probe: tests\n", "", 1)
	if _, _, err := start(t, judgeOnly, false); err != nil {
		t.Errorf("judge-only spec without --allow-exec: %v", err)
	}
}

// Ablation runs are never taken for the latest audit (export, verify).
func TestLatestAuditSkipsAblationRuns(t *testing.T) {
	res, _, err := start(t, validSpec, true)
	if err != nil {
		t.Fatal(err)
	}
	store := storage.Store{Root: filepath.Dir(res.Run.Dir)}
	if run, err := store.LatestAudit(); err == nil {
		t.Errorf("LatestAudit returned ablation run %s", run.ID)
	}
}

// startWith runs Start on a fixture repository, calling hook on the
// n-th call of the clock (1: before the run is created; 2: before the
// run is finalized).
func startWith(t *testing.T, ctx context.Context, hook func(call int, store storage.Store)) (*Result, storage.Store, error) {
	t.Helper()
	opts, _ := fixture(t, validSpec, instructionFiles)
	calls := 0
	opts.Now = func() time.Time { calls++; hook(calls, opts.Store); return clock }
	res, err := Start(ctx, opts)
	return res, opts.Store, err
}

func TestStartCanceledBeforeRunCreatesNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res, store, err := startWith(t, ctx, func(call int, _ storage.Store) {
		if call == 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || res != nil {
		t.Fatalf("Start = %v, %v; want context.Canceled and no result", res, err)
	}
	if ids, _ := store.List(); len(ids) != 0 {
		t.Errorf("canceled start left runs %v", ids)
	}
}

func TestStartReportsPersistedManifestWhenFinalWriteFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root POSIX user so a read-only directory refuses writes")
	}
	var runDir string
	res, store, err := startWith(t, context.Background(), func(call int, store storage.Store) {
		if call != 2 {
			return
		}
		ids, _ := store.List()
		runDir = filepath.Join(store.Root, ids[0])
		if err := os.Chmod(runDir, 0o500); err != nil {
			t.Fatal(err)
		}
	})
	if runDir != "" {
		t.Cleanup(func() { os.Chmod(runDir, 0o755) })
	}
	if err == nil || res == nil {
		t.Fatalf("Start = %v, %v; want a result and the write error", res, err)
	}
	run, oerr := store.Open(res.Run.ID)
	if oerr != nil {
		t.Fatal(oerr)
	}
	disk, merr := run.Manifest()
	if merr != nil {
		t.Fatal(merr)
	}
	if res.Manifest.Status != disk.Status || disk.Status != contract.RunRunning {
		t.Errorf("reported status %s, on disk %s; want both %s", res.Manifest.Status, disk.Status, contract.RunRunning)
	}
}
