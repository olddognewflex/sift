package source

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/testutil"
)

// ExportRevision exports an arbitrary earlier commit, read-only and
// without history, whatever HEAD and the working tree hold.
func TestExportRevision(t *testing.T) {
	repo := testutil.GitRepo(t, map[string]string{"AGENTS.md": "old\n", "a.go": "package a\n"})
	first := strings.TrimSpace(testutil.Git(t, repo, "rev-parse", "HEAD"))
	testutil.WriteFiles(t, repo, map[string]string{"AGENTS.md": "new\n", "b.go": "package b\n"})
	testutil.Git(t, repo, "add", "-A")
	testutil.Git(t, repo, "commit", "-qm", "second")
	testutil.WriteFiles(t, repo, map[string]string{"AGENTS.md": "dirty\n"})

	dest := filepath.Join(t.TempDir(), "src")
	snap, err := ExportRevision(ctx, repo, first, dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dest, "AGENTS.md")); got != "old\n" || snap.Files != 2 {
		t.Errorf("AGENTS.md = %q, files = %d; want the first commit's 2 files", got, snap.Files)
	}
	if _, err := os.Stat(filepath.Join(dest, "b.go")); err == nil {
		t.Error("exported a file from a later commit")
	}
	if _, err := os.Stat(filepath.Join(dest, ".git")); err == nil {
		t.Error("exported .git")
	}
	if fi, err := os.Stat(filepath.Join(dest, "a.go")); err != nil || fi.Mode().Perm()&0o222 != 0 {
		t.Errorf("export is writable: %v", err)
	}
	if _, err := ExportRevision(ctx, repo, "--all", filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("option-like revision accepted")
	}
	tree := strings.TrimSpace(testutil.Git(t, repo, "rev-parse", first+"^{tree}"))
	if _, err := ExportRevision(ctx, repo, tree, filepath.Join(t.TempDir(), "x")); err == nil {
		t.Error("a tree was exported as a revision")
	}
}
