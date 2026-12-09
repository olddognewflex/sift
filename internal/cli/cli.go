// Package cli implements the sift command-line interface.
package cli

import (
	"bufio"
	"cmp"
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

	root.AddCommand(initCmd(d, &configPath), auditCmd(d, load), verifyCmd(d, load), statusCmd(d, load), findingsCmd(d, load), reportCmd(d, load), exportCmd(d, load), ablateCmd(d, load))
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
	var flags runFlags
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
			h, err := flags.apply(d, &cfg)
			if err != nil {
				return err
			}
			res, err := audit.Run(cmd.Context(), audit.Options{
				RepoPath: args[0], Config: cfg, Harness: h, Store: store,
				SiftVersion: d.Version, Log: d.Stderr, Now: d.Now,
				Preflight: spendGate(d, cfg.Cost.BudgetUSD, flags.yes),
			})
			if res != nil {
				printRunSummary(d.Stdout, res, nil)
			}
			return runExit(cmd.Context(), "audit", res, err)
		},
	}
	flags.register(cmd)
	return cmd
}

// runFlags are the options audit and verify share.
type runFlags struct {
	dirty, model, harnessName string
	yes                       bool
}

func (f *runFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&f.dirty, "dirty", "", "dirty working tree policy: refuse, head, or include (overrides config)")
	cmd.Flags().StringVar(&f.model, "model", "", "model passed to the harness (overrides config)")
	cmd.Flags().StringVar(&f.harnessName, "harness", "", "agent harness: claude-code or kiro (overrides config; switching harness resets binary and model to its defaults)")
	cmd.Flags().BoolVar(&f.yes, "yes", false, "proceed without confirmation when the cost estimate exceeds cost.budget_usd")
}

// apply overrides cfg with the flags, validates it, and builds its harness.
func (f *runFlags) apply(d Deps, cfg *config.Config) (harness.Harness, error) {
	if f.dirty != "" {
		cfg.Audit.DirtyPolicy = contract.DirtyPolicy(f.dirty)
	}
	if f.harnessName != "" && f.harnessName != cfg.Harness.Name {
		// A configured binary and model belong to the configured
		// harness; switching harness uses the new one's defaults.
		cfg.Harness = config.HarnessConfig{Name: f.harnessName}
	}
	if f.model != "" {
		cfg.Harness.Model = f.model
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return d.NewHarness(*cfg)
}

// printRunSummary prints where a finished run is and how it ended. extra
// lines (already formatted) follow the revision.
func printRunSummary(w io.Writer, res *audit.Result, extra []string) {
	m := res.Manifest
	fmt.Fprintf(w, "\nRun:     %s\nStatus:  %s\nRevision: %s\n", res.Run.ID, m.Status, m.Repository.SourceRevision)
	for _, l := range extra {
		fmt.Fprintln(w, l)
	}
	if paths, perr := report.Paths(res.Run); perr == nil {
		fmt.Fprintf(w, "Reports: %s\n", filepath.Dir(paths[0]))
	}
	fmt.Fprintf(w, "Details: sift status --run %s\n", res.Run.ID)
}

// runExit maps a run's outcome to the process exit status. verb names the
// command ("audit" or "verify"). A nil result means the run was refused or
// interrupted before it was created.
func runExit(ctx context.Context, verb string, res *audit.Result, err error) error {
	if res == nil {
		if err != nil && ctx.Err() != nil {
			return &ExitCodeError{ExitInterrupted, fmt.Errorf("%s interrupted before a run was created: %w", verb, err)}
		}
		return err
	}
	m := res.Manifest
	switch {
	case m.Status == contract.RunInterrupted && err != nil:
		return &ExitCodeError{ExitInterrupted, fmt.Errorf("%s interrupted: %w", verb, err)}
	case m.Status == contract.RunInterrupted:
		return &ExitCodeError{ExitInterrupted, fmt.Errorf("%s interrupted; results so far were saved", verb)}
	case err != nil:
		return err
	case m.Status == contract.RunPartial && m.Verifies != nil && hasUnverified(res.Run):
		return &ExitCodeError{ExitPartial, fmt.Errorf("verify finished with incomplete results (see status); list the unverified findings with `sift findings --run %s --outcome unverified`", res.Run.ID)}
	case m.Status == contract.RunPartial:
		return &ExitCodeError{ExitPartial, fmt.Errorf("%s finished with incomplete results (see status)", verb)}
	case m.Status == contract.RunFailed && m.Verifies != nil:
		return errors.New("verify failed (see status)")
	case m.Status != contract.RunCompleted:
		return fmt.Errorf("%s %s", verb, m.Status)
	}
	return nil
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
		Short: "Show the status of a run (default: the latest)",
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
			// The link from an audit run to its verify runs is found by
			// scanning them (ADR 0006); a verify run records its own.
			var verifiedBy []string
			if m.Verifies == nil {
				if verifiedBy, err = store.VerifiersOf(run.ID); err != nil {
					return err
				}
			}
			if asJSON {
				out := map[string]any{"effective_status": status, "note": note, "manifest": m, "executions": execs}
				if m.Verifies == nil {
					out["verified_by"] = append([]string{}, verifiedBy...)
				}
				return writeJSON(d.Stdout, out)
			}
			printStatus(d.Stdout, run, m, status, note, execs, verifiedBy)
			return nil
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: latest run)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable JSON")
	return cmd
}

