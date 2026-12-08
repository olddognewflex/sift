package report

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/olddognewflex/sift/internal/contract"
)

// IssueInfo is what an issue body records beyond the finding itself.
type IssueInfo struct {
	// RunID is the audit run the finding comes from.
	RunID string
	// Fingerprint is the finding's identity across runs (export.Fingerprint).
	Fingerprint string
	// LocationURL links a location to its code. Nil, or "" for a location,
	// leaves the location a plain code span. The URL must be escaped for a
	// Markdown link destination.
	LocationURL func(contract.Location) string
}

// location renders l as a code span, linked when info has a URL for it.
func (info IssueInfo) location(l contract.Location) string {
	s := rawCodeSpan(loc(l))
	if info.LocationURL != nil {
		if u := info.LocationURL(l); u != "" {
			return "[" + s + "](" + u + ")"
		}
	}
	return s
}

// issueLabels name one finding's state, where stateLabels name a group.
var issueLabels = map[contract.ValidationState]string{
	contract.StateConfirmed:          "Confirmed defect",
	contract.StateSupportedRisk:      "Supported risk",
	contract.StateNeedsInvestigation: "Needs investigation",
	contract.StateUnvalidated:        "Not validated",
	contract.StateRejected:           "Rejected",
	contract.StateCandidate:          "Candidate",
}

