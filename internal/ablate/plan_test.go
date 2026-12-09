package ablate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/source"
	"github.com/olddognewflex/sift/internal/testutil"
)

func TestPrepareKeepsFilesPerCondition(t *testing.T) {
	opts, commit := fixture(t, validSpec, instructionFiles)
	p, err := Prepare(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Bases) != 1 || p.Bases[0].Revision != commit {
		t.Fatalf("bases = %+v", p.Bases)
	}
	kept := p.Bases[0].Kept
	want := map[string][]string{
		"A": {".claude/skills/fix/SKILL.md", ".cursor/rules/style.md", "AGENTS.md", "docs/design/architecture.md", "internal/AGENTS.md"},
		"B": {"AGENTS.md", "docs/design/architecture.md", "internal/AGENTS.md"},
		"C": {"AGENTS.md"},
	}
	for name, files := range want {
		if !slices.Equal(kept[name], files) {
			t.Errorf("%s keeps %v, want %v", name, kept[name], files)
		}
	}
	if p.Estimate.Kind != "ablation" || p.Estimate.Ablation.TaskRuns != 9 {
		t.Errorf("estimate = %+v", p.Estimate)
	}
}

func TestPrepareGlobConditions(t *testing.T) {
	spec := validSpec + `conditions:
  - name: A
  - name: docs
    keep: ["docs/**", AGENTS.md]
  - name: none
    keep: []
rule:
  compare: [[A, docs], [docs, none]]
`
	opts, _ := fixture(t, spec, instructionFiles)
	p, err := Prepare(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	kept := p.Bases[0].Kept
	if !slices.Equal(kept["docs"], []string{"AGENTS.md", "docs/design/architecture.md"}) || len(kept["none"]) != 0 {
		t.Errorf("kept = %v", kept)
	}
}

func TestPrepareRejects(t *testing.T) {
	globs := func(conditions, compare string) string {
		return validSpec + "conditions:\n" + conditions + "rule:\n  compare: " + compare + "\n"
	}
	tests := []struct {
		name, spec, goos, want string
		files                  map[string]string
	}{
		{name: "compare pair not strictly containing",
			spec: globs("  - name: A\n  - name: skills\n    keep: [\".claude/**\"]\n  - name: root\n    keep: [AGENTS.md]\n", "[[skills, root]]"),
			want: "compare [skills, root]: skills's 1 instruction file(s) do not strictly contain root's 1"},
		{name: "larger set missing a file of the smaller",
			spec: globs("  - name: A\n  - name: big\n    keep: [\".claude/**\", \"docs/**\"]\n  - name: root\n    keep: [AGENTS.md]\n", "[[big, root]]"),
			want: "compare [big, root]: big's 2 instruction file(s) do not strictly contain root's 1"},
		{name: "kind pair equal on this base",
			files: map[string]string{"AGENTS.md": "# A\n", "x.go": "package x\n"},
			spec:  validSpec, want: "conditions A and B keep the same 1 instruction file(s)"},
		{name: "unmatched glob",
			spec: globs("  - name: A\n  - name: D\n    keep: [\"missing/**\"]\n", "[[A, D]]"),
			want: `keep glob "missing/**" matches no inventoried instruction file`},
		{name: "missing revision",
			spec: strings.ReplaceAll(validSpec, fakeCommit, "fedcba9876543210fedcba9876543210fedcba98"),
			want: "does not contain commit"},
		{name: "probes off macOS", spec: validSpec, goos: "linux", want: "run only on macOS"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := tt.files
			if files == nil {
				files = instructionFiles
			}
			opts, _ := fixture(t, tt.spec, files)
			if tt.goos != "" {
				opts.GOOS = tt.goos
			}
			_, err := Prepare(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Prepare error = %v, want %q", err, tt.want)
			}
			if tt.name == "missing revision" && !errors.Is(err, source.ErrMissingCommit) {
				t.Errorf("error does not wrap ErrMissingCommit: %v", err)
			}
		})
	}
}

