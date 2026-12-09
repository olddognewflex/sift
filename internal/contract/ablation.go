package contract

import (
	"fmt"
	"math"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// KindAblationSpec is a user-authored, pre-registered ablation experiment
// (ADR 0009). Unlike the other artifacts it is YAML written by a person,
// so it has no run_id; `sift ablate` freezes and hashes it before any
// agent runs.
const KindAblationSpec = "ablation_spec"

// Spec limits (ADR 0009 §6, §8).
const (
	AblationMinTasks      = 1
	AblationMaxTasks      = 2
	AblationMinReplicates = 2 // the prune rule needs 2 valid replicates
	AblationMaxReplicates = 10
	AblationMaxConditions = 8 // each one multiplies every task's runs
)

// AblationSpec describes one ablation experiment: the tasks, the
// instruction conditions they run under, and the prune rule, all fixed
// before any agent runs. Fields marked optional in the schema have
// defaults (internal/ablate.ParseSpec).
type AblationSpec struct {
	Kind          string              `json:"kind" yaml:"kind" desc:"Always ablation_spec."`
	SchemaVersion Count               `json:"schema_version" yaml:"schema_version" desc:"Always 1."`
	TaskModel     string              `json:"task_model" yaml:"task_model" desc:"Model the task agents run, in the task harness's naming. Required: it decides the results."`
	Judge         AblationJudge       `json:"judge" yaml:"judge"`
	Replicates    Count               `json:"replicates,omitempty" yaml:"replicates" desc:"Fresh replicates per task and condition. Default 3."`
	Conditions    []AblationCondition `json:"conditions,omitempty" yaml:"conditions" desc:"Instruction conditions. Default A, B and C, defined by inventory kind (ADR 0009 §5)."`
	Rule          AblationRule        `json:"rule,omitempty" yaml:"rule"`
	Tasks         []AblationTask      `json:"tasks" yaml:"tasks" desc:"One or two tasks."`
}

// Count is a whole number in a spec. yaml.v3 truncates 2.5 into an int
// field without complaint; Count refuses anything but an integer.
type Count int

// UnmarshalYAML uses yaml.v3's function form, so this package need not
// import it.
func (c *Count) UnmarshalYAML(unmarshal func(any) error) error {
	var v any
	if err := unmarshal(&v); err != nil {
		return err
	}
	n, ok := v.(int)
	if !ok {
		return fmt.Errorf("%#v (%T) is not a whole number", v, v)
	}
	*c = Count(n)
	return nil
}

// AblationHarness names a harness the spec can select.
type AblationHarness string

func (AblationHarness) Enum() []string { return []string{"claude-code", "kiro"} }

// AblationJudge is the harness and model that grade the replicates. Both
// are required so that no config setting changes them (ADR 0009 §7).
type AblationJudge struct {
	Harness AblationHarness `json:"harness" yaml:"harness"`
	Model   string          `json:"model" yaml:"model" desc:"Must differ from task_model after NormalizeModel; Kiro's auto is refused."`
}

// AblationCondition is one instruction condition. Without keep, it is
// defined by inventory kind, which only A, B and C are. With keep, the
// instruction files whose paths match none of its globs are removed;
// files that are not inventoried instruction files are never removed.
// keep: [] keeps no instruction file. Keep is a pointer so that an empty
// list and an absent one stay distinct through JSON as well as YAML.
// A, B or C with keep is glob-defined: check KindDefined before
// ConditionKinds, and do not describe it by the default's meaning.
type AblationCondition struct {
	Name string    `json:"name" yaml:"name"`
	Keep *[]string `json:"keep,omitempty" yaml:"keep" desc:"Globs over inventoried instruction paths to keep: * matches within a segment, ** matches whole segments. [] keeps none. Omit only for A, B or C, which are then defined by inventory kind."`
}

// KindDefined reports whether c is defined by inventory kind (no keep).
func (c AblationCondition) KindDefined() bool { return c.Keep == nil }

// Globs returns c's keep globs; nil for a kind-defined condition.
func (c AblationCondition) Globs() []string {
	if c.Keep == nil {
		return nil
	}
	return *c.Keep
}

// ConditionKinds returns the inventory kinds a kind-defined condition
// keeps (ADR 0009 §5): A everything, B root and nested instructions and
// domain docs, C root instructions only.
func ConditionKinds(name string) ([]InstructionKind, bool) {
	switch name {
	case "A":
		var all []InstructionKind
		for _, k := range InstructionKind("").Enum() {
			all = append(all, InstructionKind(k))
		}
		return all, true
	case "B":
		return []InstructionKind{InstructionRoot, InstructionNested, InstructionDomainDoc}, true
	case "C":
		return []InstructionKind{InstructionRoot}, true
	}
	return nil, false
}

// AblationMetric is how replicate scores are summarized.
type AblationMetric string

func (AblationMetric) Enum() []string { return []string{"median"} }

// AblationRule is the prune rule as data (ADR 0009 §8).
type AblationRule struct {
	Compare   [][]string     `json:"compare,omitempty" yaml:"compare" desc:"Pairs [larger, smaller]: the larger condition's file set must strictly contain the smaller's. Default [[A, B], [B, C]]."`
	Metric    AblationMetric `json:"metric,omitempty" yaml:"metric" desc:"Default median."`
	MinMargin float64        `json:"min_margin,omitempty" yaml:"min_margin" desc:"Rubric points by which the larger's median must beat the smaller's for keep. Default 2."`
}

// AblationTask is one user-authored task (ADR 0009 §3, §6).
type AblationTask struct {
	ID              string               `json:"id" yaml:"id"`
	Prompt          string               `json:"prompt" yaml:"prompt"`
	BaseRevision    string               `json:"base_revision" yaml:"base_revision" desc:"Full commit ID (40 or 64 lowercase hex digits) the task's conditions are derived from; a branch name could move after the spec is frozen."`
	Timeout         string               `json:"timeout" yaml:"timeout" desc:"Wall-clock limit of one task run, as a Go duration such as 20m."`
	MaxBudgetUSD    float64              `json:"max_budget_usd" yaml:"max_budget_usd" desc:"Spending limit of one task run."`
	Rubric          []RubricCriterion    `json:"rubric" yaml:"rubric"`
	Probes          []AblationProbe      `json:"probes,omitempty" yaml:"probes" desc:"Commands Sift runs against the result, in a sandbox; they need --allow-exec."`
	ProbeOwnedFiles []string             `json:"probe_owned_files,omitempty" yaml:"probe_owned_files" desc:"Paths restored from the base revision before probes run."`
	HiddenFiles     []AblationHiddenFile `json:"hidden_files,omitempty" yaml:"hidden_files" desc:"Files injected after the agent exits, so it never sees them."`
	ProbeEnv        []string             `json:"probe_env,omitempty" yaml:"probe_env" desc:"Environment variable names passed through to probes."`
	CachePaths      []string             `json:"read_only_cache_paths,omitempty" yaml:"read_only_cache_paths" desc:"Clean absolute or ~/ paths probes may read, such as the Go module cache; never / or ~ itself."`
}

// RubricCriterion is one objective grading criterion. A criterion bound
// to a probe gets its points mechanically when the probe passes.
type RubricCriterion struct {
	ID          string  `json:"id" yaml:"id"`
	Description string  `json:"description" yaml:"description"`
	Points      float64 `json:"points" yaml:"points"`
	Probe       string  `json:"probe,omitempty" yaml:"probe" desc:"Name of the probe that awards this criterion's points."`
}

// ProbeExpect is a probe's expected result on the unmodified base.
type ProbeExpect string

func (ProbeExpect) Enum() []string { return []string{"pass", "fail"} }

// AblationProbe is a command Sift runs after the agent exits. It is an
// argument vector, never passed to a shell.
type AblationProbe struct {
	Name       string      `json:"name" yaml:"name"`
	Command    []string    `json:"command" yaml:"command"`
	BaseExpect ProbeExpect `json:"base_expect" yaml:"base_expect" desc:"Result on the unmodified base, checked before any agent runs."`
	Timeout    string      `json:"timeout" yaml:"timeout" desc:"Go duration."`
}

// AblationHiddenFile is a probe file the agent must not see. Its content
// is part of the spec, so it is frozen and hashed with it.
type AblationHiddenFile struct {
	Path    string `json:"path" yaml:"path"`
	Content string `json:"content,omitempty" yaml:"content"`
}

// HasProbes reports whether any task has a probe command, which needs
// --allow-exec (ADR 0009 §1).
func (s AblationSpec) HasProbes() bool {
	return slices.ContainsFunc(s.Tasks, func(t AblationTask) bool { return len(t.Probes) > 0 })
}

// Condition returns the named condition.
func (s AblationSpec) Condition(name string) (AblationCondition, bool) {
	i := slices.IndexFunc(s.Conditions, func(c AblationCondition) bool { return c.Name == name })
	if i < 0 {
		return AblationCondition{}, false
	}
	return s.Conditions[i], true
}

// NormalizeModel makes model names comparable across harnesses (ADR 0009
// §7): lowercase, "." turned into "-", and a leading "claude-" stripped,
// so claude-haiku-5.5 (Kiro) and claude-haiku-5-5 (Claude Code) are equal.
func NormalizeModel(m string) string {
	m = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(m)), ".", "-")
	return strings.TrimPrefix(m, "claude-")
}

