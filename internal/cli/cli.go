// Package cli implements the sift command-line interface.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/olddognewflex/sift/internal/audit"
	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
	"github.com/olddognewflex/sift/internal/export"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/harness/claudecode"
	"github.com/olddognewflex/sift/internal/harness/kiro"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
)

// Exit codes. A run that finishes with incomplete results is not a success.
const (
	ExitOK          = 0
	ExitError       = 1
	ExitPartial     = 2
	ExitInterrupted = 130
)

// ExitError carries a process exit code.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string { return e.Err.Error() }
func (e *ExitCodeError) Unwrap() error { return e.Err }

// Deps are the CLI's external dependencies, replaceable in tests.
type Deps struct {
	Stdout, Stderr io.Writer
	// Stdin answers the over-budget prompt. Defaults to os.Stdin.
	Stdin io.Reader
	// Interactive reports whether a person can see the over-budget prompt
	// and answer it. Defaults to whether Stdin and Stderr (where the
	// prompt goes) are both terminals.
	Interactive func() bool
	Version     string
	// NewHarness builds the configured harness.
	NewHarness func(config.Config) (harness.Harness, error)
	Now        func() time.Time
}

// DefaultHarness builds the harness named in the configuration.
func DefaultHarness(cfg config.Config) (harness.Harness, error) {
	switch cfg.Harness.Name {
	case claudecode.Name:
		return claudecode.New(cfg.Harness.Binary), nil
	case kiro.Name:
		return kiro.New(cfg.Harness.Binary), nil
	}
	return nil, fmt.Errorf("unsupported harness %q", cfg.Harness.Name)
}