func findingsCmd(d Deps, load loader) *cobra.Command {
	var runID, state, outcome string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "findings",
		Short: "List findings with category, severity, confidence and validation state",
		Long: `Lists a run's findings. For a verify run the table adds each finding's
OUTCOME (fixed, still_present, cannot_tell or unverified), and STATE is the
finding's state at the audit. A listing with an instruction finding adds
its CLASS and recommended ACTION (- for other findings). --state and
--outcome combine: a finding is listed only if it matches both.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Changed, not non-empty: --state "" must not list every finding.
			if cmd.Flags().Changed("state") && !contract.Valid(contract.ValidationState(state)) {
				return fmt.Errorf("--state must be one of %v", contract.ValidationState("").Enum())
			}
			// Changed, not non-empty: --outcome "" must not list every finding.
			if cmd.Flags().Changed("outcome") && !contract.Valid(contract.VerifyOutcome(outcome)) {
				return fmt.Errorf("--outcome must be one of %v", contract.VerifyOutcome("").Enum())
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
			verify := data.Manifest.Verifies != nil
			if outcome != "" && !verify {
				return fmt.Errorf("--outcome applies only to verify runs; run %s is an audit run (see its verify runs with sift status --run %s)", run.ID, run.ID)
			}
			var items []report.Item
			for _, it := range data.Items {
				if (state == "" || string(it.State) == state) && (outcome == "" || string(itemOutcome(it)) == outcome) {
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
			return writeFindingsTable(d.Stdout, items, verify)
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "run ID (default: latest run)")
	cmd.Flags().StringVar(&state, "state", "", "only show findings in this validation state (for a verify run, the state at the audit)")
	cmd.Flags().StringVar(&outcome, "outcome", "", "only show findings with this verify outcome (verify runs only)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable JSON")
	return cmd
}

// writeFindingsTable lists items for sift findings. A verify run adds each
// finding's OUTCOME; a listing with an instruction finding adds CLASS and
// the recommended ACTION, shown as - for findings without a claim.
func writeFindingsTable(w io.Writer, items []report.Item, verify bool) error {
	claims := slices.ContainsFunc(items, func(it report.Item) bool { return it.Instruction != nil })
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprint(tw, "ID\tCATEGORY\tSEVERITY\tCONFIDENCE\tSTATE\t")
	if verify {
		fmt.Fprint(tw, "OUTCOME\t")
	}
	if claims {
		fmt.Fprint(tw, "CLASS\tACTION\t")
	}
	fmt.Fprintln(tw, "TITLE")
	for _, it := range items {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t", it.ID, it.Category, it.Severity, it.Confidence, it.State)
		if verify {
			fmt.Fprintf(tw, "%s\t", itemOutcome(it))
		}
		if claims {
			class, action := "-", "-"
			if c := it.Instruction; c != nil {
				class, action = string(c.Class), c.Class.Action()
			}
			fmt.Fprintf(tw, "%s\t%s\t", class, action)
		}
		fmt.Fprintf(tw, "%s\n", it.Title)
	}
	return tw.Flush()
}

func exportCmd(d Deps, load loader) *cobra.Command {
	var runID string
	var states []string
	var dryRun, retryPending bool
	var records []string
	cmd := &cobra.Command{
		Use:   "export",
		Short: "Export a run's findings as tickets or issue documents (default: confirmed findings of the latest audit)",
		Long: `Exports one issue per finding, to the target export.target in sift.yaml names:

  tkt       creates a ticket with the tkt CLI, run in the audited repository,
            then labels it sift and sift-<fingerprint>
  markdown  writes <run>/export/<finding-id>.md, with front matter that
            tkt apply accepts (tkt apply --new --file <doc>)

Empty (the default) chooses tkt when tkt is on PATH and configured for the
audited repository (tkt cfg ticketing.provider succeeds there, which also
finds a config in a parent directory or TKT_CONFIG) with a provider that
supports tkt edit, which labelling needs (today only markdown), and
markdown otherwise. target tkt fails on any other provider.

<run>/export/index.json records every export. The fingerprint
(sift-<12 hex digits>) stays the same across runs while the finding's
category, title words and file paths do. Exporting again rewrites only
documents that changed, does not create a second ticket for a finding
(except in the cases the README lists), and reuses a ticket an earlier
audit of the same repository path created for the same fingerprint;
tickets are never updated after creation.

tkt exports of runs of the same repository (same runs directory and
recorded path) run one at a time: a second one says it is waiting and
waits for the first to finish, then reuses its tickets. Ctrl-C while
waiting stops it with nothing exported (exit 130). Exports of other
repositories, Markdown exports and --dry-run do not wait for that (a
Markdown export or dry run still waits for a writing export of its own
run).

If tkt create fails, tkt may still have filed the ticket, so the finding
is recorded as pending. Until that is resolved, exports skip every finding
with its fingerprint that has no known ticket, in any run of the
repository, and exit 1. Check tkt: if the ticket exists, record it with
--record <finding-id>=<key> (repeatable; finding IDs belong to one run,
so pass --run with it); if not, --retry-pending creates it, recording it
in the run being exported.
--state names the full set of validation states to export; rejected and
candidate findings cannot be exported.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// An empty --run (say, an unset "$AUDIT_ID") would fall back to
			// the latest audit in the store, which may belong to another
			// repository; only omitting the flag selects the latest.
			if cmd.Flags().Changed("run") && strings.TrimSpace(runID) == "" {
				return errors.New("--run needs a run ID; omit it to export the latest audit run")
			}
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
			record := map[string]string{}
			for _, r := range records {
				id, key, ok := strings.Cut(r, "=")
				id, key = strings.TrimSpace(id), strings.TrimSpace(key)
				if !ok || id == "" || key == "" || (record[id] != "" && record[id] != key) {
					return fmt.Errorf("--record needs <finding-id>=<ticket-key>, once per finding; got %q", r)
				}
				record[id] = key
			}
			cfg, store, err := load()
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
			if m.Ablation != nil {
				return fmt.Errorf("run %s is an ablation run; it has no findings to export", run.ID)
			}
			if m.Status != contract.RunCompleted {
				fmt.Fprintf(d.Stdout, "Note: run %s is %s; findings may be incomplete.\n\n", run.ID, m.Status)
			}
			res, err := export.Run(cmd.Context(), export.Options{
				Run: run, Target: cfg.Export.Target, States: want, DryRun: dryRun, RetryPending: retryPending, Record: record, Now: d.Now, Log: d.Stderr,
			})
			// An interrupted export still reports what it did before
			// stopping; its index records those documents and tickets.
			interrupted := errors.Is(err, context.Canceled)
			// export.Run returns the cancellation alone only when saving
			// the index did not fail (a failed save is joined to it), and
			// then every reported item is in the index. With no items,
			// there is nothing it could claim to record.
			indexSaved := err == context.Canceled && len(res.Items) > 0 && run.Exists(storage.ExportIndexFile)
			// A failed export still reports what it did before failing.
			if err != nil && !interrupted && len(res.Items) == 0 {
				return err
			}
			if len(res.Items) == 0 {
				if interrupted && err == context.Canceled {
					// Interrupted before the first document (for example
					// while waiting for another export's lock): nothing
					// was written and no index was saved.
					return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted before anything was written: %w", err)}
				}
				if interrupted { // a save failed too, so the index may have changed
					return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted: %w", err)}
				}
				fmt.Fprintf(d.Stdout, "No %s findings to export.\n", orList(want))
				return nil
			}
			tw := tabwriter.NewWriter(d.Stdout, 0, 4, 2, ' ', 0)
			counts := map[export.Action]int{}
			tkt := res.Target == contract.ExportTkt
			for _, it := range res.Items {
				counts[it.Action]++
				where := run.Path(it.File)
				if tkt {
					where = cmp.Or(it.Key, "-")
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Action, where, it.FindingID, it.Fingerprint, it.Title)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			dir := run.Path(res.Dir)
			switch {
			case tkt && dryRun:
				fmt.Fprintf(d.Stdout, "Dry run: would export %d finding(s) to tkt (%s): %d would be created, %d would be reused, %d would be labeled, %d unchanged%s. Nothing was exported.\n",
					len(res.Items)-counts[export.ActionPending], m.Repository.Path, counts[export.ActionWouldCreate], counts[export.ActionWouldReuse], counts[export.ActionWouldLabel], counts[export.ActionUnchanged], tktExtras(counts, export.ActionWouldRecord, "would be recorded"))
			case tkt:
				fmt.Fprintf(d.Stdout, "Exported %d finding(s) to tkt (%s): %d created, %d reused, %d labeled, %d unchanged%s.\n",
					len(res.Items)-counts[export.ActionPending], m.Repository.Path, counts[export.ActionCreated], counts[export.ActionReused], counts[export.ActionLabeled], counts[export.ActionUnchanged], tktExtras(counts, export.ActionRecorded, "recorded"))
			case dryRun:
				fmt.Fprintf(d.Stdout, "Dry run: would export %d finding(s) to %s (%s): %d would be written, %d unchanged. Nothing was written.\n",
					len(res.Items), res.Target, dir, counts[export.ActionWouldWrite], counts[export.ActionUnchanged])
			default:
				fmt.Fprintf(d.Stdout, "Exported %d finding(s) to %s (%s): %d written, %d unchanged.\n",
					len(res.Items), res.Target, dir, counts[export.ActionWrote], counts[export.ActionUnchanged])
			}
			switch {
			case interrupted && !dryRun && indexSaved:
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted; exports so far are recorded in %s: %w", run.Path(storage.ExportIndexFile), err)}
			case interrupted:
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("export interrupted: %w", err)}
			}
			return err
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "audit run ID (default: latest audit run)")
	cmd.Flags().StringSliceVar(&states, "state", []string{string(contract.StateConfirmed)}, "validation states to export, comma-separated (e.g. confirmed,supported_risk)")
	cmd.Flags().BoolVar(&retryPending, "retry-pending", false, "create tickets for findings a failed tkt create left pending (check tkt first: it may have filed them)")
	cmd.Flags().StringSliceVar(&records, "record", nil, "record an existing ticket for a finding, as <finding-id>=<ticket-key> (repeatable, or comma-separated)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be exported without writing files or calling tkt create or edit")
	return cmd
}

