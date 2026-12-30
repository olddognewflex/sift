// Package contract defines Sift's versioned stage-boundary artifacts.
//
// The Go types in this package are the single source of truth: the JSON
// Schemas handed to harnesses and published under schemas/ are generated
// from them, and every artifact read from disk or from an agent is decoded
// strictly and passed through Validate.
package contract

import (
	"encoding/json"
	"time"
)

// Artifact kinds and their current schema versions.
const (
	KindManifest   = "manifest"
	KindDiscovery  = "discovery"
	KindReviewPlan = "review_plan"
	KindReview     = "review"
	KindFindings   = "findings"
	KindDecisions  = "validation_decisions"
	KindExecution  = "agent_execution"
	KindReportMeta = "report_metadata"
	// KindVerification is a verify run's outcome record (ADR 0006).
	KindVerification = "verification"
	// KindExportIndex records what `sift export` wrote for a run.
	KindExportIndex = "export_index"

	SchemaVersion = 1
)

// Header identifies a persisted artifact.
type Header struct {
	Kind          string `json:"kind"`
	SchemaVersion int    `json:"schema_version"`
	RunID         string `json:"run_id"`
}

func NewHeader(kind, runID string) Header {
	return Header{Kind: kind, SchemaVersion: SchemaVersion, RunID: runID}
}

// ---------------------------------------------------------------------------
// Shared building blocks

// Location is a line range in the audited source snapshot.
type Location struct {
	Path      string `json:"path" desc:"Path relative to the repository root, using forward slashes."`
	StartLine int    `json:"start_line" desc:"First line, 1-based."`
	EndLine   int    `json:"end_line" desc:"Last line, inclusive."`
}

// Evidence supports a claim. Source evidence must quote the cited lines
// exactly; execution evidence records what was run and observed.
type Evidence struct {
	Kind        EvidenceKind `json:"kind"`
	Description string       `json:"description" desc:"What this evidence shows and why it supports the claim."`
	Path        string       `json:"path,omitempty" desc:"Source evidence: file path relative to the repository root."`
	StartLine   int          `json:"start_line,omitempty" desc:"Source evidence: first cited line, 1-based."`
	EndLine     int          `json:"end_line,omitempty" desc:"Source evidence: last cited line, inclusive."`
	Excerpt     string       `json:"excerpt,omitempty" desc:"Source evidence: the cited lines copied verbatim from the file."`
	Command     string       `json:"command,omitempty" desc:"Execution evidence: the exact command run."`
	Environment string       `json:"environment,omitempty" desc:"Execution evidence: relevant environment."`
	Result      string       `json:"result,omitempty" desc:"Execution evidence: observed result."`
	Limitations string       `json:"limitations,omitempty" desc:"What this evidence does not establish."`
	Cites       CitedText    `json:"cites,omitempty" desc:"Only on the evidence of a reviewer's instruction finding, never in a validator's additional_evidence: whether this source evidence quotes the instruction or the code that restates, could enforce, or contradicts it. Omit otherwise."`
}

// ---------------------------------------------------------------------------
// Discovery

type Module struct {
	Path           string `json:"path"`
	Name           string `json:"name"`
	Responsibility string `json:"responsibility"`
}

type EntryPoint struct {
	Path        string `json:"path"`
	Description string `json:"description"`
}

type Dependency struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Source  string `json:"source" desc:"Manifest file that declares it, e.g. go.mod."`
}

// DiscoveryReport is the Discovery agent's output.
type DiscoveryReport struct {
	Summary          string       `json:"summary" desc:"Two to four sentences: what the system is and does."`
	Purpose          string       `json:"purpose" desc:"Primary purpose and workflows, as evidenced by the repository."`
	Languages        []string     `json:"languages"`
	Frameworks       []string     `json:"frameworks"`
	EntryPoints      []EntryPoint `json:"entry_points"`
	Modules          []Module     `json:"modules"`
	Dependencies     []Dependency `json:"dependencies"`
	BuildConventions []string     `json:"build_conventions"`
	TestConventions  []string     `json:"test_conventions"`
	CriticalPaths    []string     `json:"critical_paths" desc:"Important execution paths worth reviewing."`
	Unknowns         []string     `json:"unknowns" desc:"Requirements, constraints, or areas that could not be determined."`
	Completeness     Completeness `json:"completeness"`
}

