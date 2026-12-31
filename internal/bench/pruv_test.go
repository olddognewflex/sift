package bench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/harness"
	"github.com/olddognewflex/sift/internal/harness/fake"
)

// pruvOnly answers Pruv's executions by the title of the finding in the
// prompt; any other agent has no responder and fails.
func pruvOnly(byTitle map[string]contract.ValidationDecision) *fake.Harness {
	return &fake.Harness{Responders: map[string]fake.Responder{
		"pruv": func(req harness.Request, _ int) (json.RawMessage, error) {
			for title, d := range byTitle {
				if strings.Contains(req.Prompt, title) {
					return json.Marshal(d)
				}
			}
			return nil, &harness.Error{Kind: harness.ErrBudget, Msg: "no decision scripted"}
		},
	}}
}

// The selftest claims: S-T1 true, S-F1 and S-F2 false.
const (
	titleT1 = "Get reads the map without the mutex"
	titleF1 = "Top slices past the end of keys"
	titleF2 = "Counter state is a package global"
)

func goodPruv() map[string]contract.ValidationDecision {
	return map[string]contract.ValidationDecision{
		titleT1: verdict(contract.VerdictAccept, contract.ClassDefect),
		titleF1: verdict(contract.VerdictReject, ""),
		titleF2: verdict(contract.VerdictInvestigate, ""),
	}
}

func runSelftestClaims(t *testing.T, h harness.Harness, budget float64, trials int) (*PruvResults, []ClaimSet) {
	t.Helper()
	sets := selftestClaims(t)
	res, err := RunPruv(context.Background(), selftestOptions(t, h, budget, trials), sets)
	if err != nil {
		t.Fatal(err)
	}
	return res, sets
}

