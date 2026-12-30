// Package config loads and validates Sift's YAML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/olddognewflex/sift/internal/contract"
)

// DefaultFile is the configuration file name looked up in the working
// directory when no --config flag is given.
const DefaultFile = "sift.yaml"

// Known reviewer and harness names. Keeping these fixed (rather than
// discovering them) makes an invalid config fail before any run starts.
// Reviewers come from the registry in contract.Reviewers.
var (
	KnownReviewers = contract.ReviewerNames()
	KnownHarnesses = []string{"claude-code", "kiro"}
)

type Config struct {
	Version int           `yaml:"version" json:"version"`
	Storage StorageConfig `yaml:"storage" json:"storage"`
	Harness HarnessConfig `yaml:"harness" json:"harness"`
	Audit   AuditConfig   `yaml:"audit" json:"audit"`
	Agents  AgentsConfig  `yaml:"agents" json:"agents"`
	Cost    CostConfig    `yaml:"cost" json:"cost"`
	Export  ExportConfig  `yaml:"export" json:"export"`
}

type StorageConfig struct {
	// RunsDir holds audit runs. It must be outside any audited repository.
	RunsDir string `yaml:"runs_dir" json:"runs_dir"`
}

type HarnessConfig struct {
	Name string `yaml:"name" json:"name"`
	// Binary is the harness executable; empty uses the harness's own
	// command (claude, kiro-cli).
	Binary string `yaml:"binary" json:"binary"`
	// Model is passed to the harness; empty means the harness default.
	Model string `yaml:"model" json:"model"`
}

type AuditConfig struct {
	DirtyPolicy            contract.DirtyPolicy `yaml:"dirty_policy" json:"dirty_policy"`
	Reviewers              []string             `yaml:"reviewers" json:"reviewers"`
	MaxFindingsPerReviewer int                  `yaml:"max_findings_per_reviewer" json:"max_findings_per_reviewer"`
	MaxParallelAgents      int                  `yaml:"max_parallel_agents" json:"max_parallel_agents"`
}

type AgentsConfig struct {
	// Dir overrides the built-in agent definitions; empty uses built-ins.
	Dir          string                   `yaml:"dir" json:"dir"`
	Timeout      Duration                 `yaml:"timeout" json:"timeout"`
	MaxBudgetUSD float64                  `yaml:"max_budget_usd" json:"max_budget_usd"`
	Retries      int                      `yaml:"retries" json:"retries"`
	Overrides    map[string]AgentOverride `yaml:"overrides" json:"overrides,omitempty"`
}

type AgentOverride struct {
	Model        string   `yaml:"model" json:"model,omitempty"`
	Timeout      Duration `yaml:"timeout" json:"timeout,omitempty"`
	MaxBudgetUSD float64  `yaml:"max_budget_usd" json:"max_budget_usd,omitempty"`
}

// CostConfig drives the pre-run cost estimate (internal/cost) and the
// whole-run budget it is checked against.
type CostConfig struct {
	// BudgetUSD is the whole-run budget; 0 disables the check. It is
	// separate from agents.max_budget_usd, which caps one execution.
	BudgetUSD float64 `yaml:"budget_usd" json:"budget_usd"`
	// ExpectedFindingsPerReviewer sets the low end of the estimate; the high
	// end assumes audit.max_findings_per_reviewer.
	ExpectedFindingsPerReviewer int       `yaml:"expected_findings_per_reviewer" json:"expected_findings_per_reviewer"`
	Rates                       CostRates `yaml:"rates" json:"rates"`
}

