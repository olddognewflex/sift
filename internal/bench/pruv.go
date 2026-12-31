package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/olddognewflex/sift/internal/agent"
	"github.com/olddognewflex/sift/internal/config"
	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/cost"
	"github.com/olddognewflex/sift/internal/harness"
)

// PruvKind is the kind of a Pruv claims results file. Results files of the
// full benchmark have no kind.
const PruvKind = "pruv_claims"

// PruvResults is one run of the prepared claims through Pruv. Outcomes are
// kept per claim, so the file can be rescored when a claim's expectation
// is corrected.
type PruvResults struct {
	Kind         string        `json:"kind"`
	BenchVersion int           `json:"bench_version"`
	CreatedAt    time.Time     `json:"created_at"`
	Sift         SiftInfo      `json:"sift"`
	Harness      HarnessInfo   `json:"harness"`
	Pruv         AgentInfo     `json:"pruv"`
	Trials       int           `json:"trials"`
	RunsDir      string        `json:"runs_dir"`
	Cost         CostInfo      `json:"cost"`
	Claims       []ClaimResult `json:"claims"`
	Warnings     []string      `json:"warnings,omitempty"`
	Scores       PruvScores    `json:"scores"`
	Comparison   *Comparison   `json:"comparison,omitempty"`
}

// ClaimResult is what became of one claim, once per trial.
type ClaimResult struct {
	ID       string            `json:"id"`
	Fixture  string            `json:"fixture"`
	Category contract.Category `json:"category"`
	Expect   Expect            `json:"expect"`
	Digest   string            `json:"digest"` // see ClaimSet.digest
	// LeftOut marks a claim that Rescore left out of the scores.
	LeftOut  bool           `json:"left_out,omitempty"`
	Outcomes []ClaimOutcome `json:"outcomes"`
}

// ClaimOutcome is a claim's outcome in one trial. State is empty when its
// audit never got as far as reporting the claim; Verdict is empty when
// Pruv reached no decision.
type ClaimOutcome struct {
	Trial   int                      `json:"trial"`
	RunID   string                   `json:"run_id,omitempty"`
	State   contract.ValidationState `json:"state,omitempty"`
	Verdict contract.Verdict         `json:"verdict,omitempty"`
	Error   string                   `json:"error,omitempty"`
}

// ClaimScore counts claim outcomes. A claim is accepted when its final
// state is confirmed or supported_risk, and rejected when it has a verdict
// and is not accepted, as in the full benchmark. Undecided outcomes are in
// neither rate.
type ClaimScore struct {
	False          int      `json:"false"` // decided outcomes of false claims
	FalseRejected  int      `json:"false_rejected"`
	RejectedBy     Loss     `json:"rejected_by"`
	RejectionRate  *float64 `json:"rejection_rate"`
	True           int      `json:"true"` // decided outcomes of true claims
	TrueAccepted   int      `json:"true_accepted"`
	AcceptanceRate *float64 `json:"acceptance_rate"`
	Undecided      int      `json:"undecided"`
}

func (s ClaimScore) rejection() frac  { return frac{s.FalseRejected, s.False} }
func (s ClaimScore) acceptance() frac { return frac{s.TrueAccepted, s.True} }

// PruvScores is the score of every category and overall.
type PruvScores struct {
	Categories map[string]*ClaimScore `json:"categories"`
	Overall    ClaimScore             `json:"overall"`
}

func (s *ClaimScore) add(e Expect, o ClaimOutcome) {
	obs := Observation{State: o.State, Verdict: o.Verdict}
	switch {
	case o.Verdict == "":
		s.Undecided++
	case e == ExpectAccept:
		s.True++
		if obs.Accepted() {
			s.TrueAccepted++
		}
	default:
		s.False++
		if !obs.Accepted() {
			s.FalseRejected++
			s.RejectedBy.count([]Observation{obs})
		}
	}
	s.RejectionRate, s.AcceptanceRate = s.rejection().rate(), s.acceptance().rate()
}

func scoreClaims(rs []ClaimResult) PruvScores {
	out := PruvScores{Categories: map[string]*ClaimScore{}}
	for _, r := range rs {
		cat := out.Categories[string(r.Category)]
		if cat == nil {
			cat = &ClaimScore{}
			out.Categories[string(r.Category)] = cat
		}
		for _, o := range r.Outcomes {
			cat.add(r.Expect, o)
			out.Overall.add(r.Expect, o)
		}
	}
	return out
}

// replay answers discovery and one reviewer from a claim set and passes
// Pruv's executions on, so only Pruv makes model calls.
type replay struct {
	harness.Harness
	outputs map[string][]byte // by agent
}

