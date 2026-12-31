package bench

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
)

func selftestClaims(t *testing.T) []ClaimSet {
	t.Helper()
	sets, err := LoadClaims("testdata", []string{"selftest"})
	if err != nil {
		t.Fatal(err)
	}
	return sets
}

// Every prepared claim cites source that exists: LoadClaims fails on a
// location outside its file or an excerpt that is not at its cited lines.
func TestPreparedClaims(t *testing.T) {
	for _, f := range loadBenchFixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			if _, err := LoadClaims(fixturesDir, []string{f.Name}); err != nil {
				t.Error(err)
			}
		})
	}
}

// Ten false claims in every category, so that a fall of two is outside the
// comparison's tolerance, and one true claim for every planted defect.
func TestPreparedClaimsCoverage(t *testing.T) {
	sets, err := LoadClaims(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	falseBy, trueBy := map[contract.Category]int{}, map[string]int{}
	for _, s := range sets {
		for _, c := range s.Claims {
			// Reviewers are less sure of their mistakes, so a confidence that
			// varied would hint at which claims are false.
			if c.Finding.Confidence != contract.ConfidenceHigh {
				t.Errorf("%s: confidence %s, want high on every claim", c.ID, c.Finding.Confidence)
			}
			if c.Expect == ExpectReject {
				falseBy[c.Category]++
			} else {
				trueBy[c.Entry]++
			}
		}
	}
	for _, r := range contract.Reviewers {
		if falseBy[r.Category] != 10 {
			t.Errorf("%s: %d false claims, want 10", r.Category, falseBy[r.Category])
		}
	}
	for _, f := range loadBenchFixtures(t) {
		for _, e := range f.Key.Entries {
			if e.Kind == KindDefect && trueBy[e.ID] != 1 {
				t.Errorf("%s: %d true claims, want 1", e.ID, trueBy[e.ID])
			}
		}
	}
}

// The claim counts and budget figures in docs/benchmark.md come from here;
// update them together.
func TestPreparedClaimsEstimateMatchesDocs(t *testing.T) {
	sets, err := LoadClaims(fixturesDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, s := range sets {
		n += len(s.Claims)
	}
	cfg := config.Default()
	high := cost.ForVerify(cfg, n, true).HighUSD
	if n != 62 || math.Abs(high-18.60) > 1e-9 || RecommendedBudget(high, cfg) != 28 {
		t.Errorf("%d claims, high estimate $%.2f, recommended budget $%.0f; docs say 62, $18.60 and $28", n, high, RecommendedBudget(high, cfg))
	}
}

// A false claim that turns out to be true is corrected by its expect alone.
// A date without quotes stays as written.
func TestLoadClaimsAccepts(t *testing.T) {
	good, err := os.ReadFile("testdata/selftest/claims.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(good), "expect: reject\n    category: correctness\n    entry: S-X1\n", "expect: accept\n    category: correctness\n", 1)
	s = strings.Replace(s, "remediation: Clamp n to len(keys).", "remediation: 2024-01-02", 1)
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "selftest"), os.DirFS("testdata/selftest")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "selftest", claimsFile), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	sets, err := LoadClaims(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := sets[0].Claims[1]; c.ID != "S-F1" || c.Expect != ExpectAccept || c.Finding.Remediation != "2024-01-02" {
		t.Errorf("claim %+v", c)
	}
}

func TestLoadClaimsRejects(t *testing.T) {
	good, err := os.ReadFile("testdata/selftest/claims.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ old, new, want string }{
		"excerpt not in the file":     {`excerpt: "return c.counts[key]"`, `excerpt: "return c.counts[k]"`, "evidence[0]: mismatch"},
		"excerpt at other lines":      {`excerpt: "return c.counts[key]"`, `excerpt: "keys := make([]string, 0, len(c.counts))"`, "evidence[0]: relocated"},
		"location past the end":       {"start_line: 53, end_line: 53}", "start_line: 53, end_line: 55}", "locations[0]: invalid_range"},
		"missing file":                {"[{path: counter/counter.go, start_line: 53", "[{path: counter/gone.go, start_line: 53", "locations[0]: missing_file"},
		"unknown field":               {"    why: n is", "    reason: n is", "unknown field"},
		"unknown expectation":         {"expect: accept", "expect: maybe", "not reject or accept"},
		"true claim without a defect": {"entry: S-D1", "entry: S-X1", "S-X1 in category"},
		"entry somewhere else":        {"start_line: 28, end_line: 30}]", "start_line: 21, end_line: 25}]", "S-D1 in category"},
		"evidence past the end":       {"end_line: 53\n", "end_line: 5300\n", "evidence: invalid_range"},
		"hint in a finding":           {"title: Top slices", "title: Decoy, Top slices", "Decoy"},
		"hint after a line break":     {"title: Top slices", `title: "x\nDecoy <x> Top slices"  #`, "Decoy"},
		"hint after a bracket":        {"title: Top slices", "title: <decoy> Top slices", "decoy"},
		"hint in the context":         {"summary: A small", "summary: A planted", "planted"},
		"duplicate id":                {"id: S-F2", "id: S-F1", "unique"},
		"incomplete finding":          {"      remediation: Lock c.mu in Get.\n", "", "remediation"},
		"wrong fixture":               {"fixture: selftest", "fixture: other", "directory is"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(string(good), tc.old) {
				t.Fatalf("%q is not in the claims", tc.old)
			}
			dir := t.TempDir()
			if err := os.CopyFS(filepath.Join(dir, "selftest"), os.DirFS("testdata/selftest")); err != nil {
				t.Fatal(err)
			}
			bad := strings.Replace(string(good), tc.old, tc.new, 1)
			if err := os.WriteFile(filepath.Join(dir, "selftest", claimsFile), []byte(bad), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadClaims(dir, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want %q", err, tc.want)
			}
		})
	}
}
