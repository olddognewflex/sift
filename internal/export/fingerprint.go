package export

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/olddognewflex/sift/internal/contract"
)

// fingerprintVersion is hashed into every fingerprint, so a change to the
// inputs below changes every fingerprint instead of silently colliding
// with old ones.
const fingerprintVersion = "sift-fp-v1"

// Fingerprint returns a finding's stable identity across runs, such as
// sift-0123456789ab. Exported issues carry it as a label.
//
// It hashes the category, the normalized title, and the set of location
// paths. Line numbers are deliberately left out, so a re-audit after
// unrelated edits that shift the code still matches; so are the finding ID
// (assigned per run) and the wording of the claim (rewritten by every
// reviewer pass).
func Fingerprint(f contract.Finding) string {
	paths := make([]string, 0, len(f.Locations))
	for _, l := range f.Locations {
		paths = append(paths, path.Clean(l.Path))
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	in := fingerprintVersion + "\n" + string(f.Category) + "\n" + normTitle(f.Title) + "\n" + strings.Join(paths, "\n")
	sum := sha256.Sum256([]byte(in))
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