// replayOutputs are the outputs that report a set's claims in cat.
func replayOutputs(s ClaimSet, cat contract.Category) (map[string][]byte, error) {
	d, err := json.Marshal(contract.DiscoveryReport{
		Summary: s.Discovery.Summary, Purpose: s.Discovery.Purpose, Completeness: contract.CompletenessComplete,
		Languages: []string{}, Frameworks: []string{}, EntryPoints: []contract.EntryPoint{}, Modules: []contract.Module{},
		Dependencies: []contract.Dependency{}, BuildConventions: []string{}, TestConventions: []string{},
		CriticalPaths: []string{}, Unknowns: []string{},
	})
	if err != nil {
		return nil, err
	}
	r, err := json.Marshal(reviewOf(s.of(cat)))
	return map[string][]byte{"discovery": d, string(cat): r}, err
}

func (r replay) Run(ctx context.Context, req harness.Request) (harness.Result, error) {
	if out, ok := r.outputs[req.Agent]; ok {
		return harness.Result{Output: out, Meta: harness.Meta{Model: "prepared"}}, nil
	}
	if req.Agent != "pruv" {
		return harness.Result{}, &harness.Error{Kind: harness.ErrUnsupported, Msg: "no prepared output for agent " + req.Agent}
	}
	return r.Harness.Run(ctx, req)
}

// claimsConfig configures the audit of n claims in one category. The
// prepared agents cost nothing, so the audit's own estimate is exactly n
// Pruv calls.
func claimsConfig(cfg config.Config, cat contract.Category, n int) config.Config {
	cfg.Audit.Reviewers = []string{string(cat)}
	cfg.Audit.MaxFindingsPerReviewer = n
	cfg.Cost.ExpectedFindingsPerReviewer = n
	cfg.Cost.Rates.DiscoveryUSD, cfg.Cost.Rates.FileReviewUSD = 0, 0
	return cfg
}

// RunPruv gives every prepared claim to Pruv, once per trial, and scores
// what became of it. Each fixture's claims in one category are one audit
// through audit.Run, with the discovery and reviewer outputs replayed, so
// Pruv gets the prompt, snapshot and evidence gate of a real audit.
// opts.Fixtures is ignored. The budget works as in Run: without one,
// nothing is spent and the error is ErrNoBudget.
func RunPruv(ctx context.Context, opts Options, sets []ClaimSet) (*PruvResults, error) {
	trials, err := opts.normalize()
	if err != nil {
		return nil, err
	}
	if opts.Repo == nil {
		return nil, errors.New("bench: Options.Repo is required")
	}
	info, err := opts.Harness.Probe(ctx)
	if err != nil {
		return nil, fmt.Errorf("harness %s is not usable: %w", opts.Config.Harness.Name, err)
	}
	defs, err := agent.Load(opts.Config.Agents.Dir, "pruv")
	if err != nil {
		return nil, err
	}
	res := &PruvResults{
		Kind: PruvKind, BenchVersion: ResultsVersion, CreatedAt: opts.Now().UTC(), Trials: trials, RunsDir: opts.RunsDir,
		Harness: HarnessInfo{Name: info.Name, Version: info.Version, Model: opts.Config.Harness.Model},
		Pruv:    AgentInfo{Version: defs["pruv"].Version, SHA256: defs["pruv"].SHA256},
	}
	p := plan{info: info, enforced: slices.Contains(info.Capabilities, harness.CapBudgetLimit)}
	cfg := opts.Config
	cfg.Storage.RunsDir = opts.RunsDir
	var jobs []job
	var claims [][]int // for each job, its claims' indexes in res.Claims
	for _, s := range sets {
		repo, err := opts.Repo(s.fixture.Files)
		if err != nil {
			return nil, fmt.Errorf("fixture %s: %w", s.Fixture, err)
		}
		for _, name := range contract.ReviewerNames() {
			cat := contract.Category(name)
			var at []int
			for _, c := range s.of(cat) {
				at = append(at, len(res.Claims))
				res.Claims = append(res.Claims, ClaimResult{ID: c.ID, Fixture: s.Fixture, Category: cat, Expect: c.Expect, Digest: s.digest(c), Outcomes: []ClaimOutcome{}})
			}
			if len(at) == 0 {
				continue
			}
			outputs, err := replayOutputs(s, cat)
			if err != nil {
				return nil, err
			}
			jobs = append(jobs, job{
				name: fmt.Sprintf("fixture %s, %d %s claim(s)", s.Fixture, len(at), cat),
				cfg:  claimsConfig(cfg, cat, len(at)), repo: repo,
				high: cost.ForVerify(cfg, len(at), p.enforced).HighUSD,
				wrap: func(h harness.Harness) harness.Harness { return replay{h, outputs} },
			})
			claims = append(claims, at)
		}
	}
	// One Pruv call per claim and nothing else, as in a verify run.
	p.total = cost.ForVerify(cfg, trials*len(res.Claims), p.enforced)
	res.Cost = CostInfo{Estimate: p.total, BudgetUSD: opts.Budget}
	for _, line := range cost.LinesFor(p.total, opts.Budget, opts.BudgetKey) {
		opts.logf("%s", line)
	}
	if err := opts.checkEstimate(p.total); err != nil {
		return res, err
	}
	c, warnings := runJobs(ctx, opts, p, trials, jobs, func(i int, run RunResult) {
		prefix := res.Claims[claims[i][0]].Category.Prefix()
		for n, at := range claims[i] {
			o := ClaimOutcome{Trial: run.Trial, RunID: run.RunID, Error: run.Error}
			id := fmt.Sprintf("%s-%03d", prefix, n+1) // findings.Assign numbers in order
			for _, ob := range run.Observations {
				if ob.ID == id {
					// The claim's own error, not another claim's.
					o.State, o.Verdict, o.Error = ob.State, ob.Verdict, ob.Error
				}
			}
			if o.Verdict == "" && o.Error == "" {
				o.Error = "no decision; the audit ended " + run.Status
			}
			res.Claims[at].Outcomes = append(res.Claims[at].Outcomes, o)
		}
	})
	c.Estimate, c.BudgetUSD = p.total, opts.Budget
	res.Cost, res.Warnings = c, warnings
	res.Scores = scoreClaims(res.Claims)
	return res, nil
}

