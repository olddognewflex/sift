package report

import (
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/testutil"
)

var issueInfo = IssueInfo{RunID: auditID, Fingerprint: "sift-0123456789ab"}

// fullItem is a confirmed finding with every optional field set: an
// alternative, a failed location check, execution evidence, and a Pruv
// decision with an open question.
func fullItem() Item {
	f := finding("CORR-001", testutil.CorrectnessReview().Findings[0], contract.StateConfirmed)
	f.Alternatives = "rewrite with range"
	f.Locations = append(f.Locations, contract.Location{Path: "gone.go", StartLine: 3, EndLine: 5})
	f.LocationChecks = []contract.EvidenceCheck{
		{Index: 0, Status: contract.CheckVerified, Detail: "exists"},
		{Index: 1, Status: contract.CheckMissingFile, Detail: "gone.go does not exist in the snapshot"},
	}
	f.Evidence = append(f.Evidence, contract.Evidence{Kind: contract.EvidenceExecution, Description: "ran it",
		Command: "go test ./...", Result: "FAIL", Limitations: "one platform"})
	f.EvidenceChecks = append(f.EvidenceChecks, contract.EvidenceCheck{Index: 1, Status: contract.CheckNotVerifiable, Detail: "execution"})
	dec := decision(contract.VerdictAccept)
	dec.OpenQuestions = []string{"Are empty slices possible?"}
	return Item{Finding: f, Severity: contract.SeverityMedium, Confidence: contract.ConfidenceHigh,
		Record: &contract.DecisionRecord{FindingID: f.ID, Validator: "pruv", ValidatorVersion: "3", Decision: dec,
			FinalState: contract.StateConfirmed, GateReason: "passed the gate"}}
}

func TestIssueBodySections(t *testing.T) {
	body := IssueBody(fullItem(), issueInfo)
	want := []string{
		"**Confirmed defect** · medium severity · high confidence · correctness\n",
		"run `" + auditID + "` at revision `rev1` (finding `CORR-001`, reported by correctness, fingerprint `sift-0123456789ab`)",
		"## Problem\n\nMax skips the last element claim\n",
		"**When it happens:** any input\n",
		"**Impact:** wrong result\n",
		"## Locations\n\nLine numbers refer to the audited revision `rev1`.\n\n- `stats.go:6`\n",
		"- `gone.go:3-5` (location check missing_file: gone.go does not exist in the snapshot)\n",
		"## Suggested fix\n\nfix it\n",
		"**Alternatives:** rewrite with range\n",
		"## How to verify\n\na test passes\n",
		"<details><summary>Evidence and validation</summary>\n\n1. `stats.go:6` (verified): the code\n",
		"\n   ```\n   for i := 1; i < len(xs)-1; i++ {\n   ```\n",
		"2. Execution (not_verifiable): ran it\n   - Command: `go test ./...`\n   - Result: FAIL\n   - Limitations: one platform\n",
		"**Validation:** passed the gate\n",
		"**Evidence checks:** 1/2 verified\n",
		"**Pruv (pruv v3): accept as defect**\n",
		"- **Rationale:** the loop bound now covers the last element\n",
		"- **Open question:** Are empty slices possible?\n",
		"</details>\n",
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("body missing %q:\n%s", w, body)
		}
	}
	// Without LocationURL, nothing is linked.
	if strings.Contains(body, "http") {
		t.Errorf("body contains a URL:\n%s", body)
	}
	if strings.HasPrefix(body, "# ") || strings.Contains(body, "\n# ") {
		t.Errorf("the body must not carry the title heading:\n%s", body)
	}
}

