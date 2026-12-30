package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/ablate"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/source"
	"github.com/olddognewflex/sift/internal/testutil"
)

// ablateSpec is judge-only; withProbe adds a probe. BASE is replaced by
// the fixture repository's commit.
const ablateSpec = `kind: ablation_spec
schema_version: 1
task_model: claude-haiku-5-5
judge: {harness: claude-code, model: claude-sonnet-5-5}
conditions: [{name: A}, {name: C}]
rule: {compare: [[A, C]]}
tasks:
  - id: t1
    prompt: Do the thing.
    base_revision: BASE
    timeout: 20m
    max_budget_usd: 1
    rubric:
      - {id: works, description: It works., points: 3}
`

const withProbe = `    probes:
      - {name: tests, command: [sh, -c, "go test ./... > out && echo '<ok>'"], base_expect: pass, timeout: 5m}
`

// ablateFixture makes a repository with root and skill instructions and
// writes spec for it, returning the repository and the spec path.
func ablateFixture(t *testing.T, spec string) (repo, path string) {
	t.Helper()
	repo = testutil.GitRepo(t, map[string]string{"AGENTS.md": "# A\n", ".claude/skills/x/SKILL.md": "# X\n", "x.go": "package x\n"})
	st, err := source.Inspect(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(spec, "BASE", st.Commit, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo, path
}

func TestAblatePlan(t *testing.T) {
	e := newCLI(t)
	repo, spec := ablateFixture(t, ablateSpec)
	code, out, errs := e.sift("ablate", "--plan", spec, "--repo", repo)
	if code != ExitOK {
		t.Fatalf("plan: %d %s", code, errs)
	}
	for _, want := range []string{"(nothing runs)", `A keeps 2: [".claude/skills/x/SKILL.md" "AGENTS.md"]`, `C keeps 1: ["AGENTS.md"]`, "No probe commands.", "cost estimate (ablation, 1 task(s) × 2 conditions × 3 replicates)"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	if ids, _ := os.ReadDir(e.runs); len(ids) != 0 {
		t.Errorf("--plan created %d run(s)", len(ids))
	}

	repo, spec = ablateFixture(t, ablateSpec+withProbe)
	code, out, errs = e.sift("ablate", "--plan", spec, "--repo", repo)
	if runtime.GOOS != "darwin" {
		if code == ExitOK || !strings.Contains(errs, "run only on macOS") {
			t.Errorf("probes off macOS: %d %s", code, errs)
		}
		return
	}
	if code != ExitOK || !strings.Contains(out, `t1/tests (expect pass on the base): ["sh","-c","go test ./... > out && echo '<ok>'"]`) {
		t.Errorf("plan with probes: %d\n%s\n%s", code, out, errs)
	}
}

func TestAblateFreezesSpec(t *testing.T) {
	e := newCLI(t)
	spec, extra := ablateSpec, []string{}
	if runtime.GOOS == "darwin" {
		spec, extra = ablateSpec+withProbe, []string{"--allow-exec"}
	}
	repo, path := ablateFixture(t, spec)
	if runtime.GOOS == "darwin" {
		code, _, errs := e.sift("ablate", path, "--repo", repo, "--yes")
		if code != ExitError || !strings.Contains(errs, "--allow-exec") {
			t.Fatalf("without --allow-exec: %d %s", code, errs)
		}
	}
	// $24.05 high (1 task × 2 conditions × 3 replicates, caps in the
	// high end) is over the $15 budget: refused unattended without --yes.
	code, _, errs := e.sift(append([]string{"ablate", path, "--repo", repo}, extra...)...)
	if code != ExitError || !strings.Contains(errs, "exceeds the run budget") {
		t.Fatalf("over budget without --yes: %d %s", code, errs)
	}
	if ids, _ := os.ReadDir(e.runs); len(ids) != 0 {
		t.Errorf("refused run left %d run(s)", len(ids))
	}
	code, out, errs := e.sift(append([]string{"ablate", path, "--repo", repo, "--yes"}, extra...)...)
	if code != ExitOK || !strings.Contains(out, "sha256 ") || !strings.Contains(out, "ablation/spec.yaml") || !strings.Contains(errs, "cost estimate (ablation") {
		t.Fatalf("ablate: %d\n%s\n%s", code, out, errs)
	}
	code, out, errs = e.sift("status")
	if code != ExitOK || !strings.Contains(out, "Ablation:   spec ablation/spec.yaml, sha256 ") {
		t.Fatalf("status: %d\n%s\n%s", code, out, errs)
	}
	// Audit-only commands refuse the ablation run instead of reporting
	// "no findings" or writing audit reports into it.
	id := strings.Fields(out)[1]
	for _, args := range [][]string{
		{"findings"}, {"report"}, {"report", "--regenerate"}, {"export", "--run", id}, {"verify", e.repo, "--run", id},
	} {
		code, _, errs := e.sift(args...)
		if code == ExitOK || !strings.Contains(errs, "is an ablation run") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	if _, err := os.Stat(filepath.Join(e.runs, id, "report")); err == nil {
		t.Error("report --regenerate wrote into the ablation run")
	}
}

func TestArgvJSONIsVerbatim(t *testing.T) {
	got := argvJSON([]string{"sh", "-c", "a && b > f < g", "tab\there", "\x1b[31m"})
	want := `["sh","-c","a && b > f < g","tab\there","\u001b[31m"]`
	if got != want {
		t.Errorf("argvJSON = %s, want %s", got, want)
	}
}

// Repository- and spec-controlled strings cannot drive the terminal or
// forge lines in the plan.
func TestPrintPlanQuotesUntrustedStrings(t *testing.T) {
	const evil = "x\x1b[2J\nforged"
	p := &ablate.Plan{
		Spec: contract.AblationSpec{
			TaskModel:  "m" + evil,
			Judge:      contract.AblationJudge{Harness: "claude-code", Model: "j" + evil},
			Conditions: []contract.AblationCondition{{Name: "A"}},
		},
		Repo:  source.State{Root: "/r" + evil},
		Bases: []ablate.Base{{Revision: "abc", Kept: map[string][]string{"A": {evil + "/AGENTS.md"}}, Skipped: []string{`"s" (symlink_not_exported)`}}},
	}
	var buf strings.Builder
	printPlan(&buf, p, 0)
	out := buf.String()
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\nforged") {
		t.Errorf("plan prints raw control characters:\n%q", out)
	}
	for _, want := range []string{`"/rx\x1b[2J\nforged"`, `"mx\x1b[2J\nforged"`, `"jx\x1b[2J\nforged"`, `A keeps 1: ["x\x1b[2J\nforged/AGENTS.md"]`} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %s:\n%s", want, out)
		}
	}
}

func TestAblateInterruptedBeforeRunExits130(t *testing.T) {
	e := newCLI(t)
	spec := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(spec, []byte(ablateSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errb bytes.Buffer
	d := Deps{Stdout: &out, Stderr: &errb, Version: "test"}
	code := Execute(ctx, d, []string{"--config", e.cfgPath, "ablate", spec, "--repo", e.repo, "--allow-exec"})
	if code != ExitInterrupted || !strings.Contains(errb.String(), "ablate interrupted before a run was created") {
		t.Fatalf("exit %d\n%s", code, errb.String())
	}
	if runs, _ := filepath.Glob(filepath.Join(e.runs, "*")); len(runs) != 0 {
		t.Errorf("no run should exist, found %v", runs)
	}
}