// current returns the results whose claims are unchanged in sets, with
// today's expectations, and notes on those left out.
func (r *PruvResults) current(sets []ClaimSet) ([]ClaimResult, []string) {
	type cur struct {
		digest string
		expect Expect
	}
	now := map[string]cur{}
	for _, s := range sets {
		for _, c := range s.Claims {
			now[c.ID] = cur{s.digest(c), c.Expect}
		}
	}
	var out []ClaimResult
	var notes []string
	for _, c := range r.Claims {
		switch n, ok := now[c.ID]; {
		case !ok:
			notes = append(notes, fmt.Sprintf("claim %s is not in the current claims; left out", c.ID))
		case n.digest != c.Digest:
			notes = append(notes, fmt.Sprintf("claim %s or its fixture changed; left out", c.ID))
		default:
			c.Expect = n.expect
			out = append(out, c)
		}
	}
	return out, notes
}

// Rescore recomputes the scores with the current expectations. Claims that
// changed or no longer exist are left out of the scores; the notes say
// which. The comparison is cleared: it was computed from the old scores.
func (r *PruvResults) Rescore(sets []ClaimSet) []string {
	cs, notes := r.current(sets)
	for i := range r.Claims {
		c := &r.Claims[i]
		at := slices.IndexFunc(cs, func(o ClaimResult) bool { return o.ID == c.ID })
		if c.LeftOut = at < 0; !c.LeftOut {
			c.Expect = cs[at].Expect
		}
	}
	r.Scores, r.Comparison = scoreClaims(cs), nil
	return notes
}

// Undecided counts outcomes without a verdict.
func (r *PruvResults) Undecided() int {
	n := 0
	for _, c := range r.Claims {
		for _, o := range c.Outcomes {
			if o.Verdict == "" {
				n++
			}
		}
	}
	return n
}

