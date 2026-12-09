package ablate

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/schema"
)

// The published schema is generated from json tags while specs are read
// through yaml tags, so the two must name every field alike.
func TestSpecTagsAgree(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		for rt.Kind() == reflect.Slice || rt.Kind() == reflect.Pointer {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		for i := range rt.NumField() {
			f := rt.Field(i)
			j, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if y := f.Tag.Get("yaml"); y != j {
				t.Errorf("%s.%s: yaml tag %q, json name %q", rt.Name(), f.Name, y, j)
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[contract.AblationSpec]())
}

// A parsed spec conforms to the published schema.
func TestParsedSpecMatchesSchema(t *testing.T) {
	s, err := ParseSpec([]byte(validSpec))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := schema.For[contract.AblationSpec]("")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(doc, data); err != nil {
		t.Error(err)
	}
}

// specHeader and taskEntry make up validSpec, a minimal spec that relies
// on every default.
const specHeader = `kind: ablation_spec
schema_version: 1
task_model: claude-haiku-5-5
judge:
  harness: claude-code
  model: claude-sonnet-5-5
`

const validSpec = specHeader + "tasks:\n" + taskEntry

const taskEntry = `  - id: add-flag
    prompt: Add a --verbose flag to the CLI.
    base_revision: 0123456789abcdef0123456789abcdef01234567
    timeout: 20m
    max_budget_usd: 1.5
    rubric:
      - id: works
        description: The flag exists and prints more detail.
        points: 3
        probe: tests
      - id: docs
        description: The README documents the flag.
        points: 1
    probes:
      - name: tests
        command: [go, test, ./...]
        base_expect: pass
        timeout: 5m
`

func TestParseSpecAppliesDefaults(t *testing.T) {
	s, err := ParseSpec([]byte(validSpec))
	if err != nil {
		t.Fatal(err)
	}
	if s.Replicates != 3 || s.Rule.Metric != "median" || s.Rule.MinMargin != 2 {
		t.Errorf("defaults not applied: replicates %d, metric %q, margin %v", s.Replicates, s.Rule.Metric, s.Rule.MinMargin)
	}
	var names []string
	for _, c := range s.Conditions {
		if !c.KindDefined() {
			t.Errorf("default condition %s has keep globs", c.Name)
		}
		names = append(names, c.Name)
	}
	if got := strings.Join(names, ","); got != "A,B,C" {
		t.Errorf("conditions = %s, want A,B,C", got)
	}
	if len(s.Rule.Compare) != 2 || strings.Join(s.Rule.Compare[0], ",") != "A,B" || strings.Join(s.Rule.Compare[1], ",") != "B,C" {
		t.Errorf("compare = %v, want [[A B] [B C]]", s.Rule.Compare)
	}
	if !s.HasProbes() {
		t.Error("HasProbes = false")
	}
}

func TestParseSpecOverrides(t *testing.T) {
	spec := validSpec + `replicates: 5
conditions:
  - name: A
  - name: C
  - name: none
    keep: []
  - name: docs
    keep: ["docs/**", "AGENTS.md"]
rule:
  compare: [[A, C], [C, none], [A, docs]]
`
	s, err := ParseSpec([]byte(spec))
	if err != nil {
		t.Fatal(err)
	}
	if s.Replicates != 5 || len(s.Conditions) != 4 || len(s.Rule.Compare) != 3 {
		t.Fatalf("overrides not applied: %+v", s)
	}
	// The rule's other fields keep their defaults.
	if s.Rule.Metric != "median" || s.Rule.MinMargin != 2 {
		t.Errorf("rule defaults lost: %+v", s.Rule)
	}
	none, _ := s.Condition("none")
	if none.KindDefined() || none.Globs() == nil || len(none.Globs()) != 0 {
		t.Errorf("keep: [] must be glob-defined and keep nothing, got %#v", none.Keep)
	}
}

func TestParseSpecRejects(t *testing.T) {
	replace := func(old, new string) string {
		if !strings.Contains(validSpec, old) {
			t.Fatalf("fixture lacks %q", old)
		}
		return strings.Replace(validSpec, old, new, 1)
	}
	tests := []struct {
		name, spec, want string
	}{
		{"unknown top-level field", validSpec + "budget: 3\n", "field budget not found"},
		{"unknown nested field", replace("    timeout: 20m\n", "    timeout: 20m\n    retries: 2\n"), "field retries not found"},
		{"kinds override is not a field", validSpec + "conditions:\n  - name: A\n  - name: D\n    kinds: [root_instructions]\n", "field kinds not found"},
		{"duplicate key", validSpec + "replicates: 3\nreplicates: 4\n", "already defined"},
		{"empty", "", "empty"},
		{"two documents", validSpec + "---\nkind: ablation_spec\n", "more than one YAML document"},
		{"wrong kind", replace("kind: ablation_spec", "kind: manifest"), `kind: got "manifest"`},
		{"wrong schema version", replace("schema_version: 1", "schema_version: 2"), "schema_version: unsupported version 2"},
		{"missing rubric", replace(`    rubric:
      - id: works
        description: The flag exists and prints more detail.
        points: 3
        probe: tests
      - id: docs
        description: The README documents the flag.
        points: 1
`, ""), "tasks[0].rubric: at least one criterion is required"},
		{"compare names an undefined condition", validSpec + "rule:\n  compare: [[A, D]]\n", `rule.compare[0]: names undefined condition "D"`},
		{"default compare names a dropped condition", validSpec + "conditions:\n  - name: A\n  - name: B\n", `rule.compare[1]: names undefined condition "C"`},
		{"compare is not a pair", validSpec + "rule:\n  compare: [[A, B, C]]\n", "must be a pair"},
		{"compare with itself", validSpec + "rule:\n  compare: [[A, A]]\n", "compares \"A\" with itself"},
		{"kind pair not nested", validSpec + "rule:\n  compare: [[C, B]]\n", "C's kinds [root_instructions] do not strictly contain B's"},
		{"judge equals task model", replace("model: claude-sonnet-5-5", "model: claude-haiku-5-5"), "the judge must be a different model"},
		{"judge equals task model after normalization", replace("model: claude-sonnet-5-5", "model: claude-haiku-5.5"), "the judge must be a different model"},
		{"judge equals task model without prefix or case", replace("model: claude-sonnet-5-5", "model: Haiku-5.5"), "the judge must be a different model"},
		{"kiro auto judge", replace("harness: claude-code\n  model: claude-sonnet-5-5", "harness: kiro\n  model: auto"), "judge.model: auto is refused"},
		{"auto task model", replace("task_model: claude-haiku-5-5", "task_model: Auto"), "task_model: auto is refused"},
		{"missing task model", replace("task_model: claude-haiku-5-5\n", ""), "task_model: required"},
		{"unknown judge harness", replace("harness: claude-code", "harness: codex"), "judge.harness"},
		{"probe binding names an undefined probe", replace("probe: tests", "probe: lint"), `names undefined probe "lint"`},
		{"too many tasks", validSpec + taskCopy("t2") + taskCopy("t3"), "tasks: has 3 entries"},
		{"duplicate task id", validSpec + taskEntry, `tasks[1].id: "add-flag" is listed twice`},
		{"no tasks", specHeader + "tasks: []\n", "tasks: has 0 entries"},
		{"one replicate", validSpec + "replicates: 1\n", "replicates: must be between 2 and 10"},
		{"zero margin", validSpec + "rule:\n  min_margin: 0\n", "rule.min_margin"},
		{"unknown metric", validSpec + "rule:\n  metric: mean\n", "rule.metric"},
		{"custom condition without keep", validSpec + "conditions:\n  - name: A\n  - name: D\nrule:\n  compare: [[A, D]]\n", "conditions[1].keep: required"},
		{"bad keep glob", validSpec + "conditions:\n  - name: A\n  - name: D\n    keep: [\"../x\"]\nrule:\n  compare: [[A, D]]\n", "not a clean relative pattern"},
		{"partial ** keep glob", validSpec + "conditions:\n  - name: A\n  - name: D\n    keep: [\"docs/a**\"]\nrule:\n  compare: [[A, D]]\n", "** must be a whole path segment"},
		{"duplicate condition", validSpec + "conditions:\n  - name: A\n  - name: A\nrule:\n  compare: [[A, A]]\n", "\"A\" is listed twice"},
		{"bad timeout", replace("timeout: 20m", "timeout: soon"), "tasks[0].timeout"},
		{"zero budget", replace("max_budget_usd: 1.5", "max_budget_usd: 0"), "tasks[0].max_budget_usd"},
		{"fractional replicates", validSpec + "replicates: 2.5\n", "2.5 (float64) is not a whole number"},
		{"zero points", replace("points: 3", "points: 0"), "rubric[0].points"},
		{"empty probe command", replace("command: [go, test, ./...]", "command: []"), "probes[0].command: required"},
		{"bad base_expect", replace("base_expect: pass", "base_expect: ok"), "base_expect"},
		{"option-like revision", replace("base_revision: 0123456789abcdef0123456789abcdef01234567", "base_revision: --all"), "must be a full commit ID"},
		{"short commit", replace("base_revision: 0123456789abcdef0123456789abcdef01234567", "base_revision: 0123abcd"), "must be a full commit ID"},
		{"branch name", replace("base_revision: 0123456789abcdef0123456789abcdef01234567", "base_revision: main"), "must be a full commit ID"},
		{"hidden file escapes", replace("    probes:\n", "    hidden_files:\n      - {path: ../x_test.go, content: x}\n    probes:\n"), "hidden_files[0].path"},
		{"bad env name", replace("    probes:\n", "    probe_env: [\"A=B\"]\n    probes:\n"), "not an environment variable name"},
		{"relative cache path", replace("    probes:\n", "    read_only_cache_paths: [cache]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"root cache path", replace("    probes:\n", "    read_only_cache_paths: [/]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"home cache path", replace("    probes:\n", "    read_only_cache_paths: [\"~/\"]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"bare home cache path", replace("    probes:\n", "    read_only_cache_paths: [\"~\"]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"unclean cache path", replace("    probes:\n", "    read_only_cache_paths: [/a/../etc]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"unclean home cache path", replace("    probes:\n", "    read_only_cache_paths: [\"~/go/../.ssh\"]\n    probes:\n"), "must be a clean absolute or ~/ path"},
		{"duplicate cache path", replace("    probes:\n", "    read_only_cache_paths: [/go, /go]\n    probes:\n"), "read_only_cache_paths[1]: \"/go\" is listed twice"},
		{"null keep", validSpec + "conditions:\n  - name: A\n    keep:\n  - name: C\nrule:\n  compare: [[A, C]]\n", "null is not allowed"},
		{"tilde keep", validSpec + "conditions:\n  - name: A\n    keep: ~\n  - name: C\nrule:\n  compare: [[A, C]]\n", "null is not allowed"},
		{"null replicates", validSpec + "replicates: ~\n", "null is not allowed"},
		{"null rule", validSpec + "rule:\n", "null is not allowed"},
		{"null argument", replace("command: [go, test, ./...]", "command: [go, null]"), "null is not allowed"},
		{"empty argument", replace("command: [go, test, ./...]", "command: [go, \"\"]"), "has an empty argument"},
		{"fractional schema version", replace("schema_version: 1", "schema_version: 1.9"), "1.9 (float64) is not a whole number"},
		{"string replicates", validSpec + "replicates: \"3\"\n", "(string) is not a whole number"},
		{"second document with a syntax error", validSpec + "---\n[\n", "YAML document 2"},
		{"non-empty document after an empty one", validSpec + "---\n---\nreplicates: 10\n", "document 3 is not empty"},
		{"malformed document after an empty one", validSpec + "---\n---\n[\n", "YAML document 3"},
		{"non-empty document after several empty ones", validSpec + "---\n---\n---\nkind: ablation_spec\n", "document 4 is not empty"},
		{"margin above the rubric total", validSpec + "rule:\n  min_margin: 5\n", "exceeds task add-flag's rubric total 4"},
		{"reversed kind pair", validSpec + "rule:\n  compare: [[B, A]]\n", "B's kinds"},
		{"too many conditions", validSpec + "conditions:\n" + manyConditions(9) + "rule:\n  compare: [[A, B]]\n", "conditions: has 9 entries"},
		{"duplicate probe env", replace("    probes:\n", "    probe_env: [GOPATH, GOPATH]\n    probes:\n"), "probe_env[1]"},
		{"duplicate keep glob", validSpec + "conditions:\n  - name: A\n  - name: D\n    keep: [AGENTS.md, AGENTS.md]\nrule:\n  compare: [[A, D]]\n", "keep[1]"},
		{"hidden file is probe-owned", replace("    probes:\n", "    probe_owned_files: [x_test.go]\n    hidden_files:\n      - {path: x_test.go, content: x}\n    probes:\n"), "also probe-owned"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseSpec([]byte(tt.spec))
			if err == nil {
				t.Fatalf("accepted:\n%s", tt.spec)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

// taskCopy returns another valid entry for the tasks list, which ends
// validSpec.
func taskCopy(id string) string {
	return strings.Replace(taskEntry, "id: add-flag", "id: "+id, 1)
}

// manyConditions returns n condition entries: A, B, then glob-defined ones.
func manyConditions(n int) string {
	out := "  - name: A\n  - name: B\n"
	for i := 2; i < n; i++ {
		out += fmt.Sprintf("  - name: c%d\n    keep: [AGENTS.md]\n", i)
	}
	return out
}

func TestParseSpecAcceptsTrailingDocumentMarker(t *testing.T) {
	for _, tail := range []string{"---\n", "---\n---\n", "---\n---\n---\n"} {
		if _, err := ParseSpec([]byte(validSpec + tail)); err != nil {
			t.Fatalf("tail %q: %v", tail, err)
		}
	}
}

// A spec means the same after a JSON round trip, keep: [] included.
func TestSpecSurvivesJSONRoundTrip(t *testing.T) {
	s, err := ParseSpec([]byte(validSpec + "conditions:\n  - name: A\n  - name: C\n    keep: []\nrule:\n  compare: [[A, C]]\n"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back contract.AblationSpec
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, back) {
		t.Fatalf("round trip changed the spec:\n%+v\n%+v", s, back)
	}
	if c, _ := back.Condition("C"); c.KindDefined() {
		t.Error("keep: [] became kind-defined")
	}
}

// A keeps every inventory kind, including any added later.
func TestConditionAKeepsEveryKind(t *testing.T) {
	a, _ := contract.ConditionKinds("A")
	var got []string
	for _, k := range a {
		got = append(got, string(k))
	}
	if !slices.Equal(got, contract.InstructionKind("").Enum()) {
		t.Errorf("A keeps %v, want every kind %v", got, contract.InstructionKind("").Enum())
	}
}

func TestNormalizeModelSpellings(t *testing.T) {
	for _, pair := range [][2]string{
		{"claude-haiku-5.5", "claude-haiku-5-5"},
		{"CLAUDE-Haiku-5.5", "haiku-5-5"},
		{" claude-sonnet-5.5 ", "sonnet-5-5"},
	} {
		if a, b := contract.NormalizeModel(pair[0]), contract.NormalizeModel(pair[1]); a != b {
			t.Errorf("NormalizeModel(%q) = %q, NormalizeModel(%q) = %q; want equal", pair[0], a, pair[1], b)
		}
	}
	if contract.NormalizeModel("claude-haiku-5-5") == contract.NormalizeModel("claude-sonnet-5-5") {
		t.Error("different models normalized equal")
	}
}