// CostRates are the per-unit prices the estimate multiplies out.
type CostRates struct {
	DiscoveryUSD  float64 `yaml:"discovery_usd" json:"discovery_usd"`
	FileReviewUSD float64 `yaml:"file_review_usd" json:"file_review_usd"`
	PruvCallUSD   float64 `yaml:"pruv_call_usd" json:"pruv_call_usd"`
	// TaskRunUSD and JudgeCallUSD price one ablation task run and one
	// judge call (sift ablate, ADR 0009 §9).
	TaskRunUSD   float64 `yaml:"task_run_usd" json:"task_run_usd"`
	JudgeCallUSD float64 `yaml:"judge_call_usd" json:"judge_call_usd"`
}

// ExportConfig controls `sift export`.
type ExportConfig struct {
	// Target is where findings are exported. Empty chooses automatically:
	// tkt when tkt is configured for the audited repository, else markdown
	// (export.ResolveTarget).
	Target contract.ExportTarget `yaml:"target" json:"target"`
}

// Duration is a time.Duration written as a Go duration string ("15m").
type Duration time.Duration

func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: invalid duration %q", n.Line, n.Value)
	}
	*d = Duration(v)
	return nil
}

func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }
func (d Duration) MarshalText() ([]byte, error) {
	return []byte(time.Duration(d).String()), nil
}

// Default returns the documented default configuration.
func Default() Config {
	return Config{
		Version: 1,
		Storage: StorageConfig{RunsDir: "~/.sift/runs"},
		Harness: HarnessConfig{Name: "claude-code"},
		Audit: AuditConfig{
			DirtyPolicy:            contract.DirtyRefuse,
			Reviewers:              contract.DefaultReviewerNames(),
			MaxFindingsPerReviewer: 8,
			MaxParallelAgents:      2,
		},
		Agents: AgentsConfig{
			Timeout:      Duration(20 * time.Minute),
			MaxBudgetUSD: 3,
			Retries:      1,
		},
		Cost: CostConfig{
			BudgetUSD:                   15,
			ExpectedFindingsPerReviewer: 4,
			Rates: CostRates{
				DiscoveryUSD: 0.50, FileReviewUSD: 0.02, PruvCallUSD: 0.30,
				TaskRunUSD: 0.50, JudgeCallUSD: 0.20,
			},
		},
	}
}

