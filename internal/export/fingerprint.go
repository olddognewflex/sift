package export

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/olddognewflex/sift/internal/contract"
)

// fingerprintVersion is hashed into every fingerprint, so a change to the
// inputs below changes every fingerprint instead of silently colliding
// with old ones.
const fingerprintVersion = "sift-fp-v2"

// Fingerprint returns a finding's stable identity across runs, such as
// sift-0123456789ab. Exported issues carry it as a label.
//
// It hashes the category, the normalized title, and the set of location
// paths. Line numbers are deliberately left out, so a re-audit after
// unrelated edits that shift the code still matches; so are the finding ID
// (assigned per run) and the wording of the claim (rewritten by every
// reviewer pass).
//
// The fingerprint is "sift-" and the first 12 hex digits of the SHA-256 of
//
//	sift-fp-v2 \n  then, for each component, <len>:<bytes>\n
//
// where the components are, in order, the category, the normalized title
// (normTitle), and each location path after path.Clean, deduplicated and
// sorted. <len> is the component's length in bytes, in decimal, so no
// component can run into the next: the path "a\nb" and the two paths "a"
// and "b" hash differently. For example, category correctness, title
// "Max skips the last element" and paths stats/stats.go and stats/max.go
// hash
//
//	sift-fp-v2\n11:correctness\n26:max skips the last element\n12:stats/max.go\n14:stats/stats.go\n
func Fingerprint(f contract.Finding) string {
	paths := make([]string, 0, len(f.Locations))
	for _, l := range f.Locations {
		paths = append(paths, path.Clean(l.Path))
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var b strings.Builder
	b.WriteString(fingerprintVersion + "\n")
	for _, c := range append([]string{string(f.Category), normTitle(f.Title)}, paths...) {
		b.WriteString(strconv.Itoa(len(c)) + ":" + c + "\n")
	}
	sum := sha256.Sum256([]byte(b.String()))
	return "sift-" + hex.EncodeToString(sum[:])[:12]
}

// normTitle lower-cases the title and reduces it to its words: every
// character that is not a letter or digit separates words.
func normTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, s)
	return strings.Join(strings.Fields(s), " ")
}
