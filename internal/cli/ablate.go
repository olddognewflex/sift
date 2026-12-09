package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/olddognewflex/sift/internal/ablate"
)

func ablateCmd(d Deps, load loader) *cobra.Command {
	var repo string
	var allowExec bool
	cmd := &cobra.Command{
		Use:   "ablate <spec>",
		Short: "Experimental: freeze an instruction ablation spec into a new run",
		Long: `Experimental (ADR 0009). Validates the ablation spec, creates a run, and
freezes the spec into it: the exact bytes are copied to ablation/spec.yaml
and their SHA-256 is recorded in the manifest before anything executes.
Later stages read only that frozen copy, so editing the original file
changes nothing for the run.

A spec with probe commands needs --allow-exec, the explicit consent to run
repository code. The tasks' base revisions belong to the repository
--repo names (default: the current directory).

Replicates, grading and the scorecard are not implemented yet: the run
stops after the freeze, and no agent or probe runs.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, store, err := load()
			if err != nil {
				return err
			}
			res, err := ablate.Start(cmd.Context(), ablate.Options{
				SpecPath: args[0], RepoPath: repo, Config: cfg, Store: store,
				AllowExec: allowExec, SiftVersion: d.Version, Now: d.Now,
			})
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
	return cmd
}
