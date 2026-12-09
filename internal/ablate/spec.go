// Package ablate implements `sift ablate`, the experimental instruction
// ablation eval (ADR 0009). It has its own task graph and does not extend
// internal/audit.
package ablate

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"

	"github.com/olddognewflex/sift/internal/contract"
)

// Defaults returns the values a spec gets for every optional field it
// leaves out (ADR 0009 §5, §8).
func Defaults() contract.AblationSpec {
	return contract.AblationSpec{
		Replicates: 3,
		Conditions: []contract.AblationCondition{{Name: "A"}, {Name: "B"}, {Name: "C"}},
		Rule: contract.AblationRule{
			Compare:   [][]string{{"A", "B"}, {"B", "C"}},
			Metric:    "median",
			MinMargin: 2,
		},
	}
}

// ParseSpec decodes a YAML ablation spec over Defaults, strictly, and
// validates it. Unknown fields, duplicate keys, explicit nulls and any
// non-empty or malformed trailing document are rejected; empty trailing
// documents (bare "---") are allowed. A list in the spec replaces the
// default list.
func ParseSpec(data []byte) (contract.AblationSpec, error) {
	fail := func(err error) (contract.AblationSpec, error) {
		return contract.AblationSpec{}, fmt.Errorf("ablation spec: %w", err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return fail(errors.New("empty"))
		}
		return fail(err)
	}
	// Every trailing document must be empty, not just the first: an empty
	// one must not hide a later spec that would be silently ignored.
	for n := 2; ; n++ {
		var extra yaml.Node
		err := dec.Decode(&extra)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(fmt.Errorf("YAML document %d: %w", n, err))
		}
		if !empty(&extra) {
			return fail(fmt.Errorf("more than one YAML document (document %d is not empty)", n))
		}
	}
	if err := rejectNulls(&doc); err != nil {
		return fail(err)
	}
	spec := Defaults()
	strict := yaml.NewDecoder(bytes.NewReader(data))
	strict.KnownFields(true)
	if err := strict.Decode(&spec); err != nil {
		return fail(err)
	}
	if err := spec.Validate(); err != nil {
		return fail(err)
	}
	return spec, nil
}

// empty reports whether a document has no content, as after a trailing
// "---".
func empty(n *yaml.Node) bool {
	return n.Kind == 0 || (n.Kind == yaml.DocumentNode && (len(n.Content) == 0 ||
		(n.Content[0].Kind == yaml.ScalarNode && n.Content[0].ShortTag() == "!!null" && n.Content[0].Value == "")))
}

// rejectNulls refuses explicit nulls. yaml.v3 would keep a default for a
// null scalar but clear a list, and a null keep would turn "keep nothing"
// into a kind-defined condition; omitting the field is the only way to
// ask for its default.
func rejectNulls(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
		return fmt.Errorf("line %d: null is not allowed; omit the field to use its default (keep: [] keeps no instruction file)", n.Line)
	}
	for _, c := range n.Content {
		if err := rejectNulls(c); err != nil {
			return err
		}
	}
	return nil
}
