package cost

import (
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
)

// ablationSpec has 2 tasks (caps $1 and $0.25), 3 conditions and 3
// replicates: n = 9 per task, 18 task runs and 18 judge calls.
func ablationSpec() contract.AblationSpec {
	return contract.AblationSpec{
		Replicates: 3,
		Conditions: []contract.AblationCondition{{Name: "A"}, {Name: "B"}, {Name: "C"}},
		Tasks:      []contract.AblationTask{{ID: "t1", MaxBudgetUSD: 1}, {ID: "t2", MaxBudgetUSD: 0.25}},
	}
}

func TestForAblation(t *testing.T) {
	cfg := config.Default() // task_run_usd 0.50, judge_call_usd 0.20, agents.max_budget_usd 3
	for _, tc := range []struct {
		name                   string
		taskEnforced, judgeEnf bool
		tasksLow, tasksHigh    float64
		judgeLow, judgeHigh    float64
		low, high              float64
	}{
		{
			// tasks low: 9×min(0.5,1) + 9×min(0.5,0.25) = 4.5 + 2.25
			// tasks high: 9×1 + 9×0.25; judge: 18×0.2 low, 18×3 high
			name: "both enforce", taskEnforced: true, judgeEnf: true,
			tasksLow: 6.75, tasksHigh: 11.25, judgeLow: 3.60, judgeHigh: 54,
			low: 10.40, high: 65.30,
		},
		{
			// A Kiro judge: its high end falls back to the rate.
			name: "judge does not enforce", taskEnforced: true, judgeEnf: false,
			tasksLow: 6.75, tasksHigh: 11.25, judgeLow: 3.60, judgeHigh: 3.60,
			low: 10.40, high: 14.90,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := ForAblation(cfg, ablationSpec(), tc.taskEnforced, tc.judgeEnf)
			a := e.Ablation
			if e.Kind != KindAblation || e.Model != AblationModelVersion || a == nil {
				t.Fatalf("estimate = %+v", e)
			}
			if a.TaskRuns != 18 || a.JudgeCalls != 18 || a.CanaryUSD != 0.05 {
				t.Errorf("counts = %+v", a)
			}
			for _, c := range []struct {
				name      string
				got, want float64
			}{
				{"tasks low", a.TasksLowUSD, tc.tasksLow}, {"tasks high", a.TasksHighUSD, tc.tasksHigh},
				{"judge low", a.JudgeLowUSD, tc.judgeLow}, {"judge high", a.JudgeHighUSD, tc.judgeHigh},
				{"low", e.LowUSD, tc.low}, {"high", e.HighUSD, tc.high},
			} {
				if !near(c.got, c.want) {
					t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
				}
			}
			if a.TaskEnforcesBudget != tc.taskEnforced || a.JudgeEnforcesBudget != tc.judgeEnf {
				t.Errorf("enforcement flags = %v %v", a.TaskEnforcesBudget, a.JudgeEnforcesBudget)
			}
			rc := contract.RunCost{Estimate: e, BudgetUSD: 15, Approval: contract.ApprovalUnchecked}
			m := contract.Manifest{Cost: &rc}
			if err := m.Validate(); err != nil && strings.Contains(err.Error(), "cost") {
				t.Errorf("recorded estimate is invalid: %v", err)
			}
		})
	}
}

func TestAblationLines(t *testing.T) {
	e := ForAblation(config.Default(), ablationSpec(), true, false)
	got := strings.Join(Lines(e, 15), "\n")
	for _, want := range []string{
		"cost estimate (ablation, 2 task(s) × 3 conditions × 3 replicates): $10.40 – $14.90",
		"canary", "task runs", "18 × $0.50", "judge", "18 calls × $0.20",
		"budget $15.00 (cost.budget_usd): within budget",
		"task high end: each task's max_budget_usd per execution, enforced",
		"judge high end: the rate; that harness cannot enforce agents.max_budget_usd",
		"probes cost no API spend",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lines lack %q:\n%s", want, got)
		}
	}
}