// New returns the root command.
func New(d Deps) *cobra.Command {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NewHarness == nil {
		d.NewHarness = DefaultHarness
	}
	if d.Stdin == nil {
		d.Stdin = os.Stdin
	}
	if d.Interactive == nil {
		stdin, stderr := d.Stdin, d.Stderr
		d.Interactive = func() bool { return interactive(stdin, stderr, isTerminal) }
	}
	var configPath string
	root := &cobra.Command{
		Use:           "sift",
		Short:         "Evidence-driven software engineering audits",
		Long:          "Sift audits a Git repository with specialist AI reviewers and accepts a finding only after an independent validator (Pruv) and Sift's own evidence checks support it.",
		Version:       d.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(d.Stdout)
	root.SetErr(d.Stderr)
	root.PersistentFlags().StringVar(&configPath, "config", "", "configuration file (default: ./sift.yaml if present, else built-in defaults)")

	load := func() (config.Config, storage.Store, error) {
		cfg, _, err := config.Load(configPath)
		if err != nil {
			return cfg, storage.Store{}, err
		}
		dir, err := cfg.RunsDir()
		return cfg, storage.Store{Root: dir}, err
	}

	root.AddCommand(initCmd(d, &configPath), auditCmd(d, load), statusCmd(d, load), findingsCmd(d, load), reportCmd(d, load), exportCmd(d, load))
	return root
}

// Execute runs the CLI and returns the process exit code.
func Execute(ctx context.Context, d Deps, args []string) int {
	cmd := New(d)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	fmt.Fprintln(d.Stderr, "sift:", err)
	var ec *ExitCodeError
	if errors.As(err, &ec) {
		return ec.Code
	}
	return ExitError
}

type loader func() (config.Config, storage.Store, error)

// ---------------------------------------------------------------------------

func initCmd(d Deps, configPath *string) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write a documented default configuration file",
		Long:  "Writes sift.yaml (or the --config path) with every option documented and set to its default.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path := *configPath
			if path == "" {
				path = config.DefaultFile
			}
			if _, err := os.Stat(path); err == nil && !force {
				return fmt.Errorf("%s already exists; use --force to overwrite", path)
			}
			if err := os.WriteFile(path, []byte(config.Template), 0o644); err != nil {
				return err
			}
			fmt.Fprintf(d.Stdout, "Wrote %s\n", path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing file")
	return cmd
}

func auditCmd(d Deps, load loader) *cobra.Command {
	var dirty, model, harnessName string
	var yes bool
	cmd := &cobra.Command{
		Use:   "audit <path>",
		Short: "Audit a Git repository",
		Long: `Runs a full audit: records the repository state, exports a read-only snapshot,
runs discovery, the configured reviewers, and Pruv validation, then writes reports.

Before any agent runs, Sift prints a cost estimate. If its high end exceeds
cost.budget_usd, the audit asks for confirmation when stdin and stderr are
both terminals; otherwise it refuses (exit 1, no run created) unless --yes
is given.

Exit status: 0 completed, 2 partial (some stages failed; results incomplete),
130 interrupted, 1 failed, could not start, or refused over budget.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, store, err := load()
			if err != nil {
				return err
			}
			if dirty != "" {
				cfg.Audit.DirtyPolicy = contract.DirtyPolicy(dirty)
			}
			if harnessName != "" && harnessName != cfg.Harness.Name {
				// A configured binary and model belong to the configured
				// harness; switching harness uses the new one's defaults.
				cfg.Harness = config.HarnessConfig{Name: harnessName}
			}
			if model != "" {
				cfg.Harness.Model = model
			}
			if err := cfg.Validate(); err != nil {
				return err
			}
			h, err := d.NewHarness(cfg)
			if err != nil {
				return err
			}
			res, err := audit.Run(cmd.Context(), audit.Options{
				RepoPath: args[0], Config: cfg, Harness: h, Store: store,
				SiftVersion: d.Version, Log: d.Stderr, Now: d.Now,
				Preflight: spendGate(d, cfg.Cost.BudgetUSD, yes),
			})
			if res == nil {
				if err != nil && cmd.Context().Err() != nil {
					return &ExitCodeError{ExitInterrupted, fmt.Errorf("audit interrupted before a run was created: %w", err)}
				}
				return err
			}
			m := res.Manifest
			fmt.Fprintf(d.Stdout, "\nRun:     %s\nStatus:  %s\nRevision: %s\n", res.Run.ID, m.Status, m.Repository.SourceRevision)
			if paths, perr := report.Paths(res.Run); perr == nil {
				fmt.Fprintf(d.Stdout, "Reports: %s\n", filepath.Dir(paths[0]))
			}
			fmt.Fprintf(d.Stdout, "Details: sift status --run %s\n", res.Run.ID)
			switch {
			case m.Status == contract.RunInterrupted && err != nil:
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("audit interrupted: %w", err)}
			case m.Status == contract.RunInterrupted:
				return &ExitCodeError{ExitInterrupted, errors.New("audit interrupted; results so far were saved")}
			case err != nil:
				return err
			case m.Status == contract.RunPartial:
				return &ExitCodeError{ExitPartial, errors.New("audit finished with incomplete results (see status)")}
			case m.Status != contract.RunCompleted:
				return fmt.Errorf("audit %s", m.Status)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&dirty, "dirty", "", "dirty working tree policy: refuse, head, or include (overrides config)")
	cmd.Flags().StringVar(&model, "model", "", "model passed to the harness (overrides config)")
	cmd.Flags().StringVar(&harnessName, "harness", "", "agent harness: claude-code or kiro (overrides config; switching harness resets binary and model to its defaults)")
	cmd.Flags().BoolVar(&yes, "yes", false, "proceed without confirmation when the cost estimate exceeds cost.budget_usd")
	return cmd
}

// spendGate is the confirmation step for a run whose estimated cost
// exceeds the run budget (cost.budget_usd), shaped for a Preflight hook.
// The caller has already printed the estimate and decided the run is over
// budget; the gate only obtains approval. With --yes it proceeds. When a
// person can answer (Deps.Interactive), it asks on stderr and reads one
// line from stdin; only y or yes ended by Enter proceeds, and an interrupt
// while it waits returns the context's error. Otherwise it refuses, so
// scripts and agents never spend past the budget unattended. It knows
// nothing about what kind of run it guards. A cancelled context never
// yields an approval.
func spendGate(d Deps, budget float64, yes bool) func(context.Context, contract.CostEstimate) (contract.CostApproval, error) {
	return func(ctx context.Context, est contract.CostEstimate) (contract.CostApproval, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		refusal := fmt.Errorf("estimated cost up to $%.2f exceeds the run budget $%.2f (cost.budget_usd); rerun with --yes or raise cost.budget_usd", est.HighUSD, budget)
		switch {
		case yes:
			fmt.Fprintln(d.Stderr, "sift: over budget; proceeding (--yes)")
			return contract.ApprovalYesFlag, nil
		case !d.Interactive():
			return "", refusal
		}
		fmt.Fprintf(d.Stderr, "Estimated cost up to $%.2f exceeds budget $%.2f. Continue? [y/N] ", est.HighUSD, budget)
		type reply struct {
			line string
			err  error
		}
		// A blocked read can't be cancelled, so it runs in a goroutine that
		// is abandoned on interrupt; the process exits soon after. The
		// limit bounds what a runaway input can make it buffer.
		replies := make(chan reply, 1)
		go func() {
			line, err := bufio.NewReader(io.LimitReader(d.Stdin, maxAnswer)).ReadString('\n')
			replies <- reply{line, err}
		}()
		var r reply
		select {
		case <-ctx.Done():
			fmt.Fprintln(d.Stderr)
			return "", ctx.Err()
		case r = <-replies:
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// Only a line ended by Enter is an answer. Input that stops without
		// one (Ctrl-D, a closed stream, an over-long line) never approves
		// spending, even if it reads "y".
		complete := strings.HasSuffix(r.line, "\n")
		if !complete {
			fmt.Fprintln(d.Stderr) // end the prompt line
		}
		if r.err != nil && !errors.Is(r.err, io.EOF) {
			return "", fmt.Errorf("read confirmation: %w", r.err)
		}
		if answer := strings.ToLower(strings.TrimSpace(r.line)); complete && (answer == "y" || answer == "yes") {
			return contract.ApprovalPrompt, nil
		}
		return "", fmt.Errorf("not confirmed: %w", refusal)
	}
}

// maxAnswer bounds the bytes read for one answer to the prompt.
const maxAnswer = 1024

// interactive reports whether a person can see a prompt on stderr and
// answer it on stdin: both must be terminals. A terminal stdin with stderr
// redirected to a file would otherwise wait on a prompt nobody sees.
func interactive(stdin io.Reader, stderr io.Writer, isTerm func(any) bool) bool {
	return isTerm(stdin) && isTerm(stderr)
}

// isTerminal reports whether v is an *os.File that is a terminal.
func isTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && f != nil && isTerminalFile(f)
}

func statusCmd(d Deps, load loader) *cobra.Command {
	var runID string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the status of an audit run (default: the latest)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, store, err := load()
			if err != nil {
				return err
			}
			run, err := store.Resolve(runID)
			if err != nil {
				return err
			}
			m, err := run.Manifest()
			if err != nil {
				return err
			}
			status, note := storage.EffectiveStatus(m)
			execs := loadExecutions(run, m)
			if asJSON {
				return writeJSON(d.Stdout, map[string]any{"effective_status": status, "note": note, "manifest": m, "executions": execs})
			}
			printStatus(d.Stdout, run, m, status, note, execs)
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: latest run)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable JSON")
	return cmd
}

func findingsCmd(d Deps, load loader) *cobra.Command {
	var runID, state string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "findings",
		Short: "List findings with category, severity, confidence and validation state",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if state != "" && !contract.Valid(contract.ValidationState(state)) {
				return fmt.Errorf("--state must be one of %v", contract.ValidationState("").Enum())
			}
			_, store, err := load()
			if err != nil {
				return err
			}
			run, err := store.Resolve(runID)
			if err != nil {
				return err
			}
			data, err := report.Load(run)
			if err != nil {
				return err
			}
			var items []report.Item
			for _, it := range data.Items {
				if state == "" || string(it.State) == state {
					items = append(items, it)
				}
			}
			if asJSON {
				if items == nil {
					items = []report.Item{}
				}
				return writeJSON(d.Stdout, items)
			}
			if data.Manifest.Status != contract.RunCompleted {
				fmt.Fprintf(d.Stdout, "Note: run %s is %s; findings may be incomplete.\n\n", run.ID, data.Manifest.Status)
			}
			if len(items) == 0 {
				fmt.Fprintln(d.Stdout, "No findings.")
				return nil
			}
			tw := tabwriter.NewWriter(d.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tCATEGORY\tSEVERITY\tCONFIDENCE\tSTATE\tTITLE")
			for _, it := range items {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.Category, it.Severity, it.Confidence, it.State, it.Title)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: latest run)")
	cmd.Flags().StringVar(&state, "state", "", "only show findings in this validation state")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable JSON")
	return cmd
}

func exportCmd(d Deps, load loader) *cobra.Command {
	var runID string
	var states []string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Write a run's findings as issue documents (default: confirmed findings of the latest audit)",
		Long: `Writes one Markdown issue document per finding to <run>/export/<finding-id>.md,
with front matter that tkt apply accepts (tkt apply --new --file <doc>), and
records each document in <run>/export/index.json. Each document is labelled
with the finding's fingerprint (sift-<12 hex digits>), which stays the same
across runs while the finding's category, title words and file paths do.

Exporting again rewrites only documents that changed and never duplicates
index entries. --state names the full set of validation states to export;
rejected and candidate findings cannot be exported.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			want := make([]contract.ValidationState, 0, len(states))
			for _, s := range states {
				st := contract.ValidationState(strings.TrimSpace(s))
				if !slices.Contains(want, st) {
					want = append(want, st)
				}
			}
			if err := export.CheckStates(want); err != nil {
				return fmt.Errorf("--state: %w", err)
			}
			cfg, store, err := load()
			if err != nil {
				return err
			}
			target, err := export.ResolveTarget(cfg.Export.Target)
			if err != nil {
				return err
			}
			// Only audit runs have findings of their own to export; the
			// latest run of any kind may be a verify run.
			var run *storage.Run
			if runID != "" {
				run, err = store.Open(runID)
			} else {
				run, err = store.LatestAudit()
			}
			if err != nil {
				return err
			}
			m, err := run.Manifest()
			if err != nil {
				return err
			}
			if m.Verifies != nil {
				return fmt.Errorf("run %s is a verify run (of %s); export the audit run instead: sift export --run %s", run.ID, m.Verifies.Run, m.Verifies.Run)
			}
			if m.Status != contract.RunCompleted {
				fmt.Fprintf(d.Stdout, "Note: run %s is %s; findings may be incomplete.\n\n", run.ID, m.Status)
			}
			res, err := export.Run(cmd.Context(), export.Options{
				Run: run, Target: target, States: want, DryRun: dryRun, Now: d.Now, Log: d.Stderr,
			})
			// An interrupted export still reports what it wrote before
			// stopping; its index records those documents.
			interrupted := errors.Is(err, context.Canceled)
			// export.Run returns the cancellation alone only when saving
			// the index did not fail (a failed save is joined to it), and
			// then every reported item is in the index. With no items,
			// there is nothing it could claim to record.
			indexSaved := err == context.Canceled && len(res.Items) > 0 && run.Exists(storage.ExportIndexFile)
			if err != nil && !interrupted {
				return err
			}
			if len(res.Items) == 0 {
				if interrupted {
					// Interrupted before the first document (for example
					// while waiting for another export's lock): nothing
					// was written and no index was saved.
					return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted before anything was written: %w", err)}
				}
				fmt.Fprintf(d.Stdout, "No %s findings to export.\n", orList(want))
				return nil
			}
			tw := tabwriter.NewWriter(d.Stdout, 0, 4, 2, ' ', 0)
			counts := map[export.Action]int{}
			for _, it := range res.Items {
				counts[it.Action]++
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Action, run.Path(it.File), it.FindingID, it.Fingerprint, it.Title)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			dir := run.Path(res.Dir)
			if dryRun {
				fmt.Fprintf(d.Stdout, "Dry run: would export %d finding(s) to %s (%s): %d would be written, %d unchanged. Nothing was written.\n",
					len(res.Items), res.Target, dir, counts[export.ActionWouldWrite], counts[export.ActionUnchanged])
			} else {
				fmt.Fprintf(d.Stdout, "Exported %d finding(s) to %s (%s): %d written, %d unchanged.\n",
					len(res.Items), res.Target, dir, counts[export.ActionWrote], counts[export.ActionUnchanged])
			}
			switch {
			case interrupted && !dryRun && indexSaved:
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted; documents written so far are recorded in %s: %w", run.Path(storage.ExportIndexFile), err)}
			case interrupted:
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted: %w", err)}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "audit run ID (default: latest audit run)")
	cmd.Flags().StringSliceVar(&states, "state", []string{string(contract.StateConfirmed)}, "validation states to export, comma-separated (e.g. confirmed,supported_risk)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be written without writing anything")
	return cmd
}

// orList joins states for a sentence: "confirmed", "confirmed or
// supported_risk", "a, b or c".
func orList(states []contract.ValidationState) string {
	parts := make([]string, len(states))
	for i, s := range states {
		parts[i] = string(s)
	}
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " or " + parts[len(parts)-1]
}

func reportCmd(d Deps, load loader) *cobra.Command {
	var runID string
	var regenerate bool
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Show report locations, or regenerate reports from persisted artifacts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, store, err := load()
			if err != nil {
				return err
			}
			run, err := store.Resolve(runID)
			if err != nil {
				return err
			}
			if regenerate {
				if _, err := report.Generate(run, d.Now); err != nil {
					return err
				}
			}
			paths, err := report.Paths(run)
			if err != nil {
				if !regenerate && errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("run %s has no reports; generate them with `sift report --run %s --regenerate`", run.ID, run.ID)
				}
				return err
			}
			for _, p := range paths {
				fmt.Fprintln(d.Stdout, p)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: latest run)")
	cmd.Flags().BoolVar(&regenerate, "regenerate", false, "rebuild reports from the run's artifacts")
	return cmd
}

// ---------------------------------------------------------------------------

func loadExecutions(run *storage.Run, m *contract.Manifest) []contract.ExecutionResult {
	var out []contract.ExecutionResult
	for _, t := range m.Tasks {
		for _, rel := range t.Executions {
			var e contract.ExecutionResult
			if run.ReadJSON(rel, &e) == nil {
				out = append(out, e)
			}
		}
	}
	return out
}

func printStatus(w io.Writer, run *storage.Run, m *contract.Manifest, status contract.RunStatus, note string, execs []contract.ExecutionResult) {
	r := m.Repository
	fmt.Fprintf(w, "Run:        %s\n", run.ID)
	fmt.Fprintf(w, "Repository: %s\n", r.Path)
	rev := r.SourceRevision
	if r.Branch != "" {
		rev += " (" + r.Branch + ")"
	}
	fmt.Fprintf(w, "Revision:   %s\n", rev)
	if r.Dirty {
		fmt.Fprintf(w, "Dirty tree: %d uncommitted path(s), policy %s\n", len(r.StatusPorcelain), r.DirtyPolicy)
	}
	fmt.Fprintf(w, "Status:     %s", status)
	if note != "" {
		fmt.Fprintf(w, " (%s)", note)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "Started:    %s\n", m.CreatedAt.Local().Format(time.RFC3339))
	if m.FinishedAt != nil {
		fmt.Fprintf(w, "Finished:   %s (%s)\n", m.FinishedAt.Local().Format(time.RFC3339), m.FinishedAt.Sub(m.CreatedAt).Round(time.Second))
	}
	model := m.Harness.Model
	if model == "" {
		model = "harness default"
	}
	fmt.Fprintf(w, "Harness:    %s %s, model %s\n", m.Harness.Name, m.Harness.Version, model)

	fmt.Fprintln(w, "\nTasks:")
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, t := range m.Tasks {
		dur := ""
		if t.StartedAt != nil && t.EndedAt != nil {
			dur = t.EndedAt.Sub(*t.StartedAt).Round(time.Second).String()
		}
		detail := ""
		if len(t.Executions) > 0 {
			detail = fmt.Sprintf("%d agent execution(s)", len(t.Executions))
		}
		if t.Error != "" {
			detail = strings.TrimSpace(detail + " " + firstLine(t.Error))
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", t.ID, t.Status, dur, detail)
	}
	tw.Flush()

	var spent float64
	var denials int
	for _, e := range execs {
		spent += e.CostUSD
		denials += e.PermissionDenials
	}
	fmt.Fprintln(w)
	if c := m.Cost; c != nil {
		// Runs since ADR 0007 record their estimate and spend; older runs
		// only have the per-execution results.
		detail := approvalLabel(c.Approval)
		if c.BudgetUSD > 0 {
			detail = fmt.Sprintf("budget $%.2f, %s", c.BudgetUSD, detail)
		}
		fmt.Fprintf(w, "Estimate:   %s (%s)\n", cost.USDRange(c.Estimate.LowUSD, c.Estimate.HighUSD), detail)
		spent = c.Actual.USD
	}
	fmt.Fprintf(w, "Agent executions: %d, reported cost $%.2f, denied tool calls %d\n", len(execs), spent, denials)
	if data, err := report.Load(run); err == nil && len(data.Items) > 0 {
		counts := map[contract.ValidationState]int{}
		for _, it := range data.Items {
			counts[it.State]++
		}
		var parts []string
		for _, s := range contract.ValidationState("").Enum() {
			if n := counts[contract.ValidationState(s)]; n > 0 {
				parts = append(parts, fmt.Sprintf("%d %s", n, s))
			}
		}
		fmt.Fprintf(w, "Findings:   %s\n", strings.Join(parts, ", "))
	}
	if m.Integrity != nil {
		fmt.Fprintf(w, "Integrity:  repository unchanged = %t\n", m.Integrity.RepositoryUnchanged)
	}
	if len(m.Warnings) > 0 {
		fmt.Fprintln(w, "\nWarnings:")
		for _, wn := range m.Warnings {
			fmt.Fprintf(w, "  - %s\n", wn)
		}
	}
	if paths, err := report.Paths(run); err == nil {
		fmt.Fprintf(w, "\nReports:    %s\n", filepath.Dir(paths[0]))
	}
}

// approvalLabel describes how a run's cost was approved, for people.
func approvalLabel(a contract.CostApproval) string {
	switch a {
	case contract.ApprovalYesFlag:
		return "approved with --yes"
	case contract.ApprovalPrompt:
		return "approved at prompt"
	case contract.ApprovalWithinBudget:
		return "within budget"
	case contract.ApprovalNoBudget:
		return "no budget set"
	case contract.ApprovalUnchecked:
		return "not checked"
	}
	return string(a)
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