// IssueBody renders one finding as the body of an issue: everything below
// the issue's title, in GitHub-flavored Markdown. Sections whose field is
// empty are left out. Like the reports, it is built only from the run's
// artifacts.
func IssueBody(it Item, info IssueInfo) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · %s severity · %s confidence · %s\n\n", issueLabels[it.State], it.Severity, it.Confidence, it.Category)
	fmt.Fprintf(&b, "Found by Sift audit run `%s` at revision `%s` (finding `%s`, reported by %s, fingerprint `%s`).\n\n",
		info.RunID, it.SourceRevision, it.ID, it.ReportedBy, info.Fingerprint)

	section(&b, "Problem", it.Claim)
	para(&b, "When it happens", it.TriggeringConditions)
	para(&b, "Impact", it.ExpectedImpact)
	writeInstruction(&b, it.Instruction)

	if len(it.Locations) > 0 {
		fmt.Fprintf(&b, "## Locations\n\nLine numbers refer to the audited revision `%s`.\n\n", it.SourceRevision)
		for i, l := range it.Locations {
			fmt.Fprintf(&b, "- %s", info.location(l))
			if i < len(it.LocationChecks) && it.LocationChecks[i].Status.Contradicts() {
				c := it.LocationChecks[i]
				fmt.Fprintf(&b, " (location check %s: %s)", c.Status, oneLine(c.Detail, 300))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}

	section(&b, "Suggested fix", it.Remediation)
	para(&b, "Alternatives", it.Alternatives)
	section(&b, "How to verify", it.VerificationCriteria)

	b.WriteString("<details><summary>Evidence and validation</summary>\n\n")
	writeIssueEvidence(&b, it, info)
	para(&b, "Validation", it.StateReason)
	if len(it.EvidenceChecks) > 0 {
		para(&b, "Evidence checks", checkSummary(it.EvidenceChecks))
	}
	if r := it.Record; r != nil && r.Decision != nil {
		dec := r.Decision
		fmt.Fprintf(&b, "**Pruv (%s v%s): %s", r.Validator, r.ValidatorVersion, dec.Verdict)
		if dec.Classification != "" {
			fmt.Fprintf(&b, " as %s", dec.Classification)
		}
		b.WriteString("**\n\n")
		bullet(&b, "Rationale", dec.Rationale)
		for _, q := range dec.OpenQuestions {
			bullet(&b, "Open question", q)
		}
		if strings.TrimSpace(dec.Rationale) != "" || len(dec.OpenQuestions) > 0 {
			b.WriteString("\n")
		}
	} else if r != nil && r.Error != "" {
		fmt.Fprintf(&b, "**Validation failed:** %s\n\n", oneLine(r.Error, 400))
	}
	b.WriteString("</details>\n")
	return b.String()
}

// writeInstruction renders an instruction claim's class and recommended
// action, with the fields its class carries, or nothing when c is nil.
func writeInstruction(b *strings.Builder, c *contract.InstructionClaim) {
	if c == nil {
		return
	}
	b.WriteString("## Instruction claim\n\n")
	bullet(b, "Class", rawCodeSpan(string(c.Class)))
	bullet(b, "Recommended action", c.Class.Action())
	if c.Mechanism != "" {
		bullet(b, "Mechanism", rawCodeSpan(string(c.Mechanism)))
	}
	if c.Bytes > 0 {
		bullet(b, "Size", fmt.Sprintf("%d bytes", c.Bytes))
	}
	b.WriteString("\n")
	block(b, "Sketch", c.Sketch)
	block(b, "Tightened wording", c.Tightened)
}

// block writes a bold label and text in a fence the text cannot close, or
// nothing when the text is empty.
func block(b *strings.Builder, label, text string) {
	// Only blank lines are trimmed: a sketch's indentation is kept.
	if text = strings.Trim(text, "\r\n"); strings.TrimSpace(text) != "" {
		f := fence(text)
		fmt.Fprintf(b, "**%s:**\n\n%s\n%s\n%s\n\n", label, f, text, f)
	}
}

// writeIssueEvidence lists each evidence item with its mechanical check,
// as writeDetails does, with fences that the excerpt cannot close.
func writeIssueEvidence(b *strings.Builder, it Item, info IssueInfo) {
	for i, e := range it.Evidence {
		status := contract.CheckStatus("unchecked")
		var check contract.EvidenceCheck
		if i < len(it.EvidenceChecks) {
			check = it.EvidenceChecks[i]
			status = check.Status
		}
		if e.Kind == contract.EvidenceSource {
			cites := ""
			if e.Cites != "" {
				cites = "; cites " + string(e.Cites)
			}
			fmt.Fprintf(b, "%d. %s (%s%s): %s\n", i+1, info.location(contract.Location{Path: e.Path, StartLine: e.StartLine, EndLine: e.EndLine}), status, cites, strings.TrimSpace(e.Description))
			if status == contract.CheckRelocated {
				fmt.Fprintf(b, "   (%s)\n", check.Detail)
			}
			excerpt := strings.TrimRight(e.Excerpt, "\n")
			f := fence(excerpt)
			fmt.Fprintf(b, "\n   %s\n%s\n   %s\n\n", f, indent(excerpt, "   "), f)
			continue
		}
		fmt.Fprintf(b, "%d. Execution (%s): %s\n   - Command: %s\n   - Result: %s\n", i+1, status, strings.TrimSpace(e.Description), codeSpan(e.Command), oneLine(e.Result, 400))
		if e.Limitations != "" {
			fmt.Fprintf(b, "   - Limitations: %s\n", strings.TrimSpace(e.Limitations))
		}
		b.WriteString("\n")
	}
}

// section writes a level-two heading and its text, or nothing when the
// text is empty.
func section(b *strings.Builder, heading, text string) {
	if text = strings.TrimSpace(text); text != "" {
		fmt.Fprintf(b, "## %s\n\n%s\n\n", heading, text)
	}
}

// para writes a paragraph led by a bold label, or nothing when the text is
// empty.
func para(b *strings.Builder, label, text string) {
	if text = strings.TrimSpace(text); text != "" {
		fmt.Fprintf(b, "**%s:** %s\n\n", label, text)
	}
}

// longestRun returns the length of the longest run of c in s.
func longestRun(s string, c rune) int {
	longest, n := 0, 0
	for _, r := range s {
		if r == c {
			n++
			longest = max(longest, n)
		} else {
			n = 0
		}
	}
	return longest
}

// fence returns a backtick code fence longer than any backtick run in s, so
// s cannot close it early.
func fence(s string) string {
	return strings.Repeat("`", max(3, longestRun(s, '`')+1))
}

// codeSpan wraps free text in an inline code span, on one line.
func codeSpan(s string) string {
	return rawCodeSpan(oneLine(s, 400))
}

// rawCodeSpan wraps s, such as a path, in an inline code span that its own
// backticks cannot end. Spaces and backticks are kept exactly; control
// characters other than tab are escaped visibly (\n), because a raw line
// break would end the span's block and let the rest become Markdown.
func rawCodeSpan(s string) string {
	if s == "" {
		return "(none)"
	}
	s = escapeControls(s)
	ticks := strings.Repeat("`", longestRun(s, '`')+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return ticks + s + ticks
}

// escapeControls replaces every control character except tab with its Go
// escape, such as \n or \x00.
func escapeControls(s string) string {
	if !strings.ContainsFunc(s, isEscaped) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if isEscaped(r) {
			q := strconv.QuoteRune(r)
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func isEscaped(r rune) bool { return r != '\t' && unicode.IsControl(r) }
