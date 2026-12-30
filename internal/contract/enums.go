package contract

import "slices"

// Enumerated string types implement Enum so that validation and generated
// JSON Schemas share one definition of the allowed values.

type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityHigh     Severity = "high"
	SeverityMedium   Severity = "medium"
	SeverityLow      Severity = "low"
	SeverityInfo     Severity = "info"
)

func (Severity) Enum() []string { return []string{"critical", "high", "medium", "low", "info"} }

// Rank orders severities for prioritization; lower is more severe.
func (s Severity) Rank() int { return rank(s.Enum(), string(s)) }

type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

func (Confidence) Enum() []string { return []string{"high", "medium", "low"} }

func (c Confidence) Rank() int { return rank(c.Enum(), string(c)) }

// Category is a finding category. Each category is produced by one
// specialist reviewer of the same name.
type Category string

const (
	CategoryArchitecture Category = "architecture"
	CategoryCorrectness  Category = "correctness"
	// CategoryInstructions is the category of findings about agent-facing
	// text (instruction files and skills), the only findings that may
	// carry an InstructionClaim.
	CategoryInstructions Category = "instructions"
	CategoryTesting      Category = "testing"
)

// Reviewer registers a specialist reviewer. Its category is also its config
// name and its agent definition (agents/<category>.md); Prefix starts its
// finding IDs (ARCH-001). An OptIn reviewer is valid in configuration but
// left out of the default audit.reviewers.
type Reviewer struct {
	Category Category
	Prefix   string
	OptIn    bool
}

// Reviewers lists every specialist reviewer. To add one, add it here and add
// agents/<category>.md; tests check that the rest of Sift agrees.
var Reviewers = []Reviewer{
	{Category: CategoryArchitecture, Prefix: "ARCH"},
	{Category: CategoryCorrectness, Prefix: "CORR"},
	// Instructions reviews agent-facing text rather than code. It is
	// opt-in: it would add a reviewer execution and up to
	// max_findings_per_reviewer Pruv executions to every run's estimate.
	{Category: CategoryInstructions, Prefix: "INST", OptIn: true},
	// Testing is opt-in for the same cost, until the benchmark shows it
	// adds signal.
	{Category: CategoryTesting, Prefix: "TEST", OptIn: true},
}

// ReviewerNames returns the registered reviewer names in order.
func ReviewerNames() []string {
	out := make([]string, len(Reviewers))
	for i, r := range Reviewers {
		out[i] = string(r.Category)
	}
	return out
}

// DefaultReviewerNames returns the registered reviewers that are not
// opt-in, in order.
func DefaultReviewerNames() []string {
	var out []string
	for _, r := range Reviewers {
		if !r.OptIn {
			out = append(out, string(r.Category))
		}
	}
	return out
}

func (Category) Enum() []string { return ReviewerNames() }

// Prefix returns the finding ID prefix for c, or "" if c is not registered.
func (c Category) Prefix() string {
	for _, r := range Reviewers {
		if r.Category == c {
			return r.Prefix
		}
	}
	return ""
}

type EvidenceKind string

const (
	// EvidenceSource cites lines of the audited source snapshot.
	EvidenceSource EvidenceKind = "source"
	// EvidenceExecution records a command and its observed result.
	EvidenceExecution EvidenceKind = "execution"
)

func (EvidenceKind) Enum() []string { return []string{"source", "execution"} }

type Verdict string

const (
	VerdictAccept      Verdict = "accept"
	VerdictReject      Verdict = "reject"
	VerdictInvestigate Verdict = "investigate"
)

func (Verdict) Enum() []string { return []string{"accept", "reject", "investigate"} }

// Classification distinguishes a demonstrated defect from a supported risk
// whose triggering conditions are plausible but not demonstrated.
type Classification string

const (
	ClassDefect Classification = "defect"
	ClassRisk   Classification = "risk"
)

func (Classification) Enum() []string { return []string{"defect", "risk"} }

// InstructionClass classifies a claim made by agent-facing text.
type InstructionClass string

