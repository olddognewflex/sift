package storage

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
)

func TestRunIDs(t *testing.T) {
	now := time.Date(2026, 10, 27, 15, 30, 12, 0, time.UTC)
	id, err := NewRunID(now)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^20261027T153012Z-[0-9a-f]{6}$`).MatchString(id) {
		t.Fatalf("id = %q", id)
	}
	other, _ := NewRunID(now)
	if other == id {
		t.Fatal("run IDs must be unique")
	}
}

func manifest(id string) *contract.Manifest {
	return &contract.Manifest{
		Header: contract.NewHeader(contract.KindManifest, id), Status: contract.RunRunning,
		Repository: contract.Repository{Path: "/r", Commit: "c", SourceRevision: "c", DirtyPolicy: contract.DirtyRefuse},
	}
}

func TestStoreLifecycle(t *testing.T) {
	s := Store{Root: filepath.Join(t.TempDir(), "runs")}
	if _, err := s.Latest(); !errors.Is(err, ErrNoRuns) {
		t.Fatalf("empty store: %v", err)
	}
	ids := []string{"20261027T100000Z-aaaaaa", "20261027T110000Z-bbbbbb"}
	for _, id := range ids {
		r, err := s.Create(id)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.WriteJSON(ManifestFile, manifest(id)); err != nil {
			t.Fatal(err)
		}
	}
	// A directory without a manifest is not a run.
	if err := os.Mkdir(filepath.Join(s.Root, "20261027T120000Z-cccccc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ids[0]); err == nil {
		t.Fatal("creating an existing run must fail")
	}
	latest, err := s.Latest()
	if err != nil || latest.ID != ids[1] {
		t.Fatalf("latest = %v, %v", latest, err)
	}
	r, err := s.Resolve(ids[0])
	if err != nil || r.ID != ids[0] {
		t.Fatalf("resolve = %v, %v", r, err)
	}
	m, err := r.Manifest()
	if err != nil || m.RunID != ids[0] {
		t.Fatalf("manifest = %v, %v", m, err)
	}
	for _, bad := range []string{"../etc", "nope", "20261027T100000Z-zzzzzz"} {
		if _, err := s.Open(bad); err == nil {
			t.Errorf("Open(%q) should fail", bad)
		}
	}
}

func TestWriteJSONRefusesInvalid(t *testing.T) {
	s := Store{Root: t.TempDir()}
	r, _ := s.Create("20261027T100000Z-aaaaaa")
	m := manifest(r.ID)
	m.Status = "exploded"
	if err := r.WriteJSON(ManifestFile, m); err == nil {
		t.Fatal("invalid artifact was written")
	}
	if r.Exists(ManifestFile) {
		t.Fatal("file exists after refused write")
	}
}

func TestReadJSONErrors(t *testing.T) {
	s := Store{Root: t.TempDir()}
	r, _ := s.Create("20261027T100000Z-aaaaaa")
	var d contract.Discovery
	err := r.ReadJSON(DiscoveryFile, &d)
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing artifact: %v", err)
	}
	if err := r.WriteFile(DiscoveryFile, []byte(`{"kind":"discovery","schema_version":1,"run_id":"x","extra":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.ReadJSON(DiscoveryFile, &d); err == nil || !strings.Contains(err.Error(), DiscoveryFile) {
		t.Fatalf("invalid artifact: %v", err)
	}
}

func TestWriteAtomicLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a", "b.json")
	for _, content := range []string{"one", "two"} {
		if err := WriteAtomic(p, []byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := os.ReadFile(p)
	entries, _ := os.ReadDir(filepath.Dir(p))
	if string(got) != "two" || len(entries) != 1 {
		t.Fatalf("content %q, entries %v", got, entries)
	}
}

func TestCheckOutsideCreatesNothingInsideRepo(t *testing.T) {
	repo := t.TempDir()
	for _, root := range []string{
		filepath.Join(repo, "a", "b", "runs"),
		filepath.Join(repo, "a", "..", "c", "runs"),
	} {
		err := Store{Root: root}.CheckOutside(repo)
		if err == nil || !strings.Contains(err.Error(), "inside the audited repository") {
			t.Errorf("%s: err = %v", root, err)
		}
	}
	if ents, _ := os.ReadDir(repo); len(ents) != 0 {
		t.Errorf("refused check created %d entries in the repository", len(ents))
	}
	// A missing runs directory outside the repository is created.
	runs := filepath.Join(t.TempDir(), "x", "runs")
	if err := (Store{Root: runs}).CheckOutside(repo); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(runs); err != nil || !fi.IsDir() {
		t.Errorf("runs directory not created: %v", err)
	}
	// A symlinked ancestor into the repository is seen through.
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	if err := (Store{Root: filepath.Join(link, "new", "runs")}).CheckOutside(repo); err == nil {
		t.Error("runs directory under a symlink into the repository was accepted")
	}
	if ents, _ := os.ReadDir(repo); len(ents) != 0 {
		t.Errorf("symlinked check created %d entries in the repository", len(ents))
	}
}

func TestCheckOutsideResolvesDotDotAfterSymlink(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(filepath.Join(repo, "inner"), filepath.Join(outside, "link")); err != nil {
		t.Fatal(err)
	}
	// Built by concatenation: filepath.Join would clean "link/.." away.
	sep := string(filepath.Separator)
	root := outside + sep + "link" + sep + ".." + sep + "runs"
	err := Store{Root: root}.CheckOutside(repo)
	if err == nil || !strings.Contains(err.Error(), `".." after a symlink`) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repo, "runs")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused check created the runs directory in the repository: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(outside, "runs")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused check created the lexically cleaned path: %v", err)
	}
}

