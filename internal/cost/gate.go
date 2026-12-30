package cost

import (
	"context"
	"fmt"

	"github.com/olddognewflex/sift/internal/contract"
)

// Approver approves an estimate over cost.budget_usd (ADR 0007). It must
// return ApprovalYesFlag or ApprovalPrompt, or an error to refuse.
type Approver func(context.Context, contract.CostEstimate) (contract.CostApproval, error)

// Gate checks est against budget, the one ADR 0007 budget gate shared by
// audit, verify and ablate. Only an over-budget estimate goes to approve,
// which must approve it explicitly; if approve is nil, the run proceeds
// and is recorded as unchecked. budget 0 means no budget.
func Gate(ctx context.Context, est contract.CostEstimate, budget float64, approve Approver) (*contract.RunCost, error) {
	var approval contract.CostApproval
	switch {
	case budget == 0:
		approval = contract.ApprovalNoBudget
	case !OverBudget(est, budget):
		approval = contract.ApprovalWithinBudget
	case approve == nil:
		approval = contract.ApprovalUnchecked
	default:
		var err error
		if approval, err = approve(ctx, est); err != nil {
			return nil, err
		}
		if approval != contract.ApprovalYesFlag && approval != contract.ApprovalPrompt {
			return nil, fmt.Errorf("cost preflight returned approval %q for an over-budget run; want %s or %s", approval, contract.ApprovalYesFlag, contract.ApprovalPrompt)
		}
	}
	return &contract.RunCost{Estimate: est, BudgetUSD: budget, Approval: approval}, nil
}
