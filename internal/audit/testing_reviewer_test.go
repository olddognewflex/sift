package audit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/testutil"
)

// The testing reviewer needs no special input: enabled, it gets
// discovery's critical paths and its findings are validated like others.
func TestTestingReviewer(t *testing.T) {
	e := newEnv(t)
	e.cfg.Audit.Reviewers = append(e.cfg.Audit.Reviewers, "testing")
	e.h.Responders["testing"] = func(harness.Request, int) (json.RawMessage, error) {
		return json.Marshal(contract.ReviewReport{
			Findings: []contract.FindingDraft{{
				Title: "Max is never tested", Claim: "no test calls Max", TriggeringConditions: "Max is changed", ExpectedImpact: "a wrong maximum goes unnoticed",
				Severity: contract.SeverityMedium, Confidence: contract.ConfidenceHigh, Remediation: "test Max", VerificationCriteria: "the test fails when Max is wrong",
				Locations: []contract.Location{{Path: "stats.go", StartLine: 4, EndLine: 4}},
				Evidence:  []contract.Evidence{{Kind: contract.EvidenceSource, Description: "searched for Max( in every file; no _test.go file exists", Path: "stats.go", StartLine: 4, EndLine: 4, Excerpt: "func Max(xs []float64) float64 {"}},
			}},
			Strengths: []contract.Strength{}, ReviewedScope: []string{"stats.go"}, UnreviewedScope: []string{}, Limitations: []string{},
		})
	}
	e.h.Responders["pruv"] = func(req harness.Request, call int) (json.RawMessage, error) {
		if testutil.FindingID(req) == "TEST-001" {
			return json.Marshal(testutil.Decision(contract.VerdictAccept, contract.ClassRisk))
		}
		return testutil.Pruv(req, call)
	}
	res, err := e.run(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifest.Status != contract.RunCompleted {
		t.Fatalf("status = %s, warnings %v", res.Manifest.Status, res.Manifest.Warnings)
	}
	if got := states(t, res.Run)["TEST-001"]; got != contract.StateSupportedRisk {
		t.Errorf("TEST-001 = %q, want supported_risk", got)
	}
	var plan contract.ReviewPlan
	if err := res.Run.ReadJSON("artifacts/review-plan.json", &plan); err != nil {
		t.Fatal(err)
	}
	last := plan.Tasks[len(plan.Tasks)-1]
	if last.ID != "review-testing" || last.Category != contract.CategoryTesting || len(last.Focus) == 0 {
		t.Fatalf("task = %+v, want review-testing with discovery's critical paths as focus", last)
	}
	// Discovery's JSON holds the critical paths too, so check the section.
	focus := "## Focus areas identified by discovery\n\n- " + strings.Join(last.Focus, "\n- ") + "\n\n"
	asked := false
	for _, c := range e.h.Calls() {
		if c.Agent != "testing" {
			continue
		}
		asked = true
		if !strings.Contains(c.Prompt, focus) || strings.Contains(c.Prompt, "## Instruction inventory") {
			t.Errorf("the prompt needs the focus areas and no inventory:\n%s", c.Prompt)
		}
	}
	if !asked {
		t.Error("the testing agent never ran")
	}
}
