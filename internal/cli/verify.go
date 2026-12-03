package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/olddognewflex/sift/internal/audit"
	"github.com/olddognewflex/sift/internal/report"
)

func verifyCmd(d Deps, load loader) *cobra.Command {
	var flags runFlags
	var runID string
	var findingIDs idList
	cmd := &cobra.Command{
		Use:   "verify [<path>]",
		Short: "Re-check an audit run's established findings at the current revision",
		Long: `Re-checks the confirmed and supported_risk findings of an audit run against
the repository's current revision, in a new verify run linked to the audit
(ADR 0006). Each finding gets an outcome: fixed, still_present, cannot_tell,
or unverified. The audit run is only read.

By default verify checks the latest audit run (--run picks another) and every
confirmed or supported_risk finding in it (--finding narrows the selection;
repeat it or separate IDs with commas). The repository defaults to the path
the audit recorded; pass <path> if the repository has moved. It must contain
the audited commit.

Before any agent runs, Sift prints a cost estimate. If its high end exceeds
cost.budget_usd, verify asks for confirmation when stdin and stderr are both
terminals; otherwise it refuses (exit 1, no run created) unless --yes is
given.

Exit status: 0 completed, 2 partial (some findings could not be verified),
130 interrupted, 1 failed (no finding could be verified), could not start,
or refused.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// An empty --run (say, an unset "$AUDIT_ID") would fall back to
			// the latest audit in the store, which may belong to another
			// repository; only omitting the flag selects the latest.
			if cmd.Flags().Changed("run") && strings.TrimSpace(runID) == "" {
				return errors.New("--run needs a run ID; omit it to verify the latest audit run")
			}
			// Dropping an empty ID could leave the selection empty, which
			// means every finding: more spend than was asked for.
			if slices.Contains(findingIDs, "") {
				return errors.New("--finding needs a finding ID; omit it to verify every confirmed or supported_risk finding")
			}
			cfg, store, err := load()
			if err != nil {
				return err
			}
			h, err := flags.apply(d, &cfg)
			if err != nil {
				return err
			}
			var repo string
			if len(args) == 1 {
				repo = args[0]
			}
			res, err := audit.Verify(cmd.Context(), audit.VerifyOptions{
				Options: audit.Options{
					RepoPath: repo, Config: cfg, Harness: h, Store: store,
					SiftVersion: d.Version, Log: d.Stderr, Now: d.Now,
					Preflight: spendGate(d, cfg.Cost.BudgetUSD, flags.yes),
				},
				RunID: runID, Findings: findingIDs,
			})
			if res != nil {
				var extra []string
				if v := res.Manifest.Verifies; v != nil {
					extra = append(extra, fmt.Sprintf("Verifies: %s (%d finding(s))", v.Run, len(v.Findings)))
				}
				if data, lerr := report.Load(res.Run); lerr == nil && len(data.Items) > 0 {
					extra = append(extra, "Outcomes: "+outcomeSummary(data.Items))
				}
				printRunSummary(d.Stdout, res, extra)
			}
			return runExit(cmd.Context(), "verify", res, err)
		},
	}
	cmd.Flags().StringVar(&runID, "run", "", "audit run to verify (default: the latest audit run)")
	cmd.Flags().Var(&findingIDs, "finding", "finding ID to verify; repeatable or comma-separated (default: every confirmed and supported_risk finding)")
	flags.register(cmd)
	return cmd
}

// idList is a repeatable, comma-separated flag of IDs. Unlike pflag's
// string slice it trims each ID and keeps empty ones, so that "" or "a,,b"
// can be refused instead of silently dropped.
type idList []string

func (l *idList) String() string { return strings.Join(*l, ",") }
func (l *idList) Type() string   { return "ID" }

func (l *idList) Set(v string) error {
	for _, id := range strings.Split(v, ",") {
		*l = append(*l, strings.TrimSpace(id))
	}
	return nil
}
