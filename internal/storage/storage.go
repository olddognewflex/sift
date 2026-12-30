// Package storage persists audit runs on the local filesystem.
//
// Each run lives in its own directory under the runs root. Every write is
// atomic (temp file + rename), so a run interrupted at any point leaves only
// complete artifacts behind.
package storage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
)

// Well-known run-relative paths.
const (
	ManifestFile    = "manifest.json"
	SourceDir       = "source"
	SourceDiffFile  = "source.diff"
	DiscoveryFile   = "artifacts/discovery.json"
	ReviewPlanFile  = "artifacts/review-plan.json"
	CandidatesFile  = "artifacts/candidates.json"
	DecisionsFile   = "artifacts/decisions.json"
	FindingsFile    = "artifacts/findings.json"
	ReportDir       = "report"
	ReportMetaFile  = "report/report.json"
	AgentsDir       = "agents"
	ExecutionsDir   = "executions"
	ReviewFilePattn = "artifacts/review-%s.json"

	// InstructionInventoryFile lists the snapshot's agent-facing files
	// (contract.InstructionInventory).
	InstructionInventoryFile = "artifacts/instruction-inventory.json"

	// VerificationFile holds a verify run's outcomes (ADR 0006).
	VerificationFile = "artifacts/verification.json"

	// ExportDir holds the documents `sift export` writes, and
	// ExportIndexFile records them (contract.ExportIndex).
	ExportDir       = "export"
	ExportIndexFile = "export/index.json"

	// AblationSpecFile is an ablation run's frozen spec (ADR 0009): the
	// user's bytes, hashed in the manifest's ablation section.
	AblationSpecFile = "ablation/spec.yaml"
)

// ErrNoRuns is returned by Latest when the runs directory has no runs.
var ErrNoRuns = errors.New("no audit runs found")

// Store is a runs root directory.
type Store struct{ Root string }

// Run is one audit run directory.
type Run struct {
	ID  string
	Dir string
}

// NewRunID returns a sortable, unique run ID such as 20261027T153012Z-a1b2c3.
func NewRunID(now time.Time) (string, error) {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return now.UTC().Format("20060102T150405Z") + "-" + hex.EncodeToString(b), nil
}

// Create makes a new run directory. It fails if the run already exists.
func (s Store) Create(id string) (*Run, error) {
	if !contract.ValidRunID(id) {
		return nil, fmt.Errorf("invalid run id %q", id)
	}
	if err := os.MkdirAll(s.Root, 0o755); err != nil {
		return nil, fmt.Errorf("create runs directory: %w", err)
	}
	dir := filepath.Join(s.Root, id)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create run directory: %w", err)
	}
	return &Run{ID: id, Dir: dir}, nil
}

// Open returns an existing run.
func (s Store) Open(id string) (*Run, error) {
	if !contract.ValidRunID(id) {
		return nil, fmt.Errorf("invalid run id %q", id)
	}
	dir := filepath.Join(s.Root, id)
	if _, err := os.Stat(filepath.Join(dir, ManifestFile)); err != nil {
		return nil, fmt.Errorf("run %s not found in %s", id, s.Root)
	}
	return &Run{ID: id, Dir: dir}, nil
}

