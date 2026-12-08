package export

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
)

// loggingTkt puts a tkt first on PATH that records each call in the
// returned file and behaves like a configured tkt.
func loggingTkt(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake tkt is a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\necho markdown\n"
	mustT(t, os.WriteFile(filepath.Join(dir, "tkt"), []byte(script), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestResolveTarget(t *testing.T) {
	log := loggingTkt(t)
	repo := t.TempDir()
	ctx := context.Background()
	if got, note, err := ResolveTarget(ctx, contract.ExportMarkdown, repo); err != nil || got != contract.ExportMarkdown || note != "" {
		t.Errorf("ResolveTarget(markdown) = %q, %q, %v", got, note, err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Errorf("the markdown target must never call tkt: %v", err)
	}
	for _, in := range []contract.ExportTarget{"", contract.ExportTkt} {
		if got, note, err := ResolveTarget(ctx, in, repo); err != nil || got != contract.ExportTkt || note != "" {
			t.Errorf("ResolveTarget(%q) with tkt configured = %q, %q, %v", in, got, note, err)
		}
	}
	if got := string(readBytes(t, log)); got != "cfg ticketing.provider\ncfg ticketing.provider\n" {
		t.Errorf("tkt calls = %q", got)
	}
	if _, _, err := ResolveTarget(ctx, "jira", repo); err == nil {
		t.Error("an unknown target must be refused")
	}
}

func TestResolveTargetUnconfigured(t *testing.T) {
	// TestMain's stub tkt fails like an unconfigured one; reaching it
	// also shows the guard is in place.
	ctx := context.Background()
	repo := t.TempDir()
	if got, note, err := ResolveTarget(ctx, "", repo); err != nil || got != contract.ExportMarkdown ||
		note != "sift: exporting to markdown: tkt is not configured for "+repo+": tkt stub: tests must not call the real tkt (set export.target to choose explicitly)" {
		t.Errorf("auto with the stub = %q, %q, %v", got, note, err)
	}
	// tkt is never run without a usable repository directory.
	for repo, reason := range map[string]string{
		"/no/such/repo": "repository /no/such/repo does not exist",
		"relative/repo": `the run's repository path "relative/repo" is not absolute`,
	} {
		got, note, err := ResolveTarget(ctx, "", repo)
		if err != nil || got != contract.ExportMarkdown || note != "sift: exporting to markdown: "+reason+" (set export.target to choose explicitly)" {
			t.Errorf("auto, %s = %q, %q, %v", repo, got, note, err)
		}
		if _, _, err := ResolveTarget(ctx, contract.ExportTkt, repo); err == nil || err.Error() != "export.target is tkt, but "+reason+"; nothing was exported" {
			t.Errorf("tkt, %s = %v", repo, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if got, note, err := ResolveTarget(ctx, "", t.TempDir()); err != nil || got != contract.ExportMarkdown ||
		note != "sift: exporting to markdown: tkt is not on PATH (set export.target to choose explicitly)" {
		t.Errorf("auto without tkt = %q, %q, %v", got, note, err)
	}
	if _, _, err := ResolveTarget(ctx, contract.ExportTkt, t.TempDir()); err == nil || err.Error() != "export.target is tkt, but tkt is not on PATH; nothing was exported" {
		t.Errorf("tkt without tkt = %v", err)
	}
}

// TestResolveTargetCancelsProbe: Ctrl-C during the read-only probe kills
// it instead of waiting, and nothing is chosen.
func TestResolveTargetCancelsProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake tkt is a shell script")
	}
	dir := t.TempDir()
	mustT(t, os.WriteFile(filepath.Join(dir, "tkt"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err := ResolveTarget(ctx, "", t.TempDir())
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Errorf("err = %v after %v, want the context's error promptly", err, time.Since(start))
	}
}

func TestSummaryOf(t *testing.T) {
	if got := summaryOf(" -rf\x1b[0m\tevery\x00thing\n\x7fnow "); got != "-rf[0m everything now" {
		t.Errorf("summaryOf = %q", got)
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
	doc := Document(it, report.IssueInfo{RunID: "run1", Fingerprint: "sift-0123456789ab"})
	// tkt apply reads `key: value` lines up to the closing ---, then takes
	// the first # line as the summary.
	want := "---\ntype: Story\npriority: Highest\nlabels: [sift, sift-0123456789ab]\n---\n# Max skips the last element\n\n**Supported risk** · critical severity · low confidence · correctness\n"
	if !strings.HasPrefix(doc, want) {
		t.Errorf("document should start with %q:\n%s", want, doc)
	}
}
