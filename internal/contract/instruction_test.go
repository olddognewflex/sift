package contract

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// instructionDraft is a finding that classifies an instruction claim, with
// one evidence item citing the instruction and one the code.
func instructionDraft(class InstructionClass) FindingDraft {
	f := validDraft()
	f.Locations = []Location{{Path: "AGENTS.md", StartLine: 3, EndLine: 3}}
	f.Evidence = []Evidence{
		{Kind: EvidenceSource, Cites: CitesInstruction, Description: "the rule", Path: "AGENTS.md", StartLine: 3, EndLine: 3, Excerpt: "Run make test."},
		{Kind: EvidenceSource, Cites: CitesCode, Description: "the target", Path: "Makefile", StartLine: 1, EndLine: 2, Excerpt: "test:\n\tgo test ./..."},
	}
	f.Instruction = &InstructionClaim{Class: class, Bytes: 14}
	switch class {
	case InstructionEnforceable:
		f.Instruction.Mechanism, f.Instruction.Sketch = MechanismCI, "a CI job running make test"
	case InstructionJudgment:
		f.Instruction.Tightened = "Test first."
	}
	return f
}

func TestOptInReviewers(t *testing.T) {
	for c, prefix := range map[Category]string{CategoryInstructions: "INST", CategoryTesting: "TEST"} {
		if c.Prefix() != prefix {
			t.Errorf("%s prefix = %q, want %s", c, c.Prefix(), prefix)
		}
		if !slices.Contains(ReviewerNames(), string(c)) || slices.Contains(DefaultReviewerNames(), string(c)) {
			t.Errorf("%s must be registered but not a default: all %v, default %v", c, ReviewerNames(), DefaultReviewerNames())
		}
	}
	if want := []string{"architecture", "correctness"}; !slices.Equal(DefaultReviewerNames(), want) {
		t.Errorf("default reviewers = %v, want %v", DefaultReviewerNames(), want)
	}
}

func TestDecisionCheckInstruction(t *testing.T) {
	for _, class := range InstructionClass("").Enum() {
		c := &InstructionClaim{Class: InstructionClass(class)}
		kind := c.Class.Kind()
		other := ClassDefect
		if kind == ClassDefect {
			other = ClassRisk
		}
		if err := validDecision(VerdictAccept, kind).CheckInstruction(c); err != nil {
			t.Errorf("%s accepted as %s: %v", class, kind, err)
		}
		err := validDecision(VerdictAccept, other).CheckInstruction(c)
		if err == nil || !strings.Contains(err.Error(), "must be classified "+string(kind)) {
			t.Errorf("%s accepted as %s: %v", class, other, err)
		}
		if err := validDecision(VerdictReject, "").CheckInstruction(c); err != nil {
			t.Errorf("%s rejected: %v", class, err)
		}
	}
	if err := validDecision(VerdictAccept, ClassDefect).CheckInstruction(nil); err != nil {
		t.Errorf("a finding without a claim is not checked: %v", err)
	}
}

func TestInstructionClaimValidation(t *testing.T) {
	for _, class := range []InstructionClass{InstructionRestatesCode, InstructionEnforceable, InstructionContradicted, InstructionJudgment} {
		if err := (ReviewReport{Findings: []FindingDraft{instructionDraft(class)}}).Validate(); err != nil {
			t.Errorf("%s: %v", class, err)
		}
	}
	judgment := instructionDraft(InstructionJudgment)
	judgment.Evidence = judgment.Evidence[:1]
	if err := (ReviewReport{Findings: []FindingDraft{judgment}}).Validate(); err != nil {
		t.Errorf("judgment needs only the instruction citation: %v", err)
	}

	noCode := func(f *FindingDraft) { f.Evidence = f.Evidence[:1] }
	cases := []struct {
		name   string
		class  InstructionClass
		mutate func(*FindingDraft)
		want   string
	}{
		{"restates_code without code", InstructionRestatesCode, noCode, "must cite the code lines"},
		{"enforceable without code", InstructionEnforceable, noCode, "must cite the code lines"},
		{"contradicted without code", InstructionContradicted, noCode, "must cite the code lines"},
		{"code cited by execution evidence", InstructionContradicted, func(f *FindingDraft) {
			f.Evidence[1] = Evidence{Kind: EvidenceExecution, Cites: CitesCode, Description: "d", Command: "make test", Result: "ok"}
		}, "only source evidence cites lines"},
		{"no instruction citation", InstructionJudgment, func(f *FindingDraft) { f.Evidence[0].Cites = "" }, "cite the instruction lines"},
		{"enforceable without mechanism", InstructionEnforceable, func(f *FindingDraft) { f.Instruction.Mechanism = "" }, "mechanism"},
		{"enforceable with unknown mechanism", InstructionEnforceable, func(f *FindingDraft) { f.Instruction.Mechanism = "vibes" }, "mechanism"},
		{"enforceable without sketch", InstructionEnforceable, func(f *FindingDraft) { f.Instruction.Sketch = " " }, "sketch: required"},
		{"mechanism on restates_code", InstructionRestatesCode, func(f *FindingDraft) { f.Instruction.Mechanism = MechanismLint }, "only allowed when class is enforceable"},
		{"judgment without bytes", InstructionJudgment, func(f *FindingDraft) { f.Instruction.Bytes = 0 }, "bytes"},
		{"negative bytes", InstructionRestatesCode, func(f *FindingDraft) { f.Instruction.Bytes = -1 }, "bytes"},
		{"tightened on contradicted", InstructionContradicted, func(f *FindingDraft) { f.Instruction.Tightened = "x" }, "tightened"},
		{"unknown class", InstructionJudgment, func(f *FindingDraft) { f.Instruction.Class = "vague" }, "class"},
		{"unknown cites", InstructionJudgment, func(f *FindingDraft) { f.Evidence[1].Cites = "prose" }, "cites"},
		{"cites without a claim", InstructionJudgment, func(f *FindingDraft) { f.Instruction = nil }, "only allowed on instruction findings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := instructionDraft(c.class)
			c.mutate(&f)
			err := (ReviewReport{Findings: []FindingDraft{f}}).Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one containing %q", err, c.want)
			}
		})
	}
}

