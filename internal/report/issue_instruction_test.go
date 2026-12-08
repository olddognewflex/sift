package report

import (
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/testutil"
)

// instructionItem is an accepted instruction finding with claim c, in the
// state its class maps to, citing the instruction and the code.
func instructionItem(c *contract.InstructionClaim) Item {
	state := contract.StateSupportedRisk
	if c.Class.Kind() == contract.ClassDefect {
		state = contract.StateConfirmed
	}
	f := finding("INST-001", testutil.CorrectnessReview().Findings[0], state)
	f.Category = contract.CategoryInstructions
	f.Instruction = c
	f.Evidence = []contract.Evidence{
		{Kind: contract.EvidenceSource, Cites: contract.CitesInstruction, Description: "the rule", Path: "AGENTS.md", StartLine: 3, EndLine: 3, Excerpt: "Run make test."},
		{Kind: contract.EvidenceSource, Cites: contract.CitesCode, Description: "the target", Path: "Makefile", StartLine: 1, EndLine: 1, Excerpt: "test:"},
	}
	f.EvidenceChecks = []contract.EvidenceCheck{{Status: contract.CheckVerified}, {Index: 1, Status: contract.CheckVerified}}
	return Item{Finding: f, Severity: contract.SeverityLow, Confidence: contract.ConfidenceHigh}
}

func TestIssueBodyInstructionClaim(t *testing.T) {
	cases := []struct {
		name    string
		claim   *contract.InstructionClaim
		want    []string
		without []string
	}{
		{"enforceable", &contract.InstructionClaim{Class: contract.InstructionEnforceable, Mechanism: contract.MechanismCI, Sketch: "\n  ci:\n    run: make test\n", Bytes: 14},
			[]string{
				"## Instruction claim\n\n- **Class:** `enforceable`\n- **Recommended action:** convert, then delete the prose\n- **Mechanism:** `ci`\n- **Size:** 14 bytes\n\n",
				"**Sketch:**\n\n```\n  ci:\n    run: make test\n```\n",
				"1. `AGENTS.md:3` (verified; cites instruction): the rule\n",
				"2. `Makefile:1` (verified; cites code): the target\n",
			},
			[]string{"Tightened wording"}},
		{"judgment", &contract.InstructionClaim{Class: contract.InstructionJudgment, Bytes: 120, Tightened: "Prefer ```small``` diffs."},
			[]string{
				"- **Class:** `judgment`\n- **Recommended action:** keep only if concise\n- **Size:** 120 bytes\n",
				"**Tightened wording:**\n\n````\nPrefer ```small``` diffs.\n````\n",
			},
			[]string{"Mechanism", "Sketch"}},
		{"restates_code", &contract.InstructionClaim{Class: contract.InstructionRestatesCode},
			[]string{"- **Class:** `restates_code`\n- **Recommended action:** delete\n\n"},
			[]string{"Size", "Mechanism"}},
		{"contradicted", &contract.InstructionClaim{Class: contract.InstructionContradicted},
			[]string{"- **Recommended action:** fix or delete\n"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := IssueBody(instructionItem(c.claim), issueInfo)
			for _, w := range c.want {
				if !strings.Contains(body, w) {
					t.Errorf("body missing %q:\n%s", w, body)
				}
			}
			for _, w := range c.without {
				if strings.Contains(body, w) {
					t.Errorf("body has %q:\n%s", w, body)
				}
			}
		})
	}
	if body := IssueBody(fullItem(), issueInfo); strings.Contains(body, "Instruction claim") || strings.Contains(body, "cites") {
		t.Errorf("a finding without a claim has an instruction section:\n%s", body)
	}
}
