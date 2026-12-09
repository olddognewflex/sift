package ablate

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
	"github.com/olddognewflex/sift/internal/inventory"
	"github.com/olddognewflex/sift/internal/source"
)

// Plan is a spec checked against the repository, with its cost estimate:
// what `sift ablate --plan` prints and `sift ablate` acts on.
type Plan struct {
	// Data is the spec file's bytes, read once; Spec is parsed from them.
	Data     []byte
	Spec     contract.AblationSpec
	Repo     source.State
	Bases    []Base
	Estimate contract.CostEstimate
}

// Base is one distinct base revision of the spec's tasks, with the
// instruction files each condition keeps there.
type Base struct {
	Revision string
	// Kept maps a condition name to the inventoried instruction paths it
	// keeps, sorted.
	Kept map[string][]string
	// Instructions counts every inventoried instruction file.
	Instructions int
	// Skipped lists instruction paths the inventory could not read
	// (symlinks and submodules the export drops), so no condition keeps
	// or removes them here.
	Skipped []string
}

// enforcesBudget reports whether a harness enforces a per-execution
// budget: Claude Code does (harness.CapBudgetLimit); Kiro cannot (ADR
// 0005).
func enforcesBudget(h string) bool { return h == "claude-code" }

// Prepare reads and validates the spec and checks it against the
// repository: probes only on macOS, then per distinct base revision that
// the commit exists, every keep glob matches an inventoried instruction
// path, no two conditions keep the same files, and each compare pair's
// larger condition strictly contains the smaller's. Nothing runs and no
// run is created.
func Prepare(ctx context.Context, opts Options) (*Plan, error) {
	data, err := os.ReadFile(opts.SpecPath)
	if err != nil {
		return nil, fmt.Errorf("read ablation spec: %w", err)
	}
	spec, err := ParseSpec(data)
	if err != nil {
		return nil, err
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if spec.HasProbes() && goos != "darwin" {
		return nil, fmt.Errorf("the spec has probe commands, which run only on macOS: the probe sandbox is unverified on %s (ADR 0009 §3); remove the probes for a judge-only experiment", goos)
	}
	st, err := source.Inspect(ctx, opts.RepoPath)
	if err != nil {
		return nil, err
	}
	p := &Plan{Data: data, Spec: spec, Repo: st}
	for _, t := range spec.Tasks {
		if slices.ContainsFunc(p.Bases, func(b Base) bool { return b.Revision == t.BaseRevision }) {
			continue
		}
		if err := source.HasCommit(ctx, st.Root, t.BaseRevision); err != nil {
			return nil, fmt.Errorf("task %s: %w", t.ID, err)
		}
		inv, err := inventoryAt(ctx, st.Root, t.BaseRevision)
		if err != nil {
			return nil, fmt.Errorf("task %s: %w", t.ID, err)
		}
		b, err := conditionsAt(spec, t.BaseRevision, inv)
		if err != nil {
			return nil, err
		}
		p.Bases = append(p.Bases, b)
	}
	p.Estimate = cost.ForAblation(opts.Config, spec, enforcesBudget(TaskHarness), enforcesBudget(string(spec.Judge.Harness)))
	return p, nil
}

// inventoryAt inventories revision through a temporary read-only export
// (source.ExportRevision), removed afterwards.
func inventoryAt(ctx context.Context, root, revision string) (contract.InstructionInventory, error) {
	tmp, err := os.MkdirTemp("", "sift-ablate-plan-")
	if err != nil {
		return contract.InstructionInventory{}, err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "src")
	snap, err := source.ExportRevision(ctx, root, revision, dest)
	if err != nil {
		return contract.InstructionInventory{}, fmt.Errorf("export %s: %w", revision, err)
	}
	inv, _, err := inventory.Build(dest, inventory.Options{RunID: "plan", SnapshotDigest: snap.Digest, ExportSkipped: snap.Skipped})
	return inv, err
}

func conditionsAt(spec contract.AblationSpec, revision string, inv contract.InstructionInventory) (Base, error) {
	b := Base{Revision: revision, Kept: map[string][]string{}, Instructions: len(inv.Files)}
	for _, sk := range inv.Skipped {
		// Quoted as inventory.Build quotes its warnings: the path comes
		// from the repository and reaches the terminal and the manifest.
		b.Skipped = append(b.Skipped, fmt.Sprintf("%q (%s)", sk.Path, sk.Reason))
	}
	short := revision[:12]
	matches := func(g string) func(contract.InstructionFile) bool {
		return func(f contract.InstructionFile) bool { return inventory.MatchGlob(g, f.Path) }
	}
	for _, c := range spec.Conditions {
		for _, g := range c.Globs() {
			if !slices.ContainsFunc(inv.Files, matches(g)) {
				err := fmt.Errorf("base %s: condition %s: keep glob %q matches no inventoried instruction file", short, c.Name, g)
				if len(b.Skipped) > 0 {
					err = fmt.Errorf("%w (not inventoried: %s)", err, strings.Join(b.Skipped, ", "))
				}
				return b, err
			}
		}
		kinds, _ := contract.ConditionKinds(c.Name)
		kept := []string{}
		for _, f := range inv.Files {
			if (c.KindDefined() && slices.Contains(kinds, f.Kind)) ||
				slices.ContainsFunc(c.Globs(), func(g string) bool { return matches(g)(f) }) {
				kept = append(kept, f.Path)
			}
		}
		for _, d := range spec.Conditions {
			if d.Name == c.Name {
				break
			}
			if slices.Equal(kept, b.Kept[d.Name]) {
				return b, fmt.Errorf("base %s: conditions %s and %s keep the same %d instruction file(s), so they do not differ", short, d.Name, c.Name, len(kept))
			}
		}
		b.Kept[c.Name] = kept
	}
	for _, pair := range spec.Rule.Compare {
		large, small := b.Kept[pair[0]], b.Kept[pair[1]]
		if len(small) >= len(large) || slices.ContainsFunc(small, func(p string) bool { return !slices.Contains(large, p) }) {
			return b, fmt.Errorf("base %s: compare [%s, %s]: %s's %d instruction file(s) do not strictly contain %s's %d", short, pair[0], pair[1], pair[0], len(large), pair[1], len(small))
		}
	}
	return b, nil
}
