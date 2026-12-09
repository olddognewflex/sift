package cost

import (
	"fmt"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
)

// Ablation estimates (ADR 0009 §9).
const (
	KindAblation = "ablation"
	// AblationModelVersion identifies the formula ForAblation computes.
	AblationModelVersion = "ablation/v1"
	// CanaryUSD is the fixed --max-budget-usd of the per-run canary call.
	CanaryUSD = 0.05
	// judgeAgent names the judge's limits in agents.overrides.
	judgeAgent = "judge"
)

// ForAblation estimates an ablation run (model ablation/v1):
//
//	n     = conditions × replicates                  (per task)
//	low   = canary + Σ over tasks t: n × min(task_run_usd, cap(t))
//	              + tasks × n × min(judge_call_usd, cap(judge))
//	high  = canary + Σ over tasks t: n × ceil(t) + tasks × n × ceil(judge)
//	ceil  = the cap if that role's harness enforces budgets, else the rate
//
// cap(t) is the task's max_budget_usd and cap(judge) the judge's
// effective agents.max_budget_usd. Unlike ForAudit, high uses the caps
// where they are enforced: the per-execution guard reserves each cap
// while the execution runs, so a lower ceiling would refuse the last
// executions. Probes cost no API spend.
func ForAblation(cfg config.Config, spec contract.AblationSpec, taskEnforced, judgeEnforced bool) contract.CostEstimate {
	r := cfg.Cost.Rates
	n := len(spec.Conditions) * int(spec.Replicates)
	runs := len(spec.Tasks) * n
	_, _, judgeCap := cfg.Limits(judgeAgent)
	a := &contract.AblationCostEstimate{
		Tasks: len(spec.Tasks), Conditions: len(spec.Conditions), Replicates: int(spec.Replicates),
		TaskRuns: runs, JudgeCalls: runs, CanaryUSD: CanaryUSD,
		TaskEnforcesBudget: taskEnforced, JudgeEnforcesBudget: judgeEnforced,
	}
	var low, high float64
	for _, t := range spec.Tasks {
		low += float64(n) * min(r.TaskRunUSD, t.MaxBudgetUSD)
		high += float64(n) * ceiling(r.TaskRunUSD, t.MaxBudgetUSD, taskEnforced)
	}
	a.TasksLowUSD, a.TasksHighUSD = cents(low), cents(high)
	a.JudgeLowUSD = cents(float64(runs) * min(r.JudgeCallUSD, judgeCap))
	a.JudgeHighUSD = cents(float64(runs) * ceiling(r.JudgeCallUSD, judgeCap, judgeEnforced))
	e := base(cfg, KindAblation, taskEnforced && judgeEnforced)
	e.Model, e.Ablation = AblationModelVersion, a
	e.Rates.TaskRunUSD, e.Rates.JudgeCallUSD = r.TaskRunUSD, r.JudgeCallUSD
	e.LowUSD = cents(CanaryUSD + a.TasksLowUSD + a.JudgeLowUSD)
	e.HighUSD = cents(CanaryUSD + a.TasksHighUSD + a.JudgeHighUSD)
	return e
}

// ablationLines renders an ablation estimate for LinesFor.
func ablationLines(est contract.CostEstimate, budget float64, budgetKey string) []string {
	a := est.Ablation
	lines := []string{fmt.Sprintf("cost estimate (ablation, %d task(s) × %d conditions × %d replicates): %s",
		a.Tasks, a.Conditions, a.Replicates, USDRange(est.LowUSD, est.HighUSD))}
	row := func(label, detail, amount string) {
		lines = append(lines, fmt.Sprintf("  %-10s %-22s %s", label, detail, amount))
	}
	row("canary", "fixed cap", usd(a.CanaryUSD))
	row("task runs", fmt.Sprintf("%d × %s", a.TaskRuns, rate(est.Rates.TaskRunUSD)), USDRange(a.TasksLowUSD, a.TasksHighUSD))
	row("judge", fmt.Sprintf("%d calls × %s", a.JudgeCalls, rate(est.Rates.JudgeCallUSD)), USDRange(a.JudgeLowUSD, a.JudgeHighUSD))
	lines = append(lines, budgetLine(est, budget, budgetKey))
	for _, r := range []struct {
		role, limit string
		enforced    bool
	}{{"task", "each task's max_budget_usd", a.TaskEnforcesBudget}, {"judge", "agents.max_budget_usd", a.JudgeEnforcesBudget}} {
		if r.enforced {
			lines = append(lines, fmt.Sprintf("  %s high end: %s per execution, enforced by the harness", r.role, r.limit))
		} else {
			lines = append(lines, fmt.Sprintf("  %s high end: the rate; that harness cannot enforce %s, so this estimate is the only spend guard", r.role, r.limit))
		}
	}
	return append(lines, "  configured rates, not a quote; probes cost no API spend")
}

func ceiling(rate, limit float64, enforced bool) float64 {
	if enforced {
		return limit
	}
	return rate
}
