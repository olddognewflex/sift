package audit

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
	"github.com/olddognewflex/sift/internal/testutil"
)

const agentsMD = "# Notes\nMax lives in stats/max.go.\nThe module is example.com/stats.\n"

// enforceable is INST-003: a rule a linter could check, which Pruv sends
// for investigation.
func enforceable() contract.FindingDraft {
	return contract.FindingDraft{
		Title: "Max's loop rule could be a lint", Claim: "c", TriggeringConditions: "every session", ExpectedImpact: "drift",
		Severity: contract.SeverityLow, Confidence: contract.ConfidenceMedium, Remediation: "add the rule", VerificationCriteria: "lint fails",
		Locations: []contract.Location{{Path: "AGENTS.md", StartLine: 1, EndLine: 1}},
		Evidence: []contract.Evidence{
			{Kind: contract.EvidenceSource, Cites: contract.CitesInstruction, Description: "the heading", Path: "AGENTS.md", StartLine: 1, EndLine: 1, Excerpt: "# Notes"},
			{Kind: contract.EvidenceSource, Cites: contract.CitesCode, Description: "the loop", Path: "stats.go", StartLine: 6, EndLine: 6, Excerpt: "for i := 1; i < len(xs)-1; i++ {"},
		},
		Instruction: &contract.InstructionClaim{Class: contract.InstructionEnforceable, Mechanism: contract.MechanismLint, Sketch: "ruleguard:\n  m.Match(`for $i := 1; $_; $_ {}`)"},
	}
}

// instructionsReview has a contradicted claim with real citations
// (INST-001), a restated claim whose code citation is fabricated
// (INST-002), and an enforceable rule (INST-003).
func instructionsReview() contract.ReviewReport {
	claim := func(title string, class contract.InstructionClass, line int, instr string, code contract.Evidence) contract.FindingDraft {
		return contract.FindingDraft{
			Title: title, Claim: title, TriggeringConditions: "every session", ExpectedImpact: "wasted context",
			Severity: contract.SeverityMedium, Confidence: contract.ConfidenceHigh, Remediation: "delete it", VerificationCriteria: "gone",
			Locations: []contract.Location{{Path: "AGENTS.md", StartLine: line, EndLine: line}},
			Evidence: []contract.Evidence{
				{Kind: contract.EvidenceSource, Cites: contract.CitesInstruction, Description: "the claim", Path: "AGENTS.md", StartLine: line, EndLine: line, Excerpt: instr},
				code,
			},
			Instruction: &contract.InstructionClaim{Class: class},
		}
	}
	return contract.ReviewReport{
		Findings: []contract.FindingDraft{
			claim("AGENTS.md names a file that does not exist", contract.InstructionContradicted, 2, "Max lives in stats/max.go.",
				contract.Evidence{Kind: contract.EvidenceSource, Cites: contract.CitesCode, Description: "Max is in stats.go", Path: "stats.go", StartLine: 4, EndLine: 4, Excerpt: "func Max(xs []float64) float64 {"}),
			claim("AGENTS.md restates go.mod", contract.InstructionRestatesCode, 3, "The module is example.com/stats.",
				contract.Evidence{Kind: contract.EvidenceSource, Cites: contract.CitesCode, Description: "the module line", Path: "go.mod", StartLine: 1, EndLine: 1, Excerpt: "module example.com/other"}),
			enforceable(),
		},
		Strengths: []contract.Strength{}, ReviewedScope: []string{"AGENTS.md"}, UnreviewedScope: []string{}, Limitations: []string{},
	}
}

