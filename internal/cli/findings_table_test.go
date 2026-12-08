package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
)

func tableItem(id string, cat contract.Category, claim *contract.InstructionClaim) report.Item {
	var it report.Item
	it.ID, it.Category, it.State, it.Title = id, cat, contract.StateSupportedRisk, "title "+id
	it.Severity, it.Confidence = contract.SeverityLow, contract.ConfidenceHigh
	it.Instruction = claim
	return it
}

func table(t *testing.T, items []report.Item, verify bool) []string {
	t.Helper()
	var b strings.Builder
	if err := writeFindingsTable(&b, items, verify); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
}

func TestFindingsTableInstructionColumns(t *testing.T) {
	plain := tableItem("CORR-001", contract.CategoryCorrectness, nil)
	inst := tableItem("INST-001", contract.CategoryInstructions, &contract.InstructionClaim{
		Class: contract.InstructionEnforceable, Mechanism: contract.MechanismLint, Sketch: "depguard rule"})

	if got := table(t, []report.Item{plain}, false); strings.Contains(got[0], "CLASS") || strings.Contains(got[0], "ACTION") {
		t.Errorf("a listing without instruction findings has claim columns: %q", got)
	}

	lines := table(t, []report.Item{plain, inst}, false)
	for i, want := range []string{
		`^ID\s+CATEGORY\s+SEVERITY\s+CONFIDENCE\s+STATE\s+CLASS\s+ACTION\s+TITLE$`,
		`^CORR-001\s.*\ssupported_risk\s+-\s+-\s+title CORR-001$`,
		`^INST-001\s+instructions\s.*\ssupported_risk\s+enforceable\s+convert, then delete the prose\s+title INST-001$`,
	} {
		if i >= len(lines) || !regexp.MustCompile(want).MatchString(lines[i]) {
			t.Errorf("line %d does not match %s:\n%s", i, want, strings.Join(lines, "\n"))
		}
	}

	if got := table(t, []report.Item{plain}, true); !regexp.MustCompile(`\sSTATE\s+OUTCOME\s+TITLE$`).MatchString(got[0]) {
		t.Errorf("verify header without claims = %q", got[0])
	}
	if got := table(t, []report.Item{inst}, true); !regexp.MustCompile(`\sSTATE\s+OUTCOME\s+CLASS\s+ACTION\s+TITLE$`).MatchString(got[0]) {
		t.Errorf("verify header = %q", got[0])
	}
}