// Discovery is the persisted system discovery context.
type Discovery struct {
	Header
	SourceRevision string          `json:"source_revision"`
	Report         DiscoveryReport `json:"report"`
}

// ---------------------------------------------------------------------------
// Review plan

// ReviewTask is one reviewer invocation, derived deterministically from
// configuration and discovery.
type ReviewTask struct {
	ID       string   `json:"id"`
	Agent    string   `json:"agent"`
	Category Category `json:"category"`
	Focus    []string `json:"focus" desc:"Critical paths and modules highlighted by discovery."`
}

type ReviewPlan struct {
	Header
	Tasks             []ReviewTask `json:"tasks"`
	MaxFindingsPerRun int          `json:"max_findings_per_reviewer"`
}

// ---------------------------------------------------------------------------
// Reviews and findings

// FindingDraft is a reviewer's candidate finding, before Sift assigns
// identity and checks evidence.
type FindingDraft struct {
	Title                string     `json:"title"`
	Claim                string     `json:"claim" desc:"Precise, falsifiable statement of the problem."`
	Locations            []Location `json:"locations"`
	Evidence             []Evidence `json:"evidence"`
	TriggeringConditions string     `json:"triggering_conditions" desc:"Concrete conditions under which the problem manifests."`
	ExpectedImpact       string     `json:"expected_impact"`
	Severity             Severity   `json:"severity"`
	Confidence           Confidence `json:"confidence"`
	Remediation          string     `json:"remediation"`
	Alternatives         string     `json:"alternatives,omitempty" desc:"Other options and their trade-offs."`
	VerificationCriteria string     `json:"verification_criteria" desc:"How to verify that remediation worked."`
	// Instruction is set only on findings of the instructions category.
	Instruction *InstructionClaim `json:"instruction,omitempty" desc:"Instructions reviewer only: the classification of the agent-facing claim. Omit otherwise."`
}

// InstructionClaim classifies a claim made by agent-facing text. Its
// citations are the finding's source evidence items, tagged with cites.
type InstructionClaim struct {
	Class     InstructionClass `json:"class" desc:"restates_code: code, types or config already say it (delete). enforceable: a machine could check it (convert, then delete the prose). contradicted: the code disagrees (fix or delete). judgment: irreducible judgment call (keep only if concise)."`
	Mechanism Mechanism        `json:"mechanism,omitempty" desc:"enforceable only, and required: what would check the rule."`
	Sketch    string           `json:"sketch,omitempty" desc:"enforceable only, and required: a concrete sketch of the check, such as the lint rule or test."`
	Bytes     int              `json:"bytes,omitempty" desc:"Size of the instruction text in bytes. Required for judgment."`
	Tightened string           `json:"tightened,omitempty" desc:"judgment only: shorter wording that keeps the rule."`
}

type Strength struct {
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Locations   []Location `json:"locations"`
}

// ReviewReport is a specialist reviewer's output.
type ReviewReport struct {
	Findings        []FindingDraft `json:"findings"`
	Strengths       []Strength     `json:"strengths"`
	ReviewedScope   []string       `json:"reviewed_scope" desc:"Paths and concerns actually examined."`
	UnreviewedScope []string       `json:"unreviewed_scope" desc:"Relevant areas not examined."`
	Limitations     []string       `json:"limitations"`
}

// Review is a persisted reviewer output.
type Review struct {
	Header
	TaskID   string       `json:"task_id"`
	Agent    string       `json:"agent"`
	Category Category     `json:"category"`
	Report   ReviewReport `json:"report"`
}

// EvidenceCheck is Sift's own mechanical verification of one evidence item,
// or one finding location, against the audited snapshot.
type EvidenceCheck struct {
	Index  int         `json:"index"`
	Status CheckStatus `json:"status"`
	Detail string      `json:"detail"`
	// Actual line range when the excerpt was found elsewhere in the file.
	ActualStartLine int `json:"actual_start_line,omitempty"`
	ActualEndLine   int `json:"actual_end_line,omitempty"`
}

// Finding is a candidate finding with Sift-assigned identity and its current
// validation state.
type Finding struct {
	ID             string   `json:"id"`
	SourceRevision string   `json:"source_revision"`
	Category       Category `json:"category"`
	ReportedBy     string   `json:"reported_by"`
	FindingDraft
	EvidenceChecks []EvidenceCheck `json:"evidence_checks"`
	// One check per location: the file exists and the lines are within it.
	// Absent in runs recorded before locations were checked.
	LocationChecks []EvidenceCheck `json:"location_checks,omitempty"`
	State          ValidationState `json:"validation_state"`
	StateReason    string          `json:"validation_state_reason,omitempty"`
}