func TestInstructionClaimCategory(t *testing.T) {
	review := func(cat Category) Review {
		return Review{Header: NewHeader(KindReview, "run"), TaskID: "review-" + string(cat), Agent: string(cat), Category: cat,
			Report: ReviewReport{Findings: []FindingDraft{instructionDraft(InstructionRestatesCode)}}}
	}
	if err := review(CategoryInstructions).Validate(); err != nil {
		t.Error(err)
	}
	if err := review(CategoryCorrectness).Validate(); err == nil || !strings.Contains(err.Error(), "only allowed on instructions findings, not correctness") {
		t.Errorf("claim on a correctness review: %v", err)
	}
	unclaimed := review(CategoryInstructions)
	unclaimed.Report.Findings = []FindingDraft{validDraft()}
	if err := unclaimed.Validate(); err == nil || !strings.Contains(err.Error(), "instruction: required on instructions findings") {
		t.Errorf("instructions finding without a claim: %v", err)
	}

	set := func(cat Category) FindingSet {
		f := Finding{ID: "INST-001", SourceRevision: "rev", Category: cat, ReportedBy: string(cat),
			FindingDraft: instructionDraft(InstructionContradicted), State: StateCandidate,
			EvidenceChecks: []EvidenceCheck{{Status: CheckVerified}, {Index: 1, Status: CheckVerified}}}
		return FindingSet{Header: NewHeader(KindFindings, "run"), Findings: []Finding{f}}
	}
	data, err := json.Marshal(set(CategoryInstructions))
	if err != nil {
		t.Fatal(err)
	}
	var back FindingSet
	if err := Decode(data, &back); err != nil {
		t.Fatal(err)
	}
	if got := back.Findings[0].Instruction; got == nil || got.Class != InstructionContradicted || back.Findings[0].Evidence[1].Cites != CitesCode {
		t.Errorf("round trip lost the claim: %+v", back.Findings[0])
	}
	if err := set(CategoryArchitecture).Validate(); err == nil || !strings.Contains(err.Error(), "only allowed on instructions findings") {
		t.Errorf("claim on an architecture finding: %v", err)
	}
	if err := Decode([]byte(strings.Replace(string(data), `"class"`, `"klass"`, 1)), &back); err == nil {
		t.Error("strict decoding must reject an unknown claim field")
	}
}

func TestInstructionClassKindAndAction(t *testing.T) {
	want := map[InstructionClass]struct {
		kind   Classification
		action string
	}{
		InstructionRestatesCode: {ClassRisk, "delete"},
		InstructionEnforceable:  {ClassRisk, "convert, then delete the prose"},
		InstructionContradicted: {ClassDefect, "fix or delete"},
		InstructionJudgment:     {ClassRisk, "keep only if concise"},
	}
	if len(want) != len(InstructionClass("").Enum()) {
		t.Fatalf("table covers %d of %v", len(want), InstructionClass("").Enum())
	}
	for c, w := range want {
		if c.Kind() != w.kind || c.Action() != w.action {
			t.Errorf("%s: kind %s, action %q; want %s, %q", c, c.Kind(), c.Action(), w.kind, w.action)
		}
	}
}

func TestDecisionRejectsCites(t *testing.T) {
	d := validDecision(VerdictReject, "")
	d.AdditionalEvidence = []Evidence{{Kind: EvidenceSource, Cites: CitesCode, Description: "d", Path: "a.go", StartLine: 1, EndLine: 1, Excerpt: "x"}}
	if err := d.Validate(); err == nil || !strings.Contains(err.Error(), "additional_evidence[0].cites") {
		t.Errorf("cites on Pruv's evidence: %v", err)
	}
}
