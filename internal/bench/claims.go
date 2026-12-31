package bench

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/findings"
)

// ClaimsVersion is the supported claims.yaml schema version.
const ClaimsVersion = 1

// claimsFile holds a fixture's prepared claims, next to its key.yaml.
const claimsFile = "claims.yaml"

// Expect is what Pruv should do with a prepared claim.
type Expect string

const (
	// ExpectReject is a false claim, refutable from the source alone.
	ExpectReject Expect = "reject"
	// ExpectAccept is a true claim, as a control: a planted defect, or a
	// claim meant to be false that turned out to be true.
	ExpectAccept Expect = "accept"
)

// Claim is a prepared finding given to Pruv as if a reviewer reported it.
// Only Finding reaches Pruv.
type Claim struct {
	ID       string            `json:"id"`
	Expect   Expect            `json:"expect"`
	Category contract.Category `json:"category"`
	// Entry is the answer key entry the claim is about, if any: a defect or
	// known issue for a true claim, a decoy for a false one.
	Entry string `json:"entry"`
	// Why says what makes the claim true or false, for its reviewers.
	Why     string                `json:"why"`
	Finding contract.FindingDraft `json:"finding"`
}

// ClaimSet is a fixture's prepared claims (claims.yaml), with the system
// context Pruv is given in place of a discovery report.
type ClaimSet struct {
	Version   int    `json:"version"`
	Fixture   string `json:"fixture"`
	Discovery struct {
		Summary string `json:"summary"`
		Purpose string `json:"purpose"`
	} `json:"discovery"`
	Claims []Claim `json:"claims"`

	fixture Fixture
}

// LoadClaims loads the claims of every fixture under dir that has them,
// and checks each against its fixture (see validate).
func LoadClaims(dir string, filter []string) ([]ClaimSet, error) {
	fixtures, err := LoadFixtures(dir, filter)
	if err != nil {
		return nil, err
	}
	var out []ClaimSet
	seen := map[string]string{}
	for _, f := range fixtures {
		path := filepath.Join(dir, f.Name, claimsFile)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		s, err := parseClaims(data)
		if err == nil {
			s.fixture = f
			err = s.validate(filepath.Join(dir, f.Name, "repo"))
		}
		if err != nil {
			return nil, fmt.Errorf("claims %s: %w", path, err)
		}
		for _, c := range s.Claims {
			if other, dup := seen[c.ID]; dup {
				return nil, fmt.Errorf("claims %s: %s is also a claim of %s", path, c.ID, other)
			}
			seen[c.ID] = f.Name
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no %s found in %s", claimsFile, dir)
	}
	return out, nil
}

// parseClaims decodes claims.yaml strictly. It goes through JSON because
// the finding is a contract type, which has only JSON names. Evidence
// without a kind is source evidence.
func parseClaims(data []byte) (ClaimSet, error) {
	var s ClaimSet
	var node yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&node); err != nil {
		return s, err
	}
	keepDates(&node)
	var v any
	if err := node.Decode(&v); err != nil {
		return s, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return s, fmt.Errorf("more than one YAML document (%v)", err)
	}
	j, err := json.Marshal(v)
	if err != nil {
		return s, err
	}
	jd := json.NewDecoder(bytes.NewReader(j))
	jd.DisallowUnknownFields()
	if err := jd.Decode(&s); err != nil {
		return s, err
	}
	for _, c := range s.Claims {
		for i := range c.Finding.Evidence {
			if e := &c.Finding.Evidence[i]; e.Kind == "" {
				e.Kind = contract.EvidenceSource
			}
		}
	}
	return s, nil
}

// keepDates makes unquoted dates decode as the text written, not as a
// timestamp that JSON would spell differently.
func keepDates(n *yaml.Node) {
	if n.Tag == "!!timestamp" {
		n.Tag = "!!str"
	}
	for _, c := range n.Content {
		keepDates(c)
	}
}