// tktExtras counts recorded keys and findings skipped for a pending
// create, when there are any.
func tktExtras(counts map[export.Action]int, recorded export.Action, word string) string {
	s := ""
	if n := counts[recorded]; n > 0 {
		s += fmt.Sprintf(", %d %s", n, word)
	}
	if n := counts[export.ActionPending]; n > 0 {
		s += fmt.Sprintf(", %d skipped (pending)", n)
	}
	return s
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

func printStatus(w io.Writer, run *storage.Run, m *contract.Manifest, status contract.RunStatus, note string, execs []contract.ExecutionResult, verifiedBy []string) {
	r := m.Repository
	fmt.Fprintf(w, "Run:        %s\n", run.ID)
	fmt.Fprintf(w, "Repository: %s\n", r.Path)
	rev := r.SourceRevision
	if r.Branch != "" {
		rev += " (" + r.Branch + ")"
	}
	fmt.Fprintf(w, "Revision:   %s\n", rev)
	if v := m.Verifies; v != nil {
		fmt.Fprintf(w, "Verifies:   %s at %s, %d finding(s)\n", v.Run, v.SourceRevision, len(v.Findings))
	}
	if a := m.Ablation; a != nil {
		fmt.Fprintf(w, "Ablation:   spec %s, sha256 %s, frozen %s\n", a.SpecPath, a.SpecSHA256, a.FrozenAt.Local().Format(time.RFC3339))
	}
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
		if m.Verifies != nil {
			fmt.Fprintf(w, "Outcomes:   %s\n", outcomeSummary(data.Items))
		} else {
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
	}
	if len(verifiedBy) > 0 {
		fmt.Fprintf(w, "Verified by: %s\n", strings.Join(verifiedBy, ", "))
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

// hasUnverified reports whether a verify run has an unverified finding. A
// run that can't be loaded has none to list.
func hasUnverified(run *storage.Run) bool {
	data, err := report.Load(run)
	return err == nil && slices.ContainsFunc(data.Items, func(it report.Item) bool {
		return itemOutcome(it) == contract.OutcomeUnverified
	})
}

// itemOutcome is a finding's outcome in a verify run; a finding with no
// record was not checked.
func itemOutcome(it report.Item) contract.VerifyOutcome {
	if it.Verification == nil {
		return contract.OutcomeUnverified
	}
	return it.Verification.Outcome
}

// outcomeSummary counts a verify run's outcomes, for example
// "1 fixed, 1 still_present", in VerifyOutcome.Enum order.
func outcomeSummary(items []report.Item) string {
	counts := map[contract.VerifyOutcome]int{}
	for _, it := range items {
		counts[itemOutcome(it)]++
	}
	var parts []string
	for _, o := range contract.VerifyOutcome("").Enum() {
		if n := counts[contract.VerifyOutcome(o)]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, o))
		}
	}
	return strings.Join(parts, ", ")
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