func TestInstructionsReviewerSkippedWithEmptyInventory(t *testing.T) {
	e := newEnv(t)
	e.cfg.Audit.Reviewers = append(e.cfg.Audit.Reviewers, "instructions")
	res, err := e.run(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := res.Manifest
	if m.Status != contract.RunCompleted {
		t.Fatalf("status = %s; a skipped instructions review is not a gap", m.Status)
	}
	task := m.Task("review-instructions")
	if task.Status != contract.TaskSkipped || !strings.Contains(task.Error, "no agent-facing text file was inventoried") || len(task.Executions) != 0 {
		t.Fatalf("task = %+v", task)
	}
	if !strings.Contains(strings.Join(task.DependsOn, ","), "inventory") {
		t.Errorf("review-instructions must need the inventory: %v", task.DependsOn)
	}
	for _, c := range e.h.Calls() {
		if c.Agent == "instructions" {
			t.Fatal("the instructions agent ran with nothing to review")
		}
	}
	audit := readFile(t, res.Run.Path("report/"+report.ArchitectureAudit))
	if strings.Contains(audit, "PARTIAL") || !strings.Contains(audit, "**Not reviewed.** Task review-instructions skipped: no agent-facing text file") {
		t.Errorf("report must note the skip:\n%s", audit[:min(len(audit), 3000)])
	}
	if !strings.Contains(audit, "- Task review-instructions skipped: no agent-facing text file") || strings.Contains(audit, "results are incomplete") {
		t.Errorf("limitations must list the skip with its reason, not an incomplete run:\n%s", audit[:min(len(audit), 3000)])
	}
}

// An inventory of only unreadable files is skipped like an empty one,
// but the skip names the files, since no reviewer records them.
func TestInstructionsReviewerSkipNamesUnreadFiles(t *testing.T) {
	e := newEnv(t)
	e.repo = testutil.GitRepo(t, map[string]string{"go.mod": "module example.com/stats\n", "stats.go": testutil.StatsSource, "AGENTS.md": "# Notes\x00\n"})
	e.cfg.Audit.Reviewers = append(e.cfg.Audit.Reviewers, "instructions")
	res, err := e.run(t, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	task := res.Manifest.Task("review-instructions")
	if task.Status != contract.TaskSkipped || !strings.Contains(task.Error, "1 inventoried file(s) were not read and are unreviewed: AGENTS.md (binary)") {
		t.Fatalf("task = %+v", task)
	}
	for _, c := range e.h.Calls() {
		if c.Agent == "instructions" {
			t.Fatal("the instructions agent ran with nothing to review")
		}
	}
	if audit := readFile(t, res.Run.Path("report/"+report.ArchitectureAudit)); !strings.Contains(audit, "unreviewed: AGENTS.md (binary).") {
		t.Errorf("limitations must name the unread file:\n%s", audit[:min(len(audit), 3000)])
	}
}

func TestInstructionsReviewerClassifiesClaims(t *testing.T) {
	e := newEnv(t)
	e.repo = testutil.GitRepo(t, map[string]string{"go.mod": "module example.com/stats\n", "stats.go": testutil.StatsSource, "AGENTS.md": agentsMD})
	e.cfg.Audit.Reviewers = append(e.cfg.Audit.Reviewers, "instructions")
	e.h.Responders["instructions"] = func(harness.Request, int) (json.RawMessage, error) { return json.Marshal(instructionsReview()) }
	// Pruv first classifies the contradicted claim as a risk, which Sift
	// rejects with feedback, then as a defect.
	e.h.Responders["pruv"] = func(req harness.Request, call int) (json.RawMessage, error) {
		switch id := testutil.FindingID(req); {
		case id == "INST-001" && !strings.Contains(req.Prompt, "Previous attempt"):
			return json.Marshal(testutil.Decision(contract.VerdictAccept, contract.ClassRisk))
		case id == "INST-001":
			return json.Marshal(testutil.Decision(contract.VerdictAccept, contract.ClassDefect))
		case id == "INST-002":
			return json.Marshal(testutil.Decision(contract.VerdictAccept, contract.ClassRisk))
		case id == "INST-003":
			return json.Marshal(testutil.Decision(contract.VerdictInvestigate, ""))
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
	got := states(t, res.Run)
	if got["INST-001"] != contract.StateConfirmed {
		t.Errorf("contradicted claim = %s, want confirmed", got["INST-001"])
	}
	if got["INST-002"] != contract.StateNeedsInvestigation {
		t.Errorf("claim with a fabricated code citation = %s, want needs_investigation", got["INST-002"])
	}
	var prompt string
	retried := false
	for _, c := range e.h.Calls() {
		switch {
		case c.Agent == "instructions":
			prompt = c.Prompt
		case testutil.FindingID(c) == "INST-001" && strings.Contains(c.Prompt, "must be classified defect"):
			retried = true
		}
	}
	if !strings.Contains(prompt, "## Instruction inventory") || !strings.Contains(prompt, `"path": "AGENTS.md"`) || !strings.Contains(prompt, `"kind": "root_instructions"`) {
		t.Errorf("the instructions task must be fed the inventory:\n%s", prompt)
	}
	if !retried {
		t.Error("a misclassified instruction decision must be retried with feedback")
	}
	// The reports show each claim's class, action, mechanism and sketch,
	// and what each evidence item cites.
	audit := readFile(t, res.Run.Path("report/"+report.ArchitectureAudit))
	for _, want := range []string{
		"- **Instruction claim:** `contradicted` (fix or delete)",
		"- **Instruction claim:** `enforceable` (convert, then delete the prose)",
		"- **Mechanism:** `lint`",
		"**Enforcement sketch:**\n\n```\nruleguard:\n  m.Match(`for $i := 1; $_; $_ {}`)\n```",
		"[verified] (cites instruction): the claim",
	} {
		if !strings.Contains(audit, want) {
			t.Errorf("architecture audit lacks %q", want)
		}
	}
	if inv := readFile(t, res.Run.Path("report/"+report.FindingsInventory)); !strings.Contains(inv, "| INST-001 | instructions (contradicted) |") {
		t.Errorf("findings inventory lacks the class:\n%s", inv)
	}
	var rv contract.Review
	if err := res.Run.ReadJSON("artifacts/review-instructions.json", &rv); err != nil || rv.Category != contract.CategoryInstructions {
		t.Fatalf("review = %+v, %v", rv, err)
	}
	var decs contract.DecisionSet
	if err := res.Run.ReadJSON(storage.DecisionsFile, &decs); err != nil {
		t.Fatal(err)
	}
	for _, d := range decs.Decisions {
		if d.FindingID == "INST-001" && (d.Decision == nil || d.Decision.Classification != contract.ClassDefect) {
			t.Errorf("INST-001 decision = %+v", d.Decision)
		}
	}
}