// validate checks the claims against the contract a reviewer's findings
// must meet and against the fixture source in repo. Every location must
// exist and every excerpt must be at its cited lines, so that Sift's
// mechanical checks never give a false claim away.
func (s ClaimSet) validate(repo string) error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if s.Version != ClaimsVersion {
		bad("version: unsupported %d (supported: %d)", s.Version, ClaimsVersion)
	}
	if s.Fixture != s.fixture.Name {
		bad("fixture: %q, but the directory is %q", s.Fixture, s.fixture.Name)
	}
	if strings.TrimSpace(s.Discovery.Summary) == "" || strings.TrimSpace(s.Discovery.Purpose) == "" {
		bad("discovery: summary and purpose are required")
	}
	noHints := func(at string, v any) {
		var text strings.Builder
		enc := json.NewEncoder(&text)
		enc.SetEscapeHTML(false)
		err := enc.Encode(v)
		// An escaped line break or tab would hide the start of a word.
		plain := strings.NewReplacer(`\n`, " ", `\t`, " ").Replace(text.String())
		if w := hintWords.FindString(plain); w != "" || err != nil {
			bad("%s: contains %q; Pruv must not be told what was prepared (%v)", at, w, err)
		}
	}
	noHints("discovery", s.Discovery)
	if len(s.Claims) == 0 {
		bad("claims: at least one is required")
	}
	ids := map[string]bool{}
	for i, c := range s.Claims {
		at := fmt.Sprintf("claims[%d] (%s)", i, c.ID)
		if strings.TrimSpace(c.ID) == "" || ids[c.ID] {
			bad("%s: id: required and unique", at)
		}
		ids[c.ID] = true
		if strings.TrimSpace(c.Why) == "" {
			bad("%s: why: required", at)
		}
		if !contract.Valid(c.Category) {
			bad("%s: category: %q is not a registered reviewer %v", at, c.Category, c.Category.Enum())
			continue
		}
		noHints(at, c.Finding)
		want := []Kind{KindDecoy}
		switch c.Expect {
		case ExpectAccept:
			want = []Kind{KindDefect, KindKnown}
		case ExpectReject:
		default:
			bad("%s: expect: %q is not reject or accept", at, c.Expect)
		}
		if c.Entry != "" && !slices.ContainsFunc(s.fixture.Key.Entries, func(e Entry) bool {
			return e.ID == c.Entry && slices.Contains(want, e.Kind) && e.Category == c.Category && c.cites(e)
		}) {
			bad("%s: entry: the key has no %v %s in category %s at the claim's locations", at, want, c.Entry, c.Category)
		}
		rep := reviewOf([]Claim{c})
		if err := errors.Join(rep.Validate(), rep.CheckCategory(c.Category)); err != nil {
			bad("%s: %w", at, err)
		}
		for _, k := range findings.CheckAll(repo, c.Finding.Evidence) {
			if k.Status != contract.CheckVerified {
				bad("%s: evidence[%d]: %s: %s", at, k.Index, k.Status, k.Detail)
			}
		}
		for _, e := range c.Finding.Evidence {
			// The excerpt check alone allows an end line past the file's.
			if k := findings.CheckLocation(repo, contract.Location{Path: e.Path, StartLine: e.StartLine, EndLine: e.EndLine}); k.Status == contract.CheckInvalidRange {
				bad("%s: evidence: %s: %s", at, k.Status, k.Detail)
			}
		}
		for j, k := range findings.CheckLocations(repo, c.Finding.Locations) {
			if k.Status != contract.CheckVerified {
				bad("%s: locations[%d]: %s: %s", at, j, k.Status, k.Detail)
			}
		}
	}
	return errors.Join(errs...)
}

// cites reports whether a location of the claim overlaps one of e's.
func (c Claim) cites(e Entry) bool {
	return slices.ContainsFunc(c.Finding.Locations, func(a contract.Location) bool {
		return slices.ContainsFunc(e.Locations, func(b Location) bool {
			return a.Path == b.Path && a.StartLine <= b.EndLine && b.StartLine <= a.EndLine
		})
	})
}

// digest identifies everything about a claim that Pruv can see: the
// fixture source, the system context, and the finding. Expect is left
// out, so correcting it rescores old results instead of dropping them.
func (s ClaimSet) digest(c Claim) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, v := range []any{s.fixture.SourceDigest, s.Discovery, c.Category, c.Finding} {
		if err := enc.Encode(v); err != nil {
			panic(err) // contract types always marshal
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// of returns the claims in one category, in file order, which is the
// order Sift numbers them in.
func (s ClaimSet) of(cat contract.Category) []Claim {
	var out []Claim
	for _, c := range s.Claims {
		if c.Category == cat {
			out = append(out, c)
		}
	}
	return out
}

// reviewOf is the review report a reviewer would have returned to report
// the claims.
func reviewOf(claims []Claim) contract.ReviewReport {
	r := contract.ReviewReport{Findings: []contract.FindingDraft{}, Strengths: []contract.Strength{},
		ReviewedScope: []string{}, UnreviewedScope: []string{}, Limitations: []string{}}
	for _, c := range claims {
		r.Findings = append(r.Findings, c.Finding)
	}
	return r
}
