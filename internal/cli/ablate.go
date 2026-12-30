package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/olddognewflex/sift/internal/ablate"
	"github.com/olddognewflex/sift/internal/cost"
)

func ablateCmd(d Deps, load loader) *cobra.Command {
	var repo string
	var allowExec, plan, yes bool
	cmd := &cobra.Command{
		Use:   "ablate <spec>",
		Short: "Experimental: plan or freeze an instruction ablation experiment",
		Long: `Experimental (ADR 0009). Checks the ablation spec against the repository
--repo names (default: the current directory): for each task's base
revision, the commit exists, every keep glob matches an inventoried
instruction file, the conditions keep different files, and in each compare
pair the larger condition's files strictly contain the smaller's. A spec
with probe commands is refused on any platform but macOS.

--plan prints the cost estimate, the instruction files each condition
keeps, and every probe command verbatim, then stops. Nothing runs and no
run is created.

Otherwise sift ablate prints the estimate and applies the cost.budget_usd
gate as audit does (a prompt on a terminal, else --yes or refusal), then
creates a run and freezes the spec: its exact bytes are copied to
ablation/spec.yaml and their SHA-256 recorded in the manifest before
anything executes. Later stages read only that copy. A spec with probe
commands needs --allow-exec, the explicit consent to run repository code.

Replicates, grading and the scorecard are not implemented yet: the run
stops after the freeze, and no agent or probe runs.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, store, err := load()
			if err != nil {
				return err
			}
			opts := ablate.Options{
				SpecPath: args[0], RepoPath: repo, Config: cfg, Store: store,
				AllowExec: allowExec, SiftVersion: d.Version, Now: d.Now,
			}
			if plan {
				p, err := ablate.Prepare(cmd.Context(), opts)
				if err != nil {
					return err
				}
				printPlan(d.Stdout, p, cfg.Cost.BudgetUSD)
				return nil
			}
			opts.Log = d.Stderr
			opts.Preflight = spendGate(d, cfg.Cost.BudgetUSD, yes)
			res, err := ablate.Start(cmd.Context(), opts)
			if res != nil {
				a := res.Manifest.Ablation
				fmt.Fprintf(d.Stdout, "Run:     %s\nStatus:  %s\nSpec:    %s (sha256 %s)\nDetails: sift status --run %s\n",
					res.Run.ID, res.Manifest.Status, res.Run.Path(a.SpecPath), a.SpecSHA256, res.Run.ID)
			}
			if err != nil && res == nil && cmd.Context().Err() != nil {
				return &ExitCodeError{ExitInterrupted, fmt.Errorf("ablate interrupted before a run was created: %w", err)}
			}
			return err
		},
	}
	cmd.Flags().StringVar(&repo, "repo", ".", "repository the spec's base revisions belong to")
	cmd.Flags().BoolVar(&allowExec, "allow-exec", false, "allow the spec's probe commands to run repository code")
	cmd.Flags().BoolVar(&plan, "plan", false, "print the estimate, conditions and probe commands; run nothing")
	cmd.Flags().BoolVar(&yes, "yes", false, "proceed without confirmation when the cost estimate exceeds cost.budget_usd")
	return cmd
}

// printPlan prints what sift ablate --plan reports. Probe commands are
// shown as JSON arrays: the exact argument vectors, with no shell and no
// HTML escaping, so the listing is byte-for-byte what will run. Strings
// the repository or spec controls are quoted (%q, as inventory warnings
// are), so none can drive the terminal.
func printPlan(w io.Writer, p *ablate.Plan, budget float64) {
	s := p.Spec
	fmt.Fprintf(w, "Ablation plan for %q (nothing runs)\n", p.Repo.Root)
	fmt.Fprintf(w, "Task model %q; judge %q on %s\n\n", s.TaskModel, s.Judge.Model, s.Judge.Harness)
	for _, b := range p.Bases {
		fmt.Fprintf(w, "Base %s: %d instruction file(s)\n", b.Revision, b.Instructions)
		for _, c := range s.Conditions {
			kept := b.Kept[c.Name]
			fmt.Fprintf(w, "  %s keeps %d: %q\n", c.Name, len(kept), kept)
		}
		for _, sk := range b.Skipped {
			fmt.Fprintf(w, "  not inventoried: %s\n", sk)
		}
	}
	fmt.Fprintln(w)
	probes := false
	for _, t := range s.Tasks {
		for _, pr := range t.Probes {
			if !probes {
				fmt.Fprintln(w, "Probe commands (run by Sift in a sandbox; they need --allow-exec):")
				probes = true
			}
			fmt.Fprintf(w, "  %s/%s (expect %s on the base): %s\n", t.ID, pr.Name, pr.BaseExpect, argvJSON(pr.Command))
		}
		if len(t.Probes) > 0 && (len(t.ProbeEnv) > 0 || len(t.CachePaths) > 0) {
			fmt.Fprintf(w, "  %s: env %s; read-only paths %s\n", t.ID, argvJSON(t.ProbeEnv), argvJSON(t.CachePaths))
		}
	}
	if !probes {
		fmt.Fprintln(w, "No probe commands.")
	}
	fmt.Fprintln(w)
	for _, line := range cost.Lines(p.Estimate, budget) {
		fmt.Fprintln(w, line)
	}
}

// argvJSON renders a string list as a JSON array without HTML escaping
// (json.Marshal would turn & < > into \u0026 and so on). Control
// characters stay escaped, so nothing can drive the terminal.
func argvJSON(v []string) string {
	if v == nil {
		v = []string{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(buf.String(), "\n")
}
