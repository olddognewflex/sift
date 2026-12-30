package ablate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
	"github.com/olddognewflex/sift/internal/storage"
)

// TaskHarness is the only harness with a task mode (ADR 0009 §2).
const TaskHarness = "claude-code"

const taskFreeze = "freeze"

// ErrNeedsAllowExec refuses a spec with probe commands run without
// --allow-exec, the explicit consent to run repository code (ADR 0009 §1).
var ErrNeedsAllowExec = errors.New("the spec has probe commands, which run repository code; review them and rerun with --allow-exec")

// Options configures Start.
type Options struct {
	SpecPath string
	// RepoPath is the repository the tasks' base revisions belong to.
	RepoPath    string
	Config      config.Config
	Store       storage.Store
	AllowExec   bool
	SiftVersion string
	Now         func() time.Time
	// GOOS is the platform probes would run on; empty means runtime.GOOS.
	GOOS string
	// Log receives the cost estimate lines before the budget check.
	Log io.Writer
	// Preflight approves an estimate over cost.budget_usd, as for audits
	// (ADR 0007): it must return ApprovalYesFlag or ApprovalPrompt. If
	// nil, an over-budget run proceeds and is recorded as unchecked.
	Preflight func(context.Context, contract.CostEstimate) (contract.CostApproval, error)
}

// gate logs the estimate and applies the ADR 0007 budget check. The high
// estimate is the run's ceiling whether or not it was approved over
// budget (ADR 0009 §9).
func gate(ctx context.Context, opts Options, est contract.CostEstimate) (*contract.RunCost, error) {
	budget := opts.Config.Cost.BudgetUSD
	if opts.Log != nil {
		for _, line := range cost.Lines(est, budget) {
			fmt.Fprintf(opts.Log, "sift: %s\n", line)
		}
	}
	return cost.Gate(ctx, est, budget, opts.Preflight)
}

// Result is the run Start created.
type Result struct {
	Run      *storage.Run
	Manifest contract.Manifest
	Spec     contract.AblationSpec
}

// Start creates an ablation run and freezes the spec into it before
// anything executes. It reads the spec file once and freezes exactly the
// bytes it validated. Refusals (invalid spec, missing --allow-exec,
// repository problems) create no run.
//
// Replicates, grading and the scorecard (SIFT-37 to SIFT-40) are not
// implemented yet, so the run stops after the freeze, before any agent
// runs. They will start from LoadFrozen, never from the user's file.
func Start(ctx context.Context, opts Options) (*Result, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	plan, err := Prepare(ctx, opts)
	if err != nil {
		return nil, err
	}
	data, spec, st := plan.Data, plan.Spec, plan.Repo
	if spec.HasProbes() && !opts.AllowExec {
		return nil, ErrNeedsAllowExec
	}
	if err := opts.Store.CheckOutside(st.Root); err != nil {
		return nil, err
	}
	runCost, err := gate(ctx, opts, plan.Estimate)
	if err != nil {
		return nil, err
	}
	cfgJSON, err := json.Marshal(opts.Config)
	if err != nil {
		return nil, err
	}
	now := opts.Now().UTC()
	id, err := storage.NewRunID(now)
	if err != nil {
		return nil, err
	}
	// Canceled before the run exists: create nothing.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	run, err := opts.Store.Create(id)
	if err != nil {
		return nil, err
	}
	spec, frozen, err := Freeze(run, data, now)
	if err == nil {
		// Canceled during the freeze: the manifest is not written yet,
		// so the run is uncommitted and is removed like a failed freeze.
		err = ctx.Err()
	}
	if err != nil {
		// No manifest yet, so the directory is not a run; remove it.
		os.RemoveAll(run.Dir)
		return nil, err
	}
	host, _ := os.Hostname()
	m := contract.Manifest{
		Header:      contract.NewHeader(contract.KindManifest, run.ID),
		SiftVersion: opts.SiftVersion,
		Status:      contract.RunRunning,
		CreatedAt:   now,
		UpdatedAt:   now,
		PID:         os.Getpid(),
		Host:        host,
		Repository: contract.Repository{
			Path: st.Root, Commit: st.Commit, Branch: st.Branch,
			Dirty: st.Dirty(), StatusPorcelain: st.Porcelain,
			// Conditions come from the spec's committed base revisions;
			// the working tree is never used.
			DirtyPolicy:    contract.DirtyHead,
			SourceRevision: st.Commit,
		},
		Config:  cfgJSON,
		Harness: contract.HarnessInfo{Name: TaskHarness, Model: spec.TaskModel, Capabilities: []string{}},
		Agents:  []contract.AgentRef{},
		Policy: contract.Policy{
			Tools: []string{}, CommandExecution: spec.HasProbes(),
			Enforcement: []string{}, Unenforced: []string{},
		},
		Tasks: []contract.TaskState{{
			ID: taskFreeze, Status: contract.TaskSucceeded, StartedAt: &now, EndedAt: &now,
			Artifacts: []string{frozen.SpecPath},
		}},
		Cost:     runCost,
		Ablation: &frozen,
	}
	for _, b := range plan.Bases {
		for _, sk := range b.Skipped {
			m.Warnings = append(m.Warnings, fmt.Sprintf("base %s: instruction path not inventoried: %s", b.Revision[:12], sk))
		}
	}
	// The hash is on disk before anything else happens in the run. Once
	// it is, the freeze is complete: nothing after it can be interrupted
	// part-way, so the run is finalized as completed.
	if err := run.WriteJSON(storage.ManifestFile, &m); err != nil {
		os.RemoveAll(run.Dir)
		return nil, err
	}
	persisted := m
	end := opts.Now().UTC()
	m.Status, m.UpdatedAt, m.FinishedAt = contract.RunCompleted, end, &end
	m.Warnings = append(m.Warnings, "experimental: the run stops after freezing the spec; replicates, grading and the scorecard are not implemented yet")
	if err := run.WriteJSON(storage.ManifestFile, &m); err != nil {
		// Report the manifest on disk, which still says running.
		return &Result{Run: run, Manifest: persisted, Spec: spec}, err
	}
	return &Result{Run: run, Manifest: m, Spec: spec}, nil
}