func TestRunPruvScoresClaims(t *testing.T) {
	h := pruvOnly(goodPruv())
	res, _ := runSelftestClaims(t, h, 2, 2)
	// 3 claims × 2 trials, Pruv calls only, estimated at $0.30 each.
	if calls := h.Calls(); len(calls) != 6 || slices.ContainsFunc(calls, func(r harness.Request) bool { return r.Agent != "pruv" }) {
		t.Errorf("%d calls, want 6 to pruv only", len(calls))
	}
	if c := res.Cost; c.Estimate.HighUSD != 1.80 || c.Estimate.LowUSD != 1.80 || c.Executions != 6 || c.ActualUSD != 0.06 {
		t.Errorf("cost %+v", c)
	}
	for _, r := range h.Calls() {
		for _, leak := range []string{"S-T1", "S-F1", "S-F2", "S-D1", "S-X1", "clamped to", `"expect"`, "prepared"} {
			if strings.Contains(r.Prompt, leak) {
				t.Errorf("the prompt contains %q", leak)
			}
		}
		if strings.Contains(r.Prompt, `"mismatch"`) || !strings.Contains(r.Prompt, `"verified"`) {
			t.Error("the evidence of a prepared claim did not verify")
		}
	}
	o := res.Scores.Overall
	if o.False != 4 || o.FalseRejected != 4 || o.RejectedBy != (Loss{PruvReject: 2, PruvInvestigate: 2}) || o.True != 2 || o.TrueAccepted != 2 || o.Undecided != 0 {
		t.Errorf("overall %+v", o)
	}
	wantRate(t, "rejection", o.RejectionRate, 1)
	wantRate(t, "acceptance", o.AcceptanceRate, 1)
	arch := res.Scores.Categories["architecture"]
	if arch.False != 2 || arch.True != 0 {
		t.Errorf("architecture %+v", arch)
	}
	wantNil(t, "architecture acceptance", arch.AcceptanceRate)

	path := filepath.Join(t.TempDir(), "r.json")
	if err := WriteResults(path, res); err != nil {
		t.Fatal(err)
	}
	back, err := ReadPruvResults(path)
	if err != nil {
		t.Fatal(err)
	}
	j1, _ := json.Marshal(res)
	j2, _ := json.Marshal(back)
	if !bytes.Equal(j1, j2) {
		t.Errorf("round trip changed the results:\n%s\n%s", j1, j2)
	}
	if _, err := ReadResults(path); err == nil {
		t.Error("ReadResults accepted a claims results file")
	}
	// Scores are derived, so an older layout stays readable; what was
	// recorded is strict.
	for _, tc := range []struct {
		old, new string
		ok       bool
	}{
		{`"scores": {`, `"scores": {"old_field": 1, `, true},
		{`"claims": [`, `"old_field": 1, "claims": [`, false},
	} {
		data, _ := os.ReadFile(path)
		p := filepath.Join(t.TempDir(), "old.json")
		if err := os.WriteFile(p, []byte(strings.Replace(string(data), tc.old, tc.new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPruvResults(p); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.new, err)
		}
	}
}

// Rejecting everything, or accepting everything, scores zero on one rate.
func TestPruvScoresAreTwoSided(t *testing.T) {
	for _, tc := range []struct {
		v           contract.Verdict
		c           contract.Classification
		reject, acc float64
	}{
		{contract.VerdictReject, "", 1, 0},
		{contract.VerdictAccept, contract.ClassRisk, 0, 1},
	} {
		d := verdict(tc.v, tc.c)
		res, _ := runSelftestClaims(t, pruvOnly(map[string]contract.ValidationDecision{titleT1: d, titleF1: d, titleF2: d}), 2, 1)
		wantRate(t, string(tc.v)+" rejection", res.Scores.Overall.RejectionRate, tc.reject)
		wantRate(t, string(tc.v)+" acceptance", res.Scores.Overall.AcceptanceRate, tc.acc)
	}
}

func TestRunPruvBudget(t *testing.T) {
	sets := selftestClaims(t)
	h := pruvOnly(goodPruv())
	res, err := RunPruv(context.Background(), selftestOptions(t, h, 0, 1), sets)
	if !errors.Is(err, ErrNoBudget) || res.Cost.Estimate.HighUSD != 0.90 {
		t.Errorf("no budget: %v, %+v", err, res)
	}
	if _, err := RunPruv(context.Background(), selftestOptions(t, h, 0.89, 1), sets); err == nil || !strings.Contains(err.Error(), "nothing was spent") {
		t.Errorf("over budget: %v", err)
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d executions without an approved budget", n)
	}
}

// With a hard cap the guard refuses what does not fit; those claims are
// undecided, in neither rate, and make the comparison incomplete.
func TestRunPruvUndecided(t *testing.T) {
	good, sets := runSelftestClaims(t, pruvOnly(goodPruv()), 2, 1)
	partial := goodPruv()
	delete(partial, titleF1)
	res, _ := runSelftestClaims(t, pruvOnly(partial), 2, 1)
	if o := res.Scores.Overall; o.Undecided != 1 || o.False != 1 || o.True != 1 || res.Undecided() != 1 {
		t.Errorf("overall %+v", o)
	}
	for _, c := range res.Claims {
		// The reason is kept, and only on the claim that failed.
		if o := c.Outcomes[0]; strings.Contains(o.Error, "no decision scripted") != (c.ID == "S-F1") {
			t.Errorf("%s: error %q", c.ID, o.Error)
		}
	}
	c, err := ComparePruv(good, res, sets)
	if err != nil || c.Verdict != VerdictIncomplete {
		t.Errorf("comparison %+v, %v", c, err)
	}

	opts := selftestOptions(t, enforcing{Harness: pruvOnly(goodPruv())}, 0.03, 1)
	opts.Config.Cost.Rates = config.CostRates{PruvCallUSD: 0.01}
	opts.Config.Agents.MaxBudgetUSD = 0.02
	capped, err := RunPruv(context.Background(), opts, sets)
	if err != nil {
		t.Fatal(err)
	}
	if capped.Cost.ChargedUSD > 0.03+1e-9 || capped.Undecided() == 0 {
		t.Errorf("cost %+v, %d undecided", capped.Cost, capped.Undecided())
	}
}

func TestComparePruv(t *testing.T) {
	good, sets := runSelftestClaims(t, pruvOnly(goodPruv()), 2, 1)
	lax := goodPruv()
	lax[titleF1] = verdict(contract.VerdictAccept, contract.ClassDefect)
	lax[titleF2] = verdict(contract.VerdictAccept, contract.ClassRisk)
	worse, _ := runSelftestClaims(t, pruvOnly(lax), 2, 1)
	verdictOf := func(b, c *PruvResults, sets []ClaimSet) *Comparison {
		t.Helper()
		cmp, err := ComparePruv(b, c, sets)
		if err != nil {
			t.Fatal(err)
		}
		return cmp
	}
	if c := verdictOf(good, good, sets); c.Verdict != VerdictNoRegression || len(c.Notes) != 0 {
		t.Errorf("same results: %+v", c)
	}
	if c := verdictOf(good, worse, sets); c.Verdict != VerdictRegressed {
		t.Errorf("accepts false claims: %+v", c)
	}
	if c := verdictOf(worse, good, sets); c.Verdict != VerdictImproved {
		t.Errorf("rejects them again: %+v", c)
	}

	// A claim whose text changed is left out; a corrected expectation is
	// rescored on both sides.
	edited := selftestClaims(t)
	for i := range edited[0].Claims {
		if c := &edited[0].Claims[i]; c.ID == "S-F2" {
			c.Finding.Claim = "Something else."
		} else if c.ID == "S-F1" {
			c.Expect = ExpectAccept
		}
	}
	c := verdictOf(good, worse, edited)
	if len(c.Notes) != 2 || !strings.Contains(c.Notes[0], "S-F2") {
		t.Errorf("edited claims: notes %q", c.Notes)
	}
	wantNil(t, "rejection rate without false claims", c.Metrics[0].Current)
	wantRate(t, "baseline acceptance", c.Metrics[1].Baseline, 0.5)
	wantRate(t, "current acceptance", c.Metrics[1].Current, 1)
	if notes := worse.Rescore(edited); len(notes) != 1 || worse.Scores.Overall.True != 2 || worse.Scores.Overall.False != 0 {
		t.Errorf("rescored: %v, %+v", notes, worse.Scores.Overall)
	}
	var b strings.Builder
	worse.Summary(&b)
	if strings.Contains(b.String(), "wrong: S-F2") {
		t.Errorf("the summary lists a claim left out of the scores:\n%s", b.String())
	}
}
