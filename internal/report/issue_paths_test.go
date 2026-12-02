// QA Author — adversarial tests
// Break-It dimensions covered: encoding & input (paths with repeated
// spaces, backticks, leading/trailing backticks, newlines).
package report

import (
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
)

func TestIssueBodyShowsPathsExactly(t *testing.T) {
	it := fullItem()
	it.Locations = []contract.Location{
		{Path: "dir/two  spaces.go", StartLine: 6, EndLine: 6},
		{Path: "tick`name.go", StartLine: 3, EndLine: 5},
		{Path: "`lead.go", StartLine: 1, EndLine: 1},
		{Path: "double``tick.go", StartLine: 2, EndLine: 2},
	}
	it.LocationChecks = nil
	it.Evidence[0].Path = "dir/two  spaces.go"
	body := IssueBody(it, issueInfo)
	for _, want := range []string{
		"\n- `dir/two  spaces.go:6`\n",
		"\n- ``tick`name.go:3-5``\n",
		"\n- `` `lead.go:1 ``\n",
		"\n- ```double``tick.go:2```\n",
		"\n1. `dir/two  spaces.go:6` (verified): the code\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body should show the path exactly as %q:\n%s", want, body)
		}
	}
}

func TestRawCodeSpan(t *testing.T) {
	cases := map[string]string{
		"a  b.go:1":  "`a  b.go:1`",
		"a\tb.go:1":  "`a\tb.go:1`",
		"a`b":        "``a`b``",
		"a``b":       "```a``b```",
		"x`":         "`` x` ``",
		"`x":         "`` `x ``",
		"":           "(none)",
		"plain.go:9": "`plain.go:9`",
	}
	for in, want := range cases {
		if got := rawCodeSpan(in); got != want {
			t.Errorf("rawCodeSpan(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssueBodyPathNewlineCannotStartBlock(t *testing.T) {
	it := fullItem()
	// ValidRelPath accepts control characters, and file names may hold
	// newlines. Markdown splits blocks before parsing code spans, so a
	// raw newline here would end the list item and start a heading.
	it.Locations = []contract.Location{{Path: "a\n## Injected.go", StartLine: 1, EndLine: 1}}
	it.LocationChecks = nil
	body := IssueBody(it, issueInfo)
	if strings.Contains(body, "\n## Injected") {
		t.Errorf("a location path containing a newline breaks out of its inline code span and injects a Markdown heading:\n%s", body)
	}
}