// FindingSet is a persisted collection of findings (candidates or final).
type FindingSet struct {
	Header
	Findings []Finding `json:"findings"`
}

// ---------------------------------------------------------------------------
// Validation

// ValidationDecision is Pruv's output for one finding.
type ValidationDecision struct {
	Verdict               Verdict        `json:"verdict"`
	Classification        Classification `json:"classification,omitempty" desc:"Required when verdict is accept."`
	EvidenceAssessment    string         `json:"evidence_assessment" desc:"Whether the cited evidence exists and says what the finding claims."`
	ContradictoryEvidence string         `json:"contradictory_evidence" desc:"What you searched for that could refute the claim, and what you found."`
	TriggerAssessment     string         `json:"trigger_assessment" desc:"Whether the triggering conditions are reachable in practice."`
	ImpactAssessment      string         `json:"impact_assessment"`
	RemediationAssessment string         `json:"remediation_assessment"`
	AdjustedSeverity      Severity       `json:"adjusted_severity,omitempty"`
	AdjustedConfidence    Confidence     `json:"adjusted_confidence,omitempty"`
	AdditionalEvidence    []Evidence     `json:"additional_evidence,omitempty"`
	OpenQuestions         []string       `json:"open_questions,omitempty"`
	Rationale             string         `json:"rationale"`
}

// DecisionRecord is a persisted validation outcome for one finding. The
// original finding is never modified; the gate result is recorded here.
type DecisionRecord struct {
	FindingID        string              `json:"finding_id"`
	Validator        string              `json:"validator"`
	ValidatorVersion string              `json:"validator_version"`
	Decision         *ValidationDecision `json:"decision,omitempty"`
	AdditionalChecks []EvidenceCheck     `json:"additional_evidence_checks,omitempty"`
	FinalState       ValidationState     `json:"final_state"`
	GateReason       string              `json:"gate_reason"`
	Error            string              `json:"error,omitempty"`
}

type DecisionSet struct {
	Header
	Decisions []DecisionRecord `json:"decisions"`
}

// ---------------------------------------------------------------------------
// Verification

// Relocation is the check of one evidence item against a later snapshot
// (ADR 0006 §4). Code may have moved to another file since the audit, so the
// check carries the path where the excerpt was found as well as the lines.
type Relocation struct {
	EvidenceCheck
	ActualPath string `json:"actual_path,omitempty" desc:"Path where the excerpt was found, when it differs from the cited path."`
}

// VerificationRecord is the verify outcome for one finding. The finding's
// audit-time state and evidence are kept in the verify run's findings.json;
// this record holds what was checked at the new revision and why the
// outcome follows.
type VerificationRecord struct {
	FindingID        string              `json:"finding_id"`
	OriginalState    ValidationState     `json:"original_state" desc:"Validation state at the audit: confirmed or supported_risk."`
	Severity         Severity            `json:"severity" desc:"Effective severity at the audit."`
	Confidence       Confidence          `json:"confidence" desc:"Effective confidence at the audit."`
	Relocations      []Relocation        `json:"relocations" desc:"One check per cited evidence item, against the new snapshot."`
	Validator        string              `json:"validator"`
	ValidatorVersion string              `json:"validator_version"`
	Decision         *ValidationDecision `json:"decision,omitempty"`
	AdditionalChecks []Relocation        `json:"additional_evidence_checks,omitempty" desc:"One check per decision.additional_evidence item, against the new snapshot."`
	// The new-code test needs to be auditable after the fact, so the
	// original-snapshot match count of each added excerpt is persisted.
	AdditionalPriorMatches []int         `json:"additional_evidence_prior_matches,omitempty" desc:"Matches of each decision.additional_evidence excerpt across the whole audited snapshot; -1 when it could not be searched."`
	Outcome                VerifyOutcome `json:"outcome"`
	OutcomeReason          string        `json:"outcome_reason"`
	Error                  string        `json:"error,omitempty"`
}

// VerificationSet is a verify run's canonical outcome record
// (artifacts/verification.json).
type VerificationSet struct {
	Header
	Records []VerificationRecord `json:"records"`
}