// ComparePruv compares two results over the claims that are the same in
// both and in sets, with the current expectations. It judges the rejection
// rate overall and per category, and the acceptance rate overall only:
// some categories have too few true claims. An undecided outcome on either
// side makes the verdict incomplete. Neither result is modified.
func ComparePruv(baseline, current *PruvResults, sets []ClaimSet) (*Comparison, error) {
	c := &Comparison{BaselineCreatedAt: baseline.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), BaselineCommit: baseline.Sift.Commit}
	b, bnotes := baseline.current(sets)
	cur, cnotes := current.current(sets)
	for _, n := range bnotes {
		c.Notes = append(c.Notes, "baseline: "+n)
	}
	for _, n := range cnotes {
		c.Notes = append(c.Notes, "current: "+n)
	}
	notIn := func(rs []ClaimResult) func(ClaimResult) bool {
		return func(r ClaimResult) bool {
			return !slices.ContainsFunc(rs, func(o ClaimResult) bool { return o.ID == r.ID })
		}
	}
	nb, nc := len(b), len(cur)
	bShared := slices.DeleteFunc(slices.Clone(b), notIn(cur))
	cShared := slices.DeleteFunc(slices.Clone(cur), notIn(b))
	if len(cShared) == 0 {
		return nil, errors.New("no claim is comparable with the baseline")
	}
	if nb != len(bShared) || nc != len(cShared) {
		c.Notes = append(c.Notes, fmt.Sprintf("%d claim(s) only in the baseline and %d only in this run; left out", nb-len(bShared), nc-len(cShared)))
	}
	for _, r := range cShared {
		if !slices.Contains(c.Fixtures, r.Fixture) {
			c.Fixtures = append(c.Fixtures, r.Fixture)
		}
	}
	if n := harnessNote(baseline.Harness, current.Harness); n != "" {
		c.Notes = append(c.Notes, n)
	}
	bs, cs := scoreClaims(bShared), scoreClaims(cShared)
	c.Metrics = append(c.Metrics,
		judge("pruv.rejection_rate", bs.Overall.rejection(), cs.Overall.rejection()),
		judge("pruv.acceptance_rate", bs.Overall.acceptance(), cs.Overall.acceptance()))
	for _, r := range contract.ReviewerNames() {
		if x, y := bs.Categories[r], cs.Categories[r]; x != nil && y != nil {
			c.Metrics = append(c.Metrics, judge("pruv."+r+".rejection_rate", x.rejection(), y.rejection()))
		}
	}
	if bu, cu := bs.Overall.Undecided, cs.Overall.Undecided; bu > 0 || cu > 0 {
		c.Notes = append(c.Notes, fmt.Sprintf("undecided outcomes: current %d, baseline %d", cu, bu))
		c.Verdict = VerdictIncomplete
		return c, nil
	}
	c.setVerdict()
	return c, nil
}

// ReadPruvResults reads a Pruv claims results file. As in ReadResults, what
// was recorded is decoded strictly and what is derived leniently.
func ReadPruvResults(path string) (*PruvResults, error) {
	var f struct {
		PruvResults
		Scores     json.RawMessage `json:"scores"`
		Comparison json.RawMessage `json:"comparison"`
	}
	if err := readStrict(path, &f); err != nil {
		return nil, err
	}
	r := f.PruvResults
	if r.Kind != PruvKind || r.BenchVersion != ResultsVersion {
		return nil, fmt.Errorf("results %s: unsupported kind %q, bench_version %d (supported: %s, %d)", path, r.Kind, r.BenchVersion, PruvKind, ResultsVersion)
	}
	if json.Unmarshal(f.Scores, &r.Scores) != nil {
		r.Scores = PruvScores{}
	}
	r.Comparison = lenientComparison(f.Comparison)
	return &r, nil
}

// Summary writes the rates, the claims Pruv got wrong, and the comparison.
func (r *PruvResults) Summary(w io.Writer) {
	fmt.Fprintf(w, "pruv claims: harness %s %s (model %s), pruv v%s, %d claim(s) × %d trial(s)\n",
		r.Harness.Name, r.Harness.Version, orDash(r.Harness.Model), r.Pruv.Version, len(r.Claims), r.Trials)
	r.Cost.summary(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "category\tfalse claims rejected\tby reject/investigate/gate\ttrue claims accepted\tundecided")
	row := func(name string, s ClaimScore) {
		fmt.Fprintf(tw, "%s\t%s\t%d/%d/%d\t%s\t%d\n", name, s.rejection(),
			s.RejectedBy.PruvReject, s.RejectedBy.PruvInvestigate, s.RejectedBy.Gate, s.acceptance(), s.Undecided)
	}
	for _, name := range contract.ReviewerNames() {
		if c := r.Scores.Categories[name]; c != nil {
			row(name, *c)
		}
	}
	row("overall", r.Scores.Overall)
	tw.Flush()
	for _, c := range r.Claims {
		if c.LeftOut {
			continue
		}
		for _, o := range c.Outcomes {
			if accepted := (Observation{State: o.State}).Accepted(); o.Verdict == "" || accepted != (c.Expect == ExpectAccept) {
				fmt.Fprintf(w, "wrong: %s (%s, trial %d): want %s, got %s, %s %s\n", c.ID, c.Category, o.Trial, c.Expect, orDash(string(o.Verdict)), orDash(string(o.State)), o.Error)
			}
		}
	}
	for _, warn := range r.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
	if r.Comparison != nil {
		r.Comparison.summary(w)
	}
}