func TestCheckOutsideRelativeRepoRoot(t *testing.T) {
	repo := t.TempDir()
	t.Chdir(repo)
	err := Store{Root: filepath.Join(repo, "runs")}.CheckOutside(".")
	if err == nil || !strings.Contains(err.Error(), "inside the audited repository") {
		t.Fatalf("err = %v", err)
	}
	err = Store{Root: "runs"}.CheckOutside(".")
	if err == nil || !strings.Contains(err.Error(), "inside the audited repository") {
		t.Fatalf("relative runs directory: err = %v", err)
	}
	if ents, _ := os.ReadDir(repo); len(ents) != 0 {
		t.Errorf("refused check created %d entries in the repository", len(ents))
	}
}

func TestCheckOutsideSeesCaseAliases(t *testing.T) {
	parent := t.TempDir()
	repo := filepath.Join(parent, "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "REPO")
	a, aerr := os.Stat(alias)
	r, _ := os.Stat(repo)
	if aerr != nil || !os.SameFile(a, r) {
		t.Skip("filesystem is case-sensitive")
	}
	err := Store{Root: filepath.Join(alias, "runs")}.CheckOutside(repo)
	if err == nil || !strings.Contains(err.Error(), "inside the audited repository") {
		t.Fatalf("err = %v", err)
	}
	if ents, _ := os.ReadDir(repo); len(ents) != 0 {
		t.Errorf("refused check created %d entries in the repository", len(ents))
	}
}

// A root whose ".." follows a symlink out of the repository is refused
// too: runs are created under the cleaned path, which is in the repository.
func TestCheckOutsideRefusesDotDotOutOfSymlink(t *testing.T) {
	repo := t.TempDir()
	out := t.TempDir()
	if err := os.Mkdir(filepath.Join(out, "target"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "target"), filepath.Join(repo, "x")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(repo, "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	store := Store{Root: repo + sep + "x" + sep + ".." + sep + "runs"}
	if err := store.CheckOutside(repo); err == nil {
		t.Fatal("root that resolves outside but is written inside the repository was accepted")
	}
	if _, err := os.Lstat(filepath.Join(out, "runs")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("refused check created a directory: %v", err)
	}
	// A plain relative root with a leading ".." is unaffected.
	t.Chdir(repo)
	if err := (Store{Root: ".." + sep + filepath.Base(out) + sep + "runs"}).CheckOutside(repo); err != nil {
		t.Errorf("relative root with leading ..: %v", err)
	}
}