// ---------------------------------------------------------------------------
// Execution

// ExecutionResult records one agent execution: who ran, how, and what
// happened. It is persisted for every attempt, successful or not.
type ExecutionResult struct {
	Header
	TaskID            string    `json:"task_id"`
	Agent             string    `json:"agent"`
	AgentVersion      string    `json:"agent_version"`
	Attempt           int       `json:"attempt"`
	Succeeded         bool      `json:"succeeded"`
	StartedAt         time.Time `json:"started_at"`
	EndedAt           time.Time `json:"ended_at"`
	DurationMS        int64     `json:"duration_ms"`
	Harness           string    `json:"harness"`
	HarnessVersion    string    `json:"harness_version"`
	Model             string    `json:"model,omitempty"`
	SessionID         string    `json:"session_id,omitempty"`
	CostUSD           float64   `json:"cost_usd,omitempty"`
	NumTurns          int       `json:"num_turns,omitempty"`
	PermissionDenials int       `json:"permission_denials"`
	ExitCode          int       `json:"exit_code"`
	ErrorKind         string    `json:"error_kind,omitempty"`
	Error             string    `json:"error,omitempty"`
	Dir               string    `json:"dir" desc:"Run-relative directory holding prompt and raw output."`
}

// ---------------------------------------------------------------------------
// Manifest

type Repository struct {
	Path            string      `json:"path"`
	Commit          string      `json:"commit"`
	Branch          string      `json:"branch,omitempty"`
	Dirty           bool        `json:"dirty"`
	StatusPorcelain []string    `json:"status_porcelain,omitempty"`
	DirtyPolicy     DirtyPolicy `json:"dirty_policy"`
	DiffSHA256      string      `json:"diff_sha256,omitempty"`
	// SourceRevision identifies exactly what was audited: the commit, plus a
	// snapshot digest suffix when uncommitted content was included.
	SourceRevision string   `json:"source_revision"`
	SnapshotDigest string   `json:"snapshot_digest"`
	SnapshotFiles  int      `json:"snapshot_files"`
	SkippedPaths   []string `json:"skipped_paths,omitempty"`
}

type HarnessInfo struct {
	Name         string   `json:"name"`
	Binary       string   `json:"binary"`
	Version      string   `json:"version"`
	Model        string   `json:"model,omitempty"`
	Capabilities []string `json:"capabilities"`
}

type AgentRef struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Source  string `json:"source"`
	Model   string `json:"model,omitempty"`
}

// Policy records the execution policy and how it was enforced.
type Policy struct {
	Tools            []string `json:"tools"`
	CommandExecution bool     `json:"command_execution"`
	Network          bool     `json:"network"`
	Enforcement      []string `json:"enforcement"`
	Unenforced       []string `json:"unenforced"`
}

// TaskReport is the ID of the task that writes the report. It is the last
// task of every run and depends on all the others, so it has not finished
// when the run outcome is decided or the report is generated; see
// Manifest.IncompleteTasks.
const TaskReport = "report"

type TaskState struct {
	ID         string     `json:"id"`
	DependsOn  []string   `json:"depends_on,omitempty"`
	Status     TaskStatus `json:"status"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	Error      string     `json:"error,omitempty"`
	Artifacts  []string   `json:"artifacts,omitempty"`
	Executions []string   `json:"executions,omitempty" desc:"Run-relative paths of execution results."`
}

// VerifyTarget links a verify run to the audit run it re-checks. The
// original run is never modified; the link lives only in the verify run.
type VerifyTarget struct {
	Run            string   `json:"run" desc:"ID of the audit run being verified."`
	SourceRevision string   `json:"source_revision" desc:"The original run's repository.source_revision."`
	SnapshotDigest string   `json:"snapshot_digest" desc:"The original run's repository.snapshot_digest."`
	Findings       []string `json:"findings" desc:"IDs of the findings verified, sorted and unique."`
	FindingsSHA256 string   `json:"findings_sha256" desc:"SHA-256 of the original run's artifacts/findings.json."`
}

type Integrity struct {
	RepositoryUnchanged bool   `json:"repository_unchanged"`
	Detail              string `json:"detail"`
}

type Manifest struct {
	Header
	SiftVersion string          `json:"sift_version"`
	Status      RunStatus       `json:"status"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	FinishedAt  *time.Time      `json:"finished_at,omitempty"`
	PID         int             `json:"pid"`
	Host        string          `json:"host"`
	Repository  Repository      `json:"repository"`
	Config      json.RawMessage `json:"config"`
	Harness     HarnessInfo     `json:"harness"`
	Agents      []AgentRef      `json:"agents"`
	Policy      Policy          `json:"policy"`
	Tasks       []TaskState     `json:"tasks"`
	Integrity   *Integrity      `json:"integrity,omitempty"`
	Warnings    []string        `json:"warnings,omitempty"`
	// Verifies links a verify run to the audit run it re-checks (ADR 0006).
	// It is nil for audit runs.
	Verifies *VerifyTarget `json:"verifies,omitempty"`
	// Cost is the pre-run estimate and the spend observed; absent in runs
	// recorded before cost estimates existed.
	Cost *RunCost `json:"cost,omitempty"`
	// Ablation is set on `sift ablate` runs (ADR 0009) and absent on audit
	// and verify runs.
	Ablation *AblationRun `json:"ablation,omitempty"`
}