var (
	specNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
	envNamePattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	commitPattern   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

func (s AblationSpec) Validate() error {
	var p problems
	if s.Kind != KindAblationSpec {
		p.add("kind", "got %q, want %q", s.Kind, KindAblationSpec)
	}
	if s.SchemaVersion != SchemaVersion {
		p.add("schema_version", "unsupported version %d (supported: %d)", s.SchemaVersion, SchemaVersion)
	}
	p.required("task_model", s.TaskModel)
	checkEnum(&p, "judge.harness", s.Judge.Harness)
	p.required("judge.model", s.Judge.Model)
	task, judge := NormalizeModel(s.TaskModel), NormalizeModel(s.Judge.Model)
	if task == "auto" {
		p.add("task_model", "auto is refused: the model must be explicit")
	}
	if judge == "auto" {
		p.add("judge.model", "auto is refused: the model must be explicit")
	}
	if task != "" && task == judge {
		p.add("judge.model", "%q is the task model %q after normalization; the judge must be a different model", s.Judge.Model, s.TaskModel)
	}
	if r := int(s.Replicates); r < AblationMinReplicates || r > AblationMaxReplicates {
		p.add("replicates", "must be between %d and %d", AblationMinReplicates, AblationMaxReplicates)
	}
	s.validateConditions(&p)
	s.validateRule(&p)
	if n := len(s.Tasks); n < AblationMinTasks || n > AblationMaxTasks {
		p.add("tasks", "has %d entries, want %d or %d", n, AblationMinTasks, AblationMaxTasks)
	}
	ids := map[string]bool{}
	for i, t := range s.Tasks {
		f := fmt.Sprintf("tasks[%d]", i)
		if ids[t.ID] {
			p.add(f+".id", "%q is listed twice", t.ID)
		}
		ids[t.ID] = true
		t.validate(&p, f)
		var total float64
		for _, c := range t.Rubric {
			total += c.Points
		}
		if s.Rule.MinMargin > total {
			p.add("rule.min_margin", "%g exceeds task %s's rubric total %g, so keep could never be reached", s.Rule.MinMargin, t.ID, total)
		}
	}
	return p.err()
}

func (s AblationSpec) validateConditions(p *problems) {
	if n := len(s.Conditions); n < 2 || n > AblationMaxConditions {
		p.add("conditions", "has %d entries, want 2 to %d", n, AblationMaxConditions)
	}
	seen := map[string]bool{}
	for i, c := range s.Conditions {
		f := fmt.Sprintf("conditions[%d]", i)
		switch {
		case !specNamePattern.MatchString(c.Name):
			p.add(f+".name", "%q must be letters, digits, - or _ (at most 64)", c.Name)
		case seen[c.Name]:
			p.add(f+".name", "%q is listed twice", c.Name)
		}
		seen[c.Name] = true
		if _, ok := ConditionKinds(c.Name); c.KindDefined() && !ok {
			p.add(f+".keep", "required: only A, B and C have a kind-defined default")
		}
		for j, g := range c.Globs() {
			if err := checkGlob(g); err != nil {
				p.add(fmt.Sprintf("%s.keep[%d]", f, j), "%v", err)
			}
		}
		unique(p, f+".keep", c.Globs())
	}
}

func (s AblationSpec) validateRule(p *problems) {
	r := s.Rule
	if len(r.Compare) == 0 {
		p.add("rule.compare", "at least one pair is required")
	}
	pairs := map[[2]string]bool{}
	for i, pair := range r.Compare {
		f := fmt.Sprintf("rule.compare[%d]", i)
		if len(pair) != 2 {
			p.add(f, "must be a pair [larger, smaller], got %d names", len(pair))
			continue
		}
		large, small := pair[0], pair[1]
		lc, lok := s.Condition(large)
		sc, sok := s.Condition(small)
		switch {
		case !lok || !sok:
			for _, n := range []string{large, small} {
				if _, ok := s.Condition(n); !ok {
					p.add(f, "names undefined condition %q", n)
				}
			}
			continue
		case large == small:
			p.add(f, "compares %q with itself", large)
			continue
		case pairs[[2]string{large, small}]:
			p.add(f, "[%s, %s] is listed twice", large, small)
		}
		pairs[[2]string{large, small}] = true
		// Kind-defined pairs can be checked here; glob-defined ones need
		// each base revision's inventory (sift ablate --plan).
		if lc.KindDefined() && sc.KindDefined() {
			lk, _ := ConditionKinds(large)
			sk, _ := ConditionKinds(small)
			if len(sk) >= len(lk) || slices.ContainsFunc(sk, func(k InstructionKind) bool { return !slices.Contains(lk, k) }) {
				p.add(f, "%s's kinds %v do not strictly contain %s's %v", large, lk, small, sk)
			}
		}
	}
	checkEnum(p, "rule.metric", r.Metric)
	if !(r.MinMargin > 0) || math.IsInf(r.MinMargin, 0) {
		p.add("rule.min_margin", "must be a positive finite number of rubric points")
	}
}

func (t AblationTask) validate(p *problems, f string) {
	if !specNamePattern.MatchString(t.ID) {
		p.add(f+".id", "%q must be letters, digits, - or _ (at most 64)", t.ID)
	}
	p.required(f+".prompt", t.Prompt)
	if !commitPattern.MatchString(t.BaseRevision) {
		p.add(f+".base_revision", "%q must be a full commit ID (40 or 64 lowercase hex digits)", t.BaseRevision)
	}
	checkDuration(p, f+".timeout", t.Timeout)
	if !(t.MaxBudgetUSD > 0) || math.IsInf(t.MaxBudgetUSD, 0) {
		p.add(f+".max_budget_usd", "must be a positive finite number")
	}
	probes := map[string]bool{}
	for i, pr := range t.Probes {
		g := fmt.Sprintf("%s.probes[%d]", f, i)
		switch {
		case !specNamePattern.MatchString(pr.Name):
			p.add(g+".name", "%q must be letters, digits, - or _ (at most 64)", pr.Name)
		case probes[pr.Name]:
			p.add(g+".name", "%q is listed twice", pr.Name)
		}
		probes[pr.Name] = true
		if len(pr.Command) == 0 || strings.TrimSpace(pr.Command[0]) == "" {
			p.add(g+".command", "required: the program and its arguments")
		} else if slices.Contains(pr.Command, "") {
			p.add(g+".command", "has an empty argument")
		}
		checkEnum(p, g+".base_expect", pr.BaseExpect)
		checkDuration(p, g+".timeout", pr.Timeout)
	}
	if len(t.Rubric) == 0 {
		p.add(f+".rubric", "at least one criterion is required")
	}
	criteria := map[string]bool{}
	for i, c := range t.Rubric {
		g := fmt.Sprintf("%s.rubric[%d]", f, i)
		switch {
		case !specNamePattern.MatchString(c.ID):
			p.add(g+".id", "%q must be letters, digits, - or _ (at most 64)", c.ID)
		case criteria[c.ID]:
			p.add(g+".id", "%q is listed twice", c.ID)
		}
		criteria[c.ID] = true
		p.required(g+".description", c.Description)
		if !(c.Points > 0) || math.IsInf(c.Points, 0) {
			p.add(g+".points", "must be a positive finite number")
		}
		if c.Probe != "" && !probes[c.Probe] {
			p.add(g+".probe", "names undefined probe %q", c.Probe)
		}
	}
	for i, rel := range t.ProbeOwnedFiles {
		if !ValidRelPath(rel) {
			p.add(fmt.Sprintf("%s.probe_owned_files[%d]", f, i), "%q is not a clean relative path", rel)
		}
	}
	unique(p, f+".probe_owned_files", t.ProbeOwnedFiles)
	hidden := map[string]bool{}
	for i, h := range t.HiddenFiles {
		g := fmt.Sprintf("%s.hidden_files[%d].path", f, i)
		switch {
		case !ValidRelPath(h.Path):
			p.add(g, "%q is not a clean relative path", h.Path)
		case hidden[h.Path]:
			p.add(g, "%q is listed twice", h.Path)
		case slices.Contains(t.ProbeOwnedFiles, h.Path):
			p.add(g, "%q is also probe-owned; a path is either restored from the base or injected", h.Path)
		}
		hidden[h.Path] = true
	}
	for i, e := range t.ProbeEnv {
		if !envNamePattern.MatchString(e) {
			p.add(fmt.Sprintf("%s.probe_env[%d]", f, i), "%q is not an environment variable name", e)
		}
	}
	unique(p, f+".probe_env", t.ProbeEnv)
	for i, c := range t.CachePaths {
		rest, home := strings.CutPrefix(c, "~/")
		if (home && !ValidRelPath(rest)) || (!home && (!path.IsAbs(c) || path.Clean(c) != c || c == "/")) {
			p.add(fmt.Sprintf("%s.read_only_cache_paths[%d]", f, i), "%q must be a clean absolute or ~/ path below / or ~", c)
		}
	}
	unique(p, f+".read_only_cache_paths", t.CachePaths)
}

// unique reports each entry of list that repeats an earlier one.
func unique(p *problems, field string, list []string) {
	seen := map[string]bool{}
	for i, v := range list {
		if seen[v] {
			p.add(fmt.Sprintf("%s[%d]", field, i), "%q is listed twice", v)
		}
		seen[v] = true
	}
}

func checkDuration(p *problems, field, v string) {
	if d, err := time.ParseDuration(v); err != nil || d <= 0 {
		p.add(field, "%q must be a positive Go duration such as 20m", v)
	}
}

// checkGlob checks a keep glob: a clean relative slash-separated pattern
// whose segments are path.Match patterns, with ** only as a whole segment.
func checkGlob(g string) error {
	if !ValidRelPath(g) {
		return fmt.Errorf("%q is not a clean relative pattern", g)
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == "**" {
			continue
		}
		if strings.Contains(seg, "**") {
			return fmt.Errorf("%q: ** must be a whole path segment", g)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("%q: %v", g, err)
		}
	}
	return nil
}
