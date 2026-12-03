package export

import (
	"regexp"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
)

func fpFinding() contract.Finding {
	return contract.Finding{
		ID: "CORR-001", Category: contract.CategoryCorrectness,
		FindingDraft: contract.FindingDraft{
			Title: "Max skips the last element",
			Claim: "The loop bound excludes the last index.",
			Locations: []contract.Location{
				{Path: "stats/stats.go", StartLine: 6, EndLine: 6},
				{Path: "stats/max.go", StartLine: 1, EndLine: 3},
			},
		},
	}
}

func TestFingerprintStable(t *testing.T) {
	base := Fingerprint(fpFinding())
	if !regexp.MustCompile(`^sift-[0-9a-f]{12}$`).MatchString(base) {
		t.Fatalf("fingerprint %q does not match the label pattern", base)
	}
	same := map[string]func(*contract.Finding){
		"line numbers": func(f *contract.Finding) {
			f.Locations[0].StartLine, f.Locations[0].EndLine = 40, 52
			f.Locations[1].StartLine, f.Locations[1].EndLine = 9, 9
		},
		"location order": func(f *contract.Finding) {
			f.Locations[0], f.Locations[1] = f.Locations[1], f.Locations[0]
		},
		"duplicate path": func(f *contract.Finding) {
			f.Locations = append(f.Locations, contract.Location{Path: "stats/max.go", StartLine: 20, EndLine: 21})
		},
		"unclean path": func(f *contract.Finding) { f.Locations[0].Path = "stats/./stats.go" },
		"title case":   func(f *contract.Finding) { f.Title = "MAX Skips The Last ELEMENT" },
		"punctuation":  func(f *contract.Finding) { f.Title = "Max() skips the last-element!" },
		"whitespace":   func(f *contract.Finding) { f.Title = "  Max\tskips   the\nlast element " },
		"finding id":   func(f *contract.Finding) { f.ID = "CORR-007" },
		"claim":        func(f *contract.Finding) { f.Claim = "Reworded by another reviewer pass." },
	}
	for name, mutate := range same {
		t.Run("same/"+name, func(t *testing.T) {
			f := fpFinding()
			mutate(&f)
			if got := Fingerprint(f); got != base {
				t.Errorf("fingerprint changed: %s, want %s", got, base)
			}
		})
	}
	different := map[string]func(*contract.Finding){
		"category": func(f *contract.Finding) { f.Category = contract.CategoryArchitecture },
		"added path": func(f *contract.Finding) {
			f.Locations = append(f.Locations, contract.Location{Path: "stats/min.go", StartLine: 1, EndLine: 1})
		},
		"removed path": func(f *contract.Finding) { f.Locations = f.Locations[:1] },
		"renamed path": func(f *contract.Finding) { f.Locations[1].Path = "stats/maximum.go" },
		"title words":  func(f *contract.Finding) { f.Title = "Max skips the first element" },
		"joined words": func(f *contract.Finding) { f.Title = "Max skips the lastelement" },
	}
	for name, mutate := range different {
		t.Run("different/"+name, func(t *testing.T) {
			f := fpFinding()
			mutate(&f)
			if got := Fingerprint(f); got == base {
				t.Errorf("fingerprint unchanged: %s", got)
			}
		})
	}
}

func TestNormTitle(t *testing.T) {
	cases := map[string]string{
		"Max skips the last element":         "max skips the last element",
		" Max()  skips—the\tLAST, element! ": "max skips the last element",
		"Überprüfung fehlt (v2)":             "überprüfung fehlt v2",
		"":                                   "",
		"!!!":                                "",
	}
	for in, want := range cases {
		if got := normTitle(in); got != want {
			t.Errorf("normTitle(%q) = %q, want %q", in, got, want)
		}
	}
}