// Load reads path, applying values over the defaults. An empty path loads
// ./sift.yaml when present and the defaults otherwise.
func Load(path string) (Config, string, error) {
	explicit := path != ""
	if !explicit {
		path = DefaultFile
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !explicit {
		cfg := Default()
		return cfg, "", cfg.Validate()
	}
	if err != nil {
		return Config{}, "", fmt.Errorf("read config: %w", err)
	}
	cfg, err := Parse(data)
	if err != nil {
		return Config{}, "", fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, path, nil
}

// Parse decodes YAML over the defaults, rejecting unknown keys, and validates.
func Parse(data []byte) (Config, error) {
	cfg := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	return cfg, cfg.Validate()
}

func (c Config) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if c.Version != 1 {
		bad("version: unsupported %d (supported: 1)", c.Version)
	}
	if strings.TrimSpace(c.Storage.RunsDir) == "" {
		bad("storage.runs_dir: required")
	}
	if !slices.Contains(KnownHarnesses, c.Harness.Name) {
		bad("harness.name: %q is not one of %v", c.Harness.Name, KnownHarnesses)
	}
	if !contract.Valid(c.Audit.DirtyPolicy) {
		bad("audit.dirty_policy: %q is not one of %v", c.Audit.DirtyPolicy, c.Audit.DirtyPolicy.Enum())
	}
	if len(c.Audit.Reviewers) == 0 {
		bad("audit.reviewers: at least one reviewer is required")
	}
	seen := map[string]bool{}
	for _, r := range c.Audit.Reviewers {
		if !slices.Contains(KnownReviewers, r) {
			bad("audit.reviewers: %q is not one of %v", r, KnownReviewers)
		}
		if seen[r] {
			bad("audit.reviewers: %q is listed twice", r)
		}
		seen[r] = true
	}
	if c.Audit.MaxFindingsPerReviewer < 1 || c.Audit.MaxFindingsPerReviewer > 50 {
		bad("audit.max_findings_per_reviewer: must be between 1 and 50")
	}
	if c.Audit.MaxParallelAgents < 1 || c.Audit.MaxParallelAgents > 8 {
		bad("audit.max_parallel_agents: must be between 1 and 8")
	}
	if c.Agents.Timeout <= 0 {
		bad("agents.timeout: must be positive")
	}
	if !(c.Agents.MaxBudgetUSD > 0) || math.IsInf(c.Agents.MaxBudgetUSD, 0) {
		bad("agents.max_budget_usd: must be a positive finite number")
	}
	if c.Agents.Retries < 0 || c.Agents.Retries > 3 {
		bad("agents.retries: must be between 0 and 3")
	}
	for name, o := range c.Agents.Overrides {
		if o.Timeout < 0 || !nonNegative(o.MaxBudgetUSD) {
			bad("agents.overrides.%s: timeout and max_budget_usd must not be negative, and max_budget_usd must be finite", name)
		}
	}
	if !nonNegative(c.Cost.BudgetUSD) {
		bad("cost.budget_usd: must be a non-negative finite number (0 disables the budget)")
	}
	if n := c.Cost.ExpectedFindingsPerReviewer; n < 0 || n > 50 {
		bad("cost.expected_findings_per_reviewer: must be between 0 and 50")
	}
	r := c.Cost.Rates
	if !nonNegative(r.DiscoveryUSD) || !nonNegative(r.FileReviewUSD) || !nonNegative(r.PruvCallUSD) ||
		!nonNegative(r.TaskRunUSD) || !nonNegative(r.JudgeCallUSD) {
		bad("cost.rates: rates must be non-negative finite numbers")
	}
	if t := c.Export.Target; t != "" && !contract.Valid(t) {
		bad("export.target: %q is not one of %v (empty chooses automatically)", t, t.Enum())
	}
	return errors.Join(errs...)
}

// nonNegative reports whether v is a finite number >= 0 (YAML accepts .nan
// and .inf, which would poison every comparison made with them).
func nonNegative(v float64) bool { return v >= 0 && !math.IsInf(v, 0) }

// Limits returns the effective model, timeout, and budget for an agent.
func (c Config) Limits(agent string) (model string, timeout time.Duration, budget float64) {
	model, timeout, budget = c.Harness.Model, time.Duration(c.Agents.Timeout), c.Agents.MaxBudgetUSD
	if o, ok := c.Agents.Overrides[agent]; ok {
		if o.Model != "" {
			model = o.Model
		}
		if o.Timeout > 0 {
			timeout = time.Duration(o.Timeout)
		}
		if o.MaxBudgetUSD > 0 {
			budget = o.MaxBudgetUSD
		}
	}
	return model, timeout, budget
}

// RunsDir returns the absolute runs directory, expanding a leading "~".
func (c Config) RunsDir() (string, error) {
	return ExpandPath(c.Storage.RunsDir)
}

// ExpandPath expands a leading "~/" and makes p absolute.
func ExpandPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("expand %q: %w", p, err)
		}
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return filepath.Abs(p)
}

