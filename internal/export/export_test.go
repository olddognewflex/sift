package export

import (
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
)

func TestResolveTarget(t *testing.T) {
	for _, in := range []contract.ExportTarget{"", contract.ExportMarkdown} {
		if got, err := ResolveTarget(in); err != nil || got != contract.ExportMarkdown {
			t.Errorf("ResolveTarget(%q) = %q, %v", in, got, err)
		}
	}
	if _, err := ResolveTarget("jira"); err == nil {
		t.Error("an unknown target must be refused")
	}
}

func TestCheckStates(t *testing.T) {
	for _, ok := range [][]contract.ValidationState{
		{contract.StateConfirmed},
		{contract.StateConfirmed, contract.StateSupportedRisk, contract.StateNeedsInvestigation, contract.StateUnvalidated},
	} {
		if err := CheckStates(ok); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]contract.ValidationState{
		nil, {"great"}, {""}, {contract.StateRejected}, {contract.StateConfirmed, contract.StateCandidate},
	} {
		if err := CheckStates(bad); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
}

func TestPriorityAndType(t *testing.T) {
	want := map[contract.Severity]string{
		contract.SeverityCritical: "Highest", contract.SeverityHigh: "High", contract.SeverityMedium: "Medium",
		contract.SeverityLow: "Low", contract.SeverityInfo: "Lowest",
	}
	for _, s := range contract.SeverityInfo.Enum() {
		if got := priority(contract.Severity(s)); got != want[contract.Severity(s)] {
			t.Errorf("priority(%s) = %s, want %s", s, got, want[contract.Severity(s)])
		}
	}
	if issueType(contract.StateConfirmed) != "Bug" || issueType(contract.StateSupportedRisk) != "Story" || issueType(contract.StateNeedsInvestigation) != "Story" {
		t.Error("only confirmed defects are bugs")
	}
}

func TestDocumentFrontMatter(t *testing.T) {
	f := fpFinding()
	f.Title = "Max skips\nthe last element "
	f.State, f.SourceRevision, f.ReportedBy = contract.StateSupportedRisk, "rev1", "correctness"
	it := report.Item{Finding: f, Severity: contract.SeverityCritical, Confidence: contract.ConfidenceLow}
	doc := Document(it, "run1", "sift-0123456789ab")
	// tkt apply reads `key: value` lines up to the closing ---, then takes
	// the first # line as the summary.
	want := "---\ntype: Story\npriority: Highest\nlabels: [sift, sift-0123456789ab]\n---\n# Max skips the last element\n\n**Supported risk** · critical severity · low confidence · correctness\n"
	if !strings.HasPrefix(doc, want) {
		t.Errorf("document should start with %q:\n%s", want, doc)
	}
}