const (
	// InstructionRestatesCode: code, types or config already say it.
	InstructionRestatesCode InstructionClass = "restates_code"
	// InstructionEnforceable: a linter, type, test, CI step or schema
	// could check it.
	InstructionEnforceable InstructionClass = "enforceable"
	// InstructionContradicted: the code disagrees with it.
	InstructionContradicted InstructionClass = "contradicted"
	// InstructionJudgment: an irreducible judgment call.
	InstructionJudgment InstructionClass = "judgment"
)

func (InstructionClass) Enum() []string {
	return []string{"restates_code", "enforceable", "contradicted", "judgment"}
}

// Kind is the finding kind the class maps to: a contradicted instruction
// is a defect, every other class a risk. Pruv must classify an accepted
// instruction finding by it (ValidationDecision.CheckInstruction), so the
// evidence gate needs no special case.
func (c InstructionClass) Kind() Classification {
	if c == InstructionContradicted {
		return ClassDefect
	}
	return ClassRisk
}

// Action is the recommended action for a claim of class c.
func (c InstructionClass) Action() string {
	switch c {
	case InstructionRestatesCode:
		return "delete"
	case InstructionEnforceable:
		return "convert, then delete the prose"
	case InstructionContradicted:
		return "fix or delete"
	case InstructionJudgment:
		return "keep only if concise"
	}
	return ""
}

// Mechanism is how an enforceable instruction could be checked by a
// machine instead of read by an agent.
type Mechanism string

const (
	MechanismLint   Mechanism = "lint"
	MechanismType   Mechanism = "type"
	MechanismTest   Mechanism = "test"
	MechanismCI     Mechanism = "ci"
	MechanismSchema Mechanism = "schema"
)

func (Mechanism) Enum() []string { return []string{"lint", "type", "test", "ci", "schema"} }

// CitedText says what a source evidence item of an instruction finding
// quotes: the instruction itself, or the code that restates, could enforce
// or contradicts it.
type CitedText string

const (
	CitesInstruction CitedText = "instruction"
	CitesCode        CitedText = "code"
)

func (CitedText) Enum() []string { return []string{"instruction", "code"} }

type ValidationState string

const (
	StateCandidate          ValidationState = "candidate"
	StateConfirmed          ValidationState = "confirmed"
	StateSupportedRisk      ValidationState = "supported_risk"
	StateRejected           ValidationState = "rejected"
	StateNeedsInvestigation ValidationState = "needs_investigation"
	// StateUnvalidated means validation could not be performed (e.g. the
	// validator failed). It is never presented as accepted.
	StateUnvalidated ValidationState = "unvalidated"
)

func (ValidationState) Enum() []string {
	return []string{"candidate", "confirmed", "supported_risk", "rejected", "needs_investigation", "unvalidated"}
}

type CheckStatus string

const (
	CheckVerified      CheckStatus = "verified"
	CheckRelocated     CheckStatus = "relocated"
	CheckMismatch      CheckStatus = "mismatch"
	CheckMissingFile   CheckStatus = "missing_file"
	CheckInvalidRange  CheckStatus = "invalid_range"
	CheckNotVerifiable CheckStatus = "not_verifiable"
)

func (CheckStatus) Enum() []string {
	return []string{"verified", "relocated", "mismatch", "missing_file", "invalid_range", "not_verifiable"}
}

// Supports reports whether the check substantiates the evidence item.
func (c CheckStatus) Supports() bool { return c == CheckVerified || c == CheckRelocated }

// Contradicts reports whether the check shows the evidence is wrong about the
// audited revision.
func (c CheckStatus) Contradicts() bool {
	return c == CheckMismatch || c == CheckMissingFile || c == CheckInvalidRange
}

// VerifyOutcome is the result of re-checking an established finding at a
// later revision (ADR 0006). It is deliberately not a ValidationState: a
// finding's validation state describes one snapshot, while an outcome
// describes the change between two.
type VerifyOutcome string