// List returns run IDs in chronological order.
func (s Store) List() ([]string, error) {
	entries, err := os.ReadDir(s.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() && contract.ValidRunID(e.Name()) {
			if _, err := os.Stat(filepath.Join(s.Root, e.Name(), ManifestFile)); err == nil {
				ids = append(ids, e.Name())
			}
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Latest returns the most recent run.
func (s Store) Latest() (*Run, error) {
	ids, err := s.List()
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("%w in %s", ErrNoRuns, s.Root)
	}
	return s.Open(ids[len(ids)-1])
}

// LatestAudit returns the most recent audit run, skipping verify runs
// (ADR 0006), ablation runs (ADR 0009) and runs whose manifest cannot be
// read.
func (s Store) LatestAudit() (*Run, error) {
	ids, err := s.List()
	if err != nil {
		return nil, err
	}
	for _, id := range slices.Backward(ids) {
		run := &Run{ID: id, Dir: filepath.Join(s.Root, id)}
		if m, err := run.Manifest(); err == nil && m.Verifies == nil && m.Ablation == nil {
			return run, nil
		}
	}
	return nil, fmt.Errorf("%w in %s", ErrNoRuns, s.Root)
}

// VerifiersOf returns, in chronological order, the IDs of the verify runs
// that re-check run id. The link is stored only in each verify run's
// manifest, so this scans them; unreadable manifests are skipped.
func (s Store) VerifiersOf(id string) ([]string, error) {
	ids, err := s.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, vid := range ids {
		run := &Run{ID: vid, Dir: filepath.Join(s.Root, vid)}
		if m, err := run.Manifest(); err == nil && m.Verifies != nil && m.Verifies.Run == id {
			out = append(out, vid)
		}
	}
	return out, nil
}

// CheckOutside refuses a runs directory inside the repository at
// repoRoot, so a run never writes to the repository it reads, and then
// creates the runs directory if needed. The runs directory is resolved
// physically, component by component, so a ".." after a symlink means
// what the filesystem means by it; a root where that differs from its
// cleaned path is refused. A missing runs directory is checked
// through its nearest existing ancestor before anything is created, and
// the resolved path, not the configured one, is what gets created.
// Containment is by filesystem identity, not by path string, so case
// folding and other aliases of the repository are seen through.
func (s Store) CheckOutside(repoRoot string) error {
	repo, err := os.Stat(repoRoot)
	if err != nil {
		return err
	}
	prospective, err := resolvePhysical(s.Root)
	if err != nil {
		return err
	}
	// Runs are created under filepath.Join(s.Root, id), which cleans ".."
	// by text. A root where that text and the filesystem disagree (a ".."
	// after a symlink) would be checked as one directory and written to
	// as another, so it is refused.
	if cleaned, err := resolvePhysical(filepath.Clean(s.Root)); err != nil {
		return err
	} else if cleaned != prospective {
		return fmt.Errorf("runs directory %s has \"..\" after a symlink, so it names a different directory than its cleaned path %s; set storage.runs_dir to a path without it", s.Root, filepath.Clean(s.Root))
	}
	if err := s.refuseInside(repo, prospective, repoRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(prospective, 0o755); err != nil {
		return fmt.Errorf("create runs directory: %w", err)
	}
	runs, err := resolvePhysical(s.Root)
	if err != nil {
		return err
	}
	return s.refuseInside(repo, runs, repoRoot)
}

// refuseInside refuses runs, a physical absolute path, when it or any
// existing ancestor is the repository directory.
func (s Store) refuseInside(repo os.FileInfo, runs, repoRoot string) error {
	for p := runs; ; p = filepath.Dir(p) {
		if fi, err := os.Stat(p); err == nil && os.SameFile(fi, repo) {
			return fmt.Errorf("runs directory %s is inside the audited repository %s; set storage.runs_dir elsewhere so the run does not write to the repository", s.Root, repoRoot)
		}
		if filepath.Dir(p) == p {
			return nil
		}
	}
}

// resolvePhysical returns the absolute path dir names on the filesystem,
// with every symlink resolved. Unlike filepath.Abs it never cleans ".."
// lexically: each component is applied to the already resolved prefix,
// so "link/.." is the parent of the link's target. A component that does
// not exist yet is not a symlink, so it is kept as it is.
func resolvePhysical(dir string) (string, error) {
	resolved := string(filepath.Separator)
	if vol := filepath.VolumeName(dir); vol != "" {
		resolved = vol + string(filepath.Separator)
		dir = dir[len(vol):]
	} else if !filepath.IsAbs(dir) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		if resolved, err = filepath.EvalSymlinks(wd); err != nil {
			return "", err
		}
	}
	for _, c := range strings.Split(filepath.ToSlash(dir), "/") {
		switch c {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, c)
		r, err := filepath.EvalSymlinks(next)
		switch {
		case err == nil:
			resolved = r
		case errors.Is(err, fs.ErrNotExist):
			// A dangling symlink is not a missing directory: creating
			// through it would write wherever it points.
			if _, lerr := os.Lstat(next); lerr == nil {
				return "", err
			}
			resolved = next
		default:
			return "", err
		}
	}
	return resolved, nil
}

// Resolve opens id, or the latest run when id is empty.
func (s Store) Resolve(id string) (*Run, error) {
	if id == "" {
		return s.Latest()
	}
	return s.Open(id)
}

// Path returns the absolute path of a run-relative path.
func (r *Run) Path(rel string) string { return filepath.Join(r.Dir, filepath.FromSlash(rel)) }

// WriteFile atomically writes data to a run-relative path.
func (r *Run) WriteFile(rel string, data []byte) error {
	return WriteAtomic(r.Path(rel), data)
}

// WriteJSON validates v and atomically writes it as indented JSON.
func (r *Run) WriteJSON(rel string, v contract.Validator) error {
	data, err := EncodeJSON(rel, v)
	if err != nil {
		return err
	}
	return r.WriteFile(rel, data)
}

// EncodeJSON validates v and encodes it as WriteJSON writes it: indented,
// with a final newline. rel names the artifact in errors.
func EncodeJSON(rel string, v contract.Validator) ([]byte, error) {
	if err := v.Validate(); err != nil {
		return nil, fmt.Errorf("refusing to write invalid %s: %w", rel, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", rel, err)
	}
	return append(data, '\n'), nil
}

// ReadJSON strictly decodes and validates a run-relative artifact.
func (r *Run) ReadJSON(rel string, v contract.Validator) error {
	data, err := os.ReadFile(r.Path(rel))
	return r.decodeJSON(rel, data, err, v)
}

// ReadJSONIn is ReadJSON with the file read through root, which must be
// opened on the run directory (OpenRoot).
func (r *Run) ReadJSONIn(root *os.Root, rel string, v contract.Validator) error {
	data, err := root.ReadFile(filepath.FromSlash(rel))
	return r.decodeJSON(rel, data, err, v)
}

func (r *Run) decodeJSON(rel string, data []byte, err error, v contract.Validator) error {
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("artifact %s is missing from run %s: %w", rel, r.ID, err)
		}
		return err
	}
	if err := contract.Decode(data, v); err != nil {
		return fmt.Errorf("artifact %s in run %s: %w", rel, r.ID, err)
	}
	return nil
}

// OpenRoot opens the run directory as an os.Root. Operations through it
// refuse paths, including symbolic links, that lead out of the run.
func (r *Run) OpenRoot() (*os.Root, error) {
	return os.OpenRoot(r.Dir)
}

// Exists reports whether a run-relative path exists.
func (r *Run) Exists(rel string) bool {
	_, err := os.Stat(r.Path(rel))
	return err == nil
}

// Manifest reads the run manifest.
func (r *Run) Manifest() (*contract.Manifest, error) {
	var m contract.Manifest
	if err := r.ReadJSON(ManifestFile, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// WriteAtomic writes data to path via a temporary file and rename.
func WriteAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WriteAtomicIn atomically writes data to rel, a slash-separated path
// inside root, via a temporary file in the same directory and a rename.
// Every step (creating the directory, the temporary file, the rename, and
// cleanup) goes through root, so a symbolic link that leads out of root is
// refused instead of followed. A failed write leaves no temporary file.
func WriteAtomicIn(root *os.Root, rel string, data []byte) error {
	name := filepath.FromSlash(rel)
	dir := filepath.Dir(name)
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(name)+".tmp-"+hex.EncodeToString(suffix))
	// 0600, like the temporary files WriteAtomic creates.
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	renamed := false
	defer func() {
		if !renamed {
			root.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := root.Rename(tmp, name); err != nil {
		return err
	}
	renamed = true
	return nil
}
