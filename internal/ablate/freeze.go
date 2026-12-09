package ablate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// Freeze copies data, the spec bytes exactly as the user wrote them, into
// the run (storage.AblationSpecFile, read-only) and returns the manifest
// section that records their SHA-256. It parses data first and refuses an
// invalid spec, so what is frozen is exactly what was validated. It
// refuses to replace a spec already frozen in the run. The caller writes
// the section into the manifest before anything executes.
func Freeze(run *storage.Run, data []byte, now time.Time) (contract.AblationSpec, contract.AblationRun, error) {
	spec, err := ParseSpec(data)
	if err != nil {
		return contract.AblationSpec{}, contract.AblationRun{}, err
	}
	root, err := run.OpenRoot()
	if err != nil {
		return contract.AblationSpec{}, contract.AblationRun{}, err
	}
	defer root.Close()
	rel := filepath.FromSlash(storage.AblationSpecFile)
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return contract.AblationSpec{}, contract.AblationRun{}, err
	}
	// O_EXCL: a run freezes its spec once; an existing copy is never
	// replaced, whatever it holds. 0o400: read-only, and owner-only,
	// because a spec holds task prompts and hidden probe files.
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return contract.AblationSpec{}, contract.AblationRun{}, fmt.Errorf("run %s already has a frozen ablation spec", run.ID)
		}
		return contract.AblationSpec{}, contract.AblationRun{}, fmt.Errorf("freeze ablation spec: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		root.Remove(rel)
		return contract.AblationSpec{}, contract.AblationRun{}, fmt.Errorf("freeze ablation spec: %w", err)
	}
	return spec, contract.AblationRun{
		SpecPath:   storage.AblationSpecFile,
		SpecSHA256: sha256Hex(data),
		FrozenAt:   now.UTC(),
	}, nil
}

// LoadFrozen returns the run's frozen spec. It is the only way later
// stages read the spec: never the user's original, which may have changed
// since. It re-hashes the frozen copy and refuses it unless the hash
// matches the one the manifest recorded at freeze time.
func LoadFrozen(run *storage.Run) (contract.AblationSpec, error) {
	m, err := run.Manifest()
	if err != nil {
		return contract.AblationSpec{}, err
	}
	a := m.Ablation
	if a == nil {
		return contract.AblationSpec{}, fmt.Errorf("run %s is not an ablation run", run.ID)
	}
	if a.SpecPath != storage.AblationSpecFile {
		return contract.AblationSpec{}, fmt.Errorf("run %s: frozen spec path %q, want %q", run.ID, a.SpecPath, storage.AblationSpecFile)
	}
	root, err := run.OpenRoot()
	if err != nil {
		return contract.AblationSpec{}, err
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.FromSlash(a.SpecPath))
	if err != nil {
		return contract.AblationSpec{}, fmt.Errorf("run %s: read frozen spec: %w", run.ID, err)
	}
	if got := sha256Hex(data); got != a.SpecSHA256 {
		return contract.AblationSpec{}, fmt.Errorf("run %s: frozen spec %s has SHA-256 %s, but the manifest recorded %s at freeze time; refusing a modified spec", run.ID, a.SpecPath, got, a.SpecSHA256)
	}
	return ParseSpec(data)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