// AblationRun is an ablation run's manifest section. The frozen spec and
// its hash are recorded before anything executes; later stages read only
// that copy, after checking the hash.
type AblationRun struct {
	SpecPath   string    `json:"spec_path" desc:"Run-relative path of the frozen spec: the user's bytes, unchanged."`
	SpecSHA256 string    `json:"spec_sha256" desc:"SHA-256 of the frozen spec, recorded when it was frozen."`
	FrozenAt   time.Time `json:"frozen_at"`
}

// CostRates are the configured per-unit rates a cost estimate was computed
// from.
type CostRates struct {
	DiscoveryUSD  float64 `json:"discovery_usd" desc:"One discovery execution."`
	FileReviewUSD float64 `json:"file_review_usd" desc:"One reviewer execution, per snapshot file."`
	PruvCallUSD   float64 `json:"pruv_call_usd" desc:"One Pruv execution."`
	TaskRunUSD    float64 `json:"task_run_usd,omitempty" desc:"Ablation estimates only: one task run."`
	JudgeCallUSD  float64 `json:"judge_call_usd,omitempty" desc:"Ablation estimates only: one judge call."`
}

// AblationCostEstimate is the breakdown of an ablation estimate (model
// ablation/v1, ADR 0009 §9). Task runs and judge calls may run on
// harnesses that differ in whether they enforce a per-execution budget.
type AblationCostEstimate struct {
	Tasks               int     `json:"tasks"`
	Conditions          int     `json:"conditions"`
	Replicates          int     `json:"replicates"`
	TaskRuns            int     `json:"task_runs" desc:"tasks × conditions × replicates."`
	JudgeCalls          int     `json:"judge_calls" desc:"One per task run."`
	TaskEnforcesBudget  bool    `json:"task_enforces_budget" desc:"Whether the task harness enforces each task's max_budget_usd; the high end then uses it."`
	JudgeEnforcesBudget bool    `json:"judge_enforces_budget" desc:"Whether the judge harness enforces agents.max_budget_usd; the high end then uses it."`
	CanaryUSD           float64 `json:"canary_usd" desc:"The per-run canary call's fixed cap."`
	TasksLowUSD         float64 `json:"tasks_low_usd"`
	TasksHighUSD        float64 `json:"tasks_high_usd"`
	JudgeLowUSD         float64 `json:"judge_low_usd"`
	JudgeHighUSD        float64 `json:"judge_high_usd"`
}

// CostEstimate is a pre-run cost estimate (internal/cost). It carries its
// breakdown so it can be displayed and calibrated from the record alone.
type CostEstimate struct {
	Kind                  string    `json:"kind" desc:"What was estimated: audit, verify, total, or ablation."`
	Model                 string    `json:"model" desc:"Cost model version."`
	Files                 int       `json:"files" desc:"Snapshot files the reviewers read."`
	Reviewers             int       `json:"reviewers"`
	PruvCallsLow          int       `json:"pruv_calls_low"`
	PruvCallsHigh         int       `json:"pruv_calls_high"`
	Rates                 CostRates `json:"rates"`
	HarnessEnforcesBudget bool      `json:"harness_enforces_budget" desc:"Whether each term was capped at the per-execution agents.max_budget_usd."`
	DiscoveryUSD          float64   `json:"discovery_usd"`
	ReviewersUSD          float64   `json:"reviewers_usd"`
	PruvLowUSD            float64   `json:"pruv_low_usd"`
	PruvHighUSD           float64   `json:"pruv_high_usd"`
	LowUSD                float64   `json:"low_usd"`
	HighUSD               float64   `json:"high_usd"`
	// Ablation is set exactly when kind is ablation.
	Ablation *AblationCostEstimate `json:"ablation,omitempty"`
}

