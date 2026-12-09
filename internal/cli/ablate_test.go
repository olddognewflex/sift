package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ablateSpec = `kind: ablation_spec
schema_version: 1
task_model: claude-haiku-5-5
judge: {harness: claude-code, model: claude-sonnet-5-5}
tasks:
  - id: t1
    prompt: Do the thing.
    base_revision: 0123456789abcdef0123456789abcdef01234567
    timeout: 20m
    max_budget_usd: 1
    rubric:
      - {id: works, description: It works., points: 3, probe: tests}
    probes:
      - {name: tests, command: [go, test, ./...], base_expect: pass, timeout: 5m}
`

func TestAblateFreezesSpec(t *testing.T) {
	e := newCLI(t)
	spec := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(spec, []byte(ablateSpec), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errs := e.sift("ablate", spec, "--repo", e.repo)
	if code != ExitError || !strings.Contains(errs, "--allow-exec") {
		t.Fatalf("without --allow-exec: %d %s", code, errs)
	}
	code, out, errs := e.sift("ablate", spec, "--repo", e.repo, "--allow-exec")
	if code != ExitOK || !strings.Contains(out, "sha256 ") || !strings.Contains(out, "ablation/spec.yaml") {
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
	if e.runDirHas(id, "report") {
		t.Error("report --regenerate wrote into the ablation run")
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

func (e *cliEnv) runDirHas(id, rel string) bool {
	_, err := os.Stat(filepath.Join(e.runs, id, rel))
	return err == nil
}