const (
	// OutcomeFixed means the validator says the claim no longer holds and
	// the change is visible mechanically in the new snapshot.
	OutcomeFixed VerifyOutcome = "fixed"
	// OutcomeStillPresent means the validator says the claim still holds
	// and its evidence is still found in the new snapshot.
	OutcomeStillPresent VerifyOutcome = "still_present"
	// OutcomeCannotTell means the finding was checked but the result is not
	// actionable without human review.
	OutcomeCannotTell VerifyOutcome = "cannot_tell"
	// OutcomeUnverified means the validator produced no decision; the
	// finding was not checked and verify should be run again.
	OutcomeUnverified VerifyOutcome = "unverified"
)

func (VerifyOutcome) Enum() []string {
	return []string{"fixed", "still_present", "cannot_tell", "unverified"}
}

type Completeness string

const (
	CompletenessComplete Completeness = "complete"
	CompletenessPartial  Completeness = "partial"
)

func (Completeness) Enum() []string { return []string{"complete", "partial"} }

type RunStatus string

const (
	RunRunning     RunStatus = "running"
	RunCompleted   RunStatus = "completed"
	RunPartial     RunStatus = "partial"
	RunFailed      RunStatus = "failed"
	RunInterrupted RunStatus = "interrupted"
)

func (RunStatus) Enum() []string {
	return []string{"running", "completed", "partial", "failed", "interrupted"}
}

type TaskStatus string

const (
	TaskPending     TaskStatus = "pending"
	TaskRunning     TaskStatus = "running"
	TaskSucceeded   TaskStatus = "succeeded"
	TaskFailed      TaskStatus = "failed"
	TaskSkipped     TaskStatus = "skipped"
	TaskInterrupted TaskStatus = "interrupted"
)

func (TaskStatus) Enum() []string {
	return []string{"pending", "running", "succeeded", "failed", "skipped", "interrupted"}
}

func (s TaskStatus) Done() bool { return s != TaskPending && s != TaskRunning }

type DirtyPolicy string

const (
	DirtyRefuse  DirtyPolicy = "refuse"
	DirtyHead    DirtyPolicy = "head"
	DirtyInclude DirtyPolicy = "include"
)

func (DirtyPolicy) Enum() []string { return []string{"refuse", "head", "include"} }

// ExportTarget is where `sift export` sends findings. In configuration, an
// empty target means "choose automatically" (see export.ResolveTarget); an
// export index entry always names the concrete target.
type ExportTarget string

const (
	// ExportMarkdown writes one Markdown issue document per finding into
	// the run's export directory.
	ExportMarkdown ExportTarget = "markdown"
	// ExportTkt creates one ticket per finding with the tkt CLI, in the
	// tracker tkt is configured for in the audited repository.
	ExportTkt ExportTarget = "tkt"
)

func (ExportTarget) Enum() []string { return []string{"markdown", "tkt"} }

// CostApproval records why a run was allowed to spend: the outcome of
// checking the high cost estimate against the whole-run budget.
type CostApproval string

const (
	// ApprovalYesFlag: over budget, and --yes was given.
	ApprovalYesFlag CostApproval = "yes_flag"
	// ApprovalPrompt: over budget, and the user agreed at a prompt.
	ApprovalPrompt CostApproval = "prompt"
	// ApprovalWithinBudget: the high estimate did not exceed the budget.
	ApprovalWithinBudget CostApproval = "within_budget"
	// ApprovalNoBudget: no budget is configured (cost.budget_usd is 0).
	ApprovalNoBudget CostApproval = "no_budget"
	// ApprovalUnchecked: over budget, but nothing asked for approval (no
	// gate was wired in). Valid in any state.
	ApprovalUnchecked CostApproval = "unchecked"
)

func (CostApproval) Enum() []string {
	return []string{"yes_flag", "prompt", "within_budget", "no_budget", "unchecked"}
}

type enum interface {
	~string
	Enum() []string
}

// Valid reports whether v is one of its type's enumerated values.
func Valid[T enum](v T) bool { return slices.Contains(v.Enum(), string(v)) }

func rank(values []string, v string) int {
	if i := slices.Index(values, v); i >= 0 {
		return i
	}
	return len(values)
}