// CostActual is the spend observed during a run.
type CostActual struct {
	USD                float64 `json:"usd" desc:"Sum of the cost every execution reported; executions that reported none add nothing."`
	Executions         int     `json:"executions" desc:"Agent executions, every attempt included."`
	ReportedExecutions int     `json:"reported_executions" desc:"Executions that reported a non-zero cost."`
	PruvExecutions     int     `json:"pruv_executions"`
	Candidates         int     `json:"candidates" desc:"Candidate findings sent to validation."`
}

// RunCost records a run's estimate, the budget and approval it ran under,
// and its actual spend, so the cost model can be calibrated.
type RunCost struct {
	Estimate  CostEstimate `json:"estimate"`
	BudgetUSD float64      `json:"budget_usd" desc:"Whole-run budget (cost.budget_usd); 0 means no budget."`
	Approval  CostApproval `json:"approval"`
	Actual    CostActual   `json:"actual"`
}

// Task returns the named task state, or nil.
func (m *Manifest) Task(id string) *TaskState {
	for i := range m.Tasks {
		if m.Tasks[i].ID == id {
			return &m.Tasks[i]
		}
	}
	return nil
}

// IncompleteTasks returns, in order, the tasks that left a gap in the
// run: those that neither succeeded nor were skipped. It leaves out the
// report task (TaskReport), which has not finished when the run outcome
// is decided or the report is written, whatever status it holds.
//
// A skipped task is not a gap. It either skipped itself with nothing to
// do, or the scheduler skipped it because a dependency did not succeed,
// and then that dependency is incomplete itself (or skipped itself,
// leaving nothing to do downstream either).
func (m *Manifest) IncompleteTasks() []TaskState {
	var out []TaskState
	for _, t := range m.Tasks {
		if t.ID != TaskReport && t.Status != TaskSucceeded && t.Status != TaskSkipped {
			out = append(out, t)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Report

type ReportMeta struct {
	Header
	GeneratedAt    time.Time               `json:"generated_at"`
	RunStatus      RunStatus               `json:"run_status"`
	Partial        bool                    `json:"partial"`
	SourceRevision string                  `json:"source_revision"`
	Files          []string                `json:"files"`
	StateCounts    map[ValidationState]int `json:"state_counts"`
	Limitations    []string                `json:"limitations"`
	// Verify runs only: the audit run re-checked and the number of
	// findings per outcome.
	VerifiesRun   string                `json:"verifies_run,omitempty"`
	OutcomeCounts map[VerifyOutcome]int `json:"outcome_counts,omitempty"`
}

// ---------------------------------------------------------------------------
// Export

// ExportEntry records one finding exported to one target. A finding has at
// most one entry per target.
type ExportEntry struct {
	FindingID   string       `json:"finding_id"`
	Fingerprint string       `json:"fingerprint" desc:"Stable identity of the finding across runs: sift- and 12 hex digits."`
	Target      ExportTarget `json:"target"`
	File        string       `json:"file,omitempty" desc:"Markdown target: run-relative path of the issue document."`
	Key         string       `json:"key,omitempty" desc:"tkt target: key of the finding's ticket, such as SIFT-25."`
	Labeled     bool         `json:"labeled,omitempty" desc:"tkt target: the ticket carries the sift and fingerprint labels."`
	SourceRun   string       `json:"source_run,omitempty" desc:"tkt target: the earlier run whose ticket this export reused instead of creating one."`
	Pending     bool         `json:"pending,omitempty" desc:"tkt target: a create was started but its ticket key was never recorded; a ticket may exist."`
	ExportedAt  time.Time    `json:"exported_at" desc:"When the exported document last changed, or the ticket was created or reused."`
}

// ExportIndex is the persisted record of a run's exports
// (export/index.json). Re-exporting replaces a finding's entry for that
// target instead of adding another.
type ExportIndex struct {
	Header
	Entries []ExportEntry `json:"entries"`
}