func TestIssueBodyOmitsEmptySections(t *testing.T) {
	it := fullItem()
	it.State = contract.StateSupportedRisk
	it.TriggeringConditions, it.ExpectedImpact, it.Alternatives, it.VerificationCriteria = "", " ", "", ""
	it.Remediation, it.StateReason = "", ""
	it.LocationChecks = nil
	it.Record = nil
	body := IssueBody(it, issueInfo)
	for _, absent := range []string{"When it happens", "Impact", "Alternatives", "## Suggested fix", "## How to verify", "**Validation:**", "Pruv", "location check"} {
		if strings.Contains(body, absent) {
			t.Errorf("body should leave out %q:\n%s", absent, body)
		}
	}
	for _, present := range []string{"**Supported risk** ·", "## Problem", "## Locations", "<details>", "**Evidence checks:** 1/2 verified"} {
		if !strings.Contains(body, present) {
			t.Errorf("body missing %q:\n%s", present, body)
		}
	}
	it.Claim = ""
	if body := IssueBody(it, issueInfo); strings.Contains(body, "## Problem") {
		t.Errorf("an empty claim should leave out the problem section:\n%s", body)
	}
}

func TestIssueBodyValidationFailure(t *testing.T) {
	it := fullItem()
	it.State = contract.StateUnvalidated
	it.Record = &contract.DecisionRecord{FindingID: it.ID, Validator: "pruv", FinalState: contract.StateUnvalidated, GateReason: "x", Error: "pruv timed out"}
	body := IssueBody(it, issueInfo)
	if !strings.Contains(body, "**Not validated** ·") || !strings.Contains(body, "**Validation failed:** pruv timed out") {
		t.Errorf("body:\n%s", body)
	}
}

func TestIssueBodyFenceOutlastsExcerpt(t *testing.T) {
	it := fullItem()
	it.Evidence[0].Excerpt = "doc := `\n```go\nx := 1\n```\n`"
	body := IssueBody(it, issueInfo)
	want := "\n   ````\n   doc := `\n   ```go\n   x := 1\n   ```\n   `\n   ````\n"
	if !strings.Contains(body, want) {
		t.Errorf("excerpt with a triple-backtick run needs a four-backtick fence; body:\n%s", body)
	}
	it.Evidence[0].Excerpt = "s := \"`````\""
	if body := IssueBody(it, issueInfo); !strings.Contains(body, "\n   ``````\n") {
		t.Errorf("a five-backtick run needs a six-backtick fence; body:\n%s", body)
	}
}

func TestCodeSpan(t *testing.T) {
	cases := map[string]string{
		"go test ./...": "`go test ./...`",
		"echo `date`":   "`` echo `date` ``",
		"a `b` c":       "``a `b` c``",
		"`x`":           "`` `x` ``",
		"":              "(none)",
	}
	for in, want := range cases {
		if got := codeSpan(in); got != want {
			t.Errorf("codeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

// LocationURL links locations and source evidence; a nil func or "" for
// a location keeps the plain code span.
func TestIssueBodyLocationLinks(t *testing.T) {
	info := issueInfo
	info.LocationURL = func(l contract.Location) string {
		if l.Path == "gone.go" {
			return ""
		}
		return "https://h.io/" + l.Path
	}
	body := IssueBody(fullItem(), info)
	for _, w := range []string{
		"- [`stats.go:6`](https://h.io/stats.go)\n",
		"- `gone.go:3-5` (location check missing_file:",
		"1. [`stats.go:6`](https://h.io/stats.go) (verified): the code\n",
	} {
		if !strings.Contains(body, w) {
			t.Errorf("body missing %q:\n%s", w, body)
		}
	}
	it := fullItem()
	it.Locations = []contract.Location{{Path: "a]`b.go", StartLine: 2, EndLine: 4}}
	it.LocationChecks = nil
	body = IssueBody(it, info)
	if w := "- [``a]`b.go:2-4``](https://h.io/a]`b.go)\n"; !strings.Contains(body, w) {
		t.Errorf("body missing %q:\n%s", w, body)
	}
	if body := IssueBody(it, issueInfo); !strings.Contains(body, "- ``a]`b.go:2-4``\n") {
		t.Errorf("nil LocationURL must keep the plain span:\n%s", body)
	}
}