// A Kiro judge cannot enforce a per-execution budget (ADR 0005), so
// the high end prices its calls at the rate, not the cap.
func TestPrepareKiroJudgeEnforcement(t *testing.T) {
	spec := strings.Replace(validSpec, "  harness: claude-code\n", "  harness: kiro\n", 1)
	if spec == validSpec {
		t.Fatal("fixture no longer names a claude-code judge")
	}
	opts, _ := fixture(t, spec, instructionFiles)
	p, err := Prepare(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	a := p.Estimate.Ablation
	if !a.TaskEnforcesBudget || a.JudgeEnforcesBudget {
		t.Errorf("enforcement = task %v judge %v, want true false", a.TaskEnforcesBudget, a.JudgeEnforcesBudget)
	}
	claude, err := Prepare(context.Background(), func() Options { o, _ := fixture(t, validSpec, instructionFiles); return o }())
	if err != nil {
		t.Fatal(err)
	}
	if p.Estimate.HighUSD >= claude.Estimate.HighUSD {
		t.Errorf("kiro judge high %v not below claude-code judge high %v", p.Estimate.HighUSD, claude.Estimate.HighUSD)
	}
}

// A judge-only spec runs anywhere.
func TestPrepareJudgeOnlyOffMacOS(t *testing.T) {
	judgeOnly := validSpec[:strings.Index(validSpec, "    probes:")]
	judgeOnly = strings.Replace(judgeOnly, "        probe: tests\n", "", 1)
	opts, _ := fixture(t, judgeOnly, instructionFiles)
	opts.GOOS = "linux"
	if _, err := Prepare(context.Background(), opts); err != nil {
		t.Fatal(err)
	}
}

func TestStartBudgetGate(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		opts, _ := fixture(t, validSpec, instructionFiles)
		opts.Preflight = func(context.Context, contract.CostEstimate) (contract.CostApproval, error) {
			return "", errors.New("not confirmed")
		}
		if _, err := Start(context.Background(), opts); err == nil || !strings.Contains(err.Error(), "not confirmed") {
			t.Fatalf("Start = %v", err)
		}
		if ids, _ := opts.Store.List(); len(ids) != 0 {
			t.Errorf("refused run left %v", ids)
		}
	})
	t.Run("approved", func(t *testing.T) {
		opts, _ := fixture(t, validSpec, instructionFiles)
		opts.Preflight = func(context.Context, contract.CostEstimate) (contract.CostApproval, error) {
			return contract.ApprovalYesFlag, nil
		}
		res, err := Start(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := res.Run.Manifest()
		if m.Cost.Approval != contract.ApprovalYesFlag || m.Cost.Estimate.HighUSD != 40.55 {
			t.Errorf("cost = %+v", m.Cost)
		}
	})
	t.Run("within budget", func(t *testing.T) {
		opts, _ := fixture(t, validSpec, instructionFiles)
		opts.Config.Cost.BudgetUSD = 100
		opts.Preflight = func(context.Context, contract.CostEstimate) (contract.CostApproval, error) {
			t.Error("Preflight called within budget")
			return "", nil
		}
		res, err := Start(context.Background(), opts)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := res.Run.Manifest()
		if m.Cost.Approval != contract.ApprovalWithinBudget {
			t.Errorf("approval = %s", m.Cost.Approval)
		}
	})
}

// A symlinked instruction file is not exported, so a keep glob naming it
// matches nothing; the error says why.
func TestPrepareNamesSkippedInstructionPaths(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	spec := validSpec + "conditions:\n  - name: A\n  - name: claude\n    keep: [CLAUDE.md]\nrule:\n  compare: [[A, claude]]\n"
	opts, commit := fixture(t, spec, instructionFiles)
	if err := os.Symlink("AGENTS.md", filepath.Join(opts.RepoPath, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, opts.RepoPath, "add", "CLAUDE.md")
	testutil.Git(t, opts.RepoPath, "commit", "-qm", "link")
	head := strings.TrimSpace(testutil.Git(t, opts.RepoPath, "rev-parse", "HEAD"))
	data, _ := os.ReadFile(opts.SpecPath)
	if err := os.WriteFile(opts.SpecPath, []byte(strings.ReplaceAll(string(data), commit, head)), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Prepare(context.Background(), opts)
	if err == nil || !strings.Contains(err.Error(), `not inventoried: "CLAUDE.md"`) {
		t.Fatalf("Prepare error = %v", err)
	}
}

// Skipped paths come from the repository; they are quoted as inventory
// warnings are, in Base.Skipped and in the unmatched-glob error.
func TestConditionsQuoteSkippedPaths(t *testing.T) {
	keep := []string{"CLAUDE.md"}
	spec := contract.AblationSpec{Conditions: []contract.AblationCondition{{Name: "claude", Keep: &keep}}}
	inv := contract.InstructionInventory{Skipped: []contract.InventorySkip{{Path: "x\x1b[2J\n/CLAUDE.md", Reason: contract.SkipSymlinkNotExported}}}
	b, err := conditionsAt(spec, strings.Repeat("a", 40), inv)
	want := `"x\x1b[2J\n/CLAUDE.md" (symlink_not_exported)`
	if len(b.Skipped) != 1 || b.Skipped[0] != want {
		t.Errorf("Skipped = %q, want [%s]", b.Skipped, want)
	}
	if err == nil || !strings.Contains(err.Error(), "not inventoried: "+want) || strings.ContainsAny(err.Error(), "\x1b\n") {
		t.Errorf("error = %q", err)
	}
}