// Template is the file written by `sift init`. Every key is documented and
// set to its default; tests assert that it parses to Default().
const Template = `# Sift configuration. All values shown are the defaults.
version: 1

storage:
  # Where audit runs (manifests, artifacts, reports, source snapshots) are
  # stored. Must be outside any repository you audit.
  runs_dir: ~/.sift/runs

harness:
  # Agent execution harness. Supported:
  #   claude-code - Claude Code (enforces max_budget_usd)
  #   kiro        - Kiro CLI (cannot enforce max_budget_usd; see ADR 0005)
  name: claude-code
  # Harness executable, resolved via PATH when not absolute. Empty uses the
  # harness's own command: claude or kiro-cli.
  binary: ""
  # Model passed to the harness, in the harness's own naming (e.g. sonnet
  # for claude-code, claude-sonnet-5.5 for kiro). Empty uses the harness
  # default.
  model: ""

audit:
  # What to do when the repository has uncommitted changes:
  #   refuse  - stop with an error (default)
  #   head    - audit the last commit only; uncommitted changes are ignored
  #   include - audit the working tree; the diff is recorded in the run
  dirty_policy: refuse
  # Specialist reviewers to run. Supported: architecture, correctness, instructions, testing.
  # instructions is opt-in: it reviews agent-facing text (AGENTS.md,
  # CLAUDE.md, skills, rules, design docs) for claims that restate the
  # code, could be enforced by a tool, or are contradicted by the code. It
  # recommends deletions and enforcement and never edits the repository.
  # It is skipped when the snapshot has no such files. Adding it raises
  # the cost estimate by one reviewer execution and up to
  # max_findings_per_reviewer Pruv executions.
  # testing is opt-in at the same added cost: it reports critical and
  # failure paths no test exercises, and tests that cannot fail.
  reviewers: [architecture, correctness]
  # Upper bound on candidate findings each reviewer may report.
  max_findings_per_reviewer: 8
  # Agent executions allowed to run at the same time.
  max_parallel_agents: 2

agents:
  # Directory of agent definition overrides (<name>.md). Empty uses the
  # definitions built into this sift binary.
  dir: ""
  # Wall-clock limit for one agent execution.
  timeout: 20m
  # Spending limit for one agent execution, enforced by the harness. It
  # does not cap the whole run; see cost.budget_usd for that. The kiro
  # harness cannot enforce it; there, only the timeout bounds spend.
  max_budget_usd: 3
  # Extra attempts after a process failure or invalid structured output.
  # Timeouts, cancellations, and budget exhaustion are not retried.
  retries: 1
  # Per-agent overrides of model, timeout, and max_budget_usd. "judge" is
  # the ablation judge (sift ablate); its max_budget_usd caps each call.
  # e.g.:
  # overrides:
  #   pruv: {model: opus, timeout: 10m}
  overrides: {}

cost:
  # Whole-run budget in USD for the cost estimate Sift prints before any
  # agent runs. A run whose high estimate exceeds it needs confirmation:
  # asked when stdin and stderr are terminals, --yes otherwise (without
  # it, the run is refused).
  # 0 disables the check. This is separate from agents.max_budget_usd,
  # which caps one agent execution.
  # The default never stops a claude-code run at default settings, whose
  # per-execution caps bound the estimate at $11.30.
  budget_usd: 15
  # Findings each reviewer is expected to report: the low end of the
  # estimate. The high end assumes audit.max_findings_per_reviewer.
  expected_findings_per_reviewer: 4
  # Per-unit rates the estimate multiplies out. They are guesses until
  # calibrated: compare cost.estimate with cost.actual in run manifests.
  rates:
    # One discovery execution.
    discovery_usd: 0.50
    # One reviewer execution, per snapshot file.
    file_review_usd: 0.02
    # One Pruv execution (one per candidate finding).
    pruv_call_usd: 0.30
    # sift ablate (experimental, ADR 0009): one task run, and one judge
    # call. Uncalibrated guesses.
    task_run_usd: 0.50
    judge_call_usd: 0.20

export:
  # Where sift export sends findings. Supported:
  #   markdown - one issue document per finding in <run>/export/, with
  #              front matter that tkt apply accepts
  #   tkt      - one ticket per finding, created with the tkt CLI in the
  #              audited repository and labelled sift and sift-<fingerprint>
  # Empty chooses automatically: tkt when tkt is on PATH and configured for
  # the audited repository (tkt cfg ticketing.provider succeeds there; tkt
  # also finds a config in a parent directory or TKT_CONFIG) with a provider
  # whose tkt edit can add labels (today only markdown), otherwise
  # markdown, with a note on stderr.
  target: ""
`
