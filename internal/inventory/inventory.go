// Package inventory lists the agent-facing instruction files in an audit
// snapshot: a deterministic step, computed in code from a fixed table of
// known locations, so later stages work from a testable list instead of
// whatever an agent happens to find.
//
// It reads the snapshot as data. Sift's own harness isolation (ADR 0002,
// ADR 0005) is unaffected: audit agents never load these files as
// instructions.
package inventory

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/olddognewflex/sift/internal/contract"
)

const (
	// DefaultMaxFileBytes is the size above which a file is recorded as
	// oversized and not opened.
	DefaultMaxFileBytes = 1 << 20
	// TokenEstimator describes the approximate token count: about four
	// bytes of UTF-8 text per token, as for English prose and code.
	TokenEstimator = "ceil(bytes / 4)"
)

// Location is one known place where agent-facing files live. Pattern is
// a slash-separated glob over snapshot-relative paths: `*` matches within
// one segment and `**` matches zero or more whole segments.
type Location struct {
	Pattern string
	Kind    contract.InstructionKind
	// Doc restricts the match to domain documents (see IsDomainDoc).
	Doc bool
}

// Locations is the table of known locations. The first matching row
// classifies a file, so root files precede the any-depth rows.
var Locations = []Location{
	{"AGENTS.md", contract.InstructionRoot, false},
	{"CLAUDE.md", contract.InstructionRoot, false},
	{".claude/CLAUDE.md", contract.InstructionRoot, false},
	{"GEMINI.md", contract.InstructionRoot, false},
	{"**/AGENTS.md", contract.InstructionNested, false},
	{"**/CLAUDE.md", contract.InstructionNested, false},
	{"**/GEMINI.md", contract.InstructionNested, false},
	{".claude/skills/**/SKILL.md", contract.InstructionSkill, false},
	{".claude/commands/**", contract.InstructionSkill, false},
	{".claude/agents/**", contract.InstructionSkill, false},
	{".cursorrules", contract.InstructionRule, false},
	{".cursor/rules/**", contract.InstructionRule, false},
	{".kiro/steering/**", contract.InstructionRule, false},
	{".github/copilot-instructions.md", contract.InstructionRule, false},
	{".windsurfrules", contract.InstructionRule, false},
	{"docs/**/*.md", contract.InstructionDomainDoc, true},
	{"docs/**/*.markdown", contract.InstructionDomainDoc, true},
	{"docs/**/*.mdx", contract.InstructionDomainDoc, true},
}

// docWords mark a document under docs/ as architecture, design, spec, or
// ADR when one appears as a word of its path or of its title.
var docWords = map[string]bool{
	"architecture": true, "architectural": true,
	"design": true, "designs": true,
	"spec": true, "specs": true, "specification": true, "specifications": true,
	"adr": true, "adrs": true, "decision": true, "decisions": true,
}

// Options configures Build.
type Options struct {
	RunID          string
	SnapshotDigest string
	// MaxFileBytes defaults to DefaultMaxFileBytes.
	MaxFileBytes int64
	// ExportSkipped is the snapshot export's skipped paths
	// (manifest repository.skipped_paths, "path (why)"). Snapshot export
	// drops symlinks and submodules, so agent-facing files behind them are
	// only visible here.
	ExportSkipped []string
}

// notExported maps an export skip suffix to the inventory's reason.
var notExported = map[string]contract.InventorySkipReason{
	" (symlink)":   contract.SkipSymlinkNotExported,
	" (submodule)": contract.SkipSubmoduleNotExported,
}

// Build inventories the snapshot at root. The result is sorted and has no
// timestamps, so for the same snapshot content, export skipped paths and
// run ID it marshals to identical bytes. Warnings describe skipped paths.
func Build(root string, opts Options) (contract.InstructionInventory, []string, error) {
	inv, warnings, err := build(root, opts)
	if err != nil {
		return inv, nil, fmt.Errorf("instruction inventory: %w", err)
	}
	return inv, warnings, nil
}

func build(root string, opts Options) (contract.InstructionInventory, []string, error) {
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	inv := contract.InstructionInventory{
		Header:         contract.NewHeader(contract.KindInstructionInventory, opts.RunID),
		SnapshotDigest: opts.SnapshotDigest,
		TokenEstimator: TokenEstimator,
		MaxFileBytes:   opts.MaxFileBytes,
		Files:          []contract.InstructionFile{},
		Skipped:        []contract.InventorySkip{},
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return inv, nil, err
	}
	var warnings []string
	skip := func(rel string, reason contract.InventorySkipReason) {
		inv.Skipped = append(inv.Skipped, contract.InventorySkip{Path: rel, Reason: reason})
		// Quoted: the path comes from the audited repository and reaches
		// the terminal and `sift status`.
		warnings = append(warnings, fmt.Sprintf("instruction inventory skipped %q: %s", rel, reason))
	}
	for _, s := range opts.ExportSkipped {
		for suffix, reason := range notExported {
			// Export reports unsafe paths unchecked; they can't be recorded.
			rel, ok := strings.CutSuffix(s, suffix)
			// Untracked nested repositories are listed with a trailing slash.
			rel = strings.TrimSuffix(rel, "/")
			if ok && contract.ValidRelPath(rel) && Relevant(rel) {
				skip(rel, reason)
			}
		}
	}
	err = filepath.WalkDir(realRoot, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(realRoot, full)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		target := full
		var link string
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			if !Relevant(rel) {
				return nil
			}
			resolved, reason := resolveLink(realRoot, full)
			if reason != "" {
				skip(rel, reason)
				return nil
			}
			target, link = resolved, relSlash(realRoot, resolved)
		case !d.Type().IsRegular():
			return nil
		}
		f, ok, err := inspect(rel, target, opts.MaxFileBytes)
		if err != nil || !ok {
			return err
		}
		f.LinkTarget = link
		inv.Files = append(inv.Files, f)
		return nil
	})
	if err != nil {
		return inv, nil, err
	}
	// WalkDir visits in lexical order per directory, which is not a total
	// order over paths ("a/b" vs "a-b"); sort explicitly.
	slices.SortFunc(inv.Files, func(a, b contract.InstructionFile) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(inv.Skipped, func(a, b contract.InventorySkip) int { return strings.Compare(a.Path, b.Path) })
	inv.Totals = totals(inv.Files)
	return inv, warnings, inv.Validate()
}

// resolveLink resolves a symlink to a file inside the snapshot. It never
// follows one to a directory: the directory's own path is walked anyway.
func resolveLink(root, full string) (string, contract.InventorySkipReason) {
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", contract.SkipSymlinkBroken
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", contract.SkipSymlinkOutside
	}
	if fi, err := os.Stat(resolved); err == nil && fi.IsDir() {
		return "", contract.SkipSymlinkDirectory
	}
	return resolved, ""
}

// Relevant reports whether a symlink or submodule at rel could hide
// agent-facing files: it matches a location, or could be a directory on
// the way to or inside a root-anchored one (Git does not say whether a
// symlink's target is a directory). The any-depth rows (`**/CLAUDE.md`)
// would make every directory relevant, so they count only as matches.
func Relevant(rel string) bool {
	if _, ok := Match(rel); ok {
		return true
	}
	segs := strings.Split(rel, "/")
	for _, l := range Locations {
		pat := strings.Split(l.Pattern, "/")
		if pat[0] != "**" && dirPrefix(pat, segs) {
			return true
		}
	}
	return false
}

// dirPrefix reports whether segs can be the leading directories of a path
// that matches pat.
func dirPrefix(pat, segs []string) bool {
	switch {
	case len(segs) == 0:
		return len(pat) > 0
	case len(pat) == 0:
		return false
	case pat[0] == "**":
		return true
	}
	ok, err := path.Match(pat[0], segs[0])
	return ok && err == nil && dirPrefix(pat[1:], segs[1:])
}

func relSlash(root, full string) string {
	rel, _ := filepath.Rel(root, full)
	return filepath.ToSlash(rel)
}

// inspect classifies and measures one file. ok is false when the file is
// not agent-facing.
func inspect(rel, full string, maxBytes int64) (contract.InstructionFile, bool, error) {
	loc, ok := Match(rel)
	if !ok {
		return contract.InstructionFile{}, false, nil
	}
	fi, err := os.Stat(full)
	if err != nil || !fi.Mode().IsRegular() {
		return contract.InstructionFile{}, false, err
	}
	f := contract.InstructionFile{
		Path: rel, Kind: loc.Kind, Pattern: loc.Pattern, AutoLoaded: loc.Kind.AutoLoaded(),
		Content: contract.ContentOversized, Bytes: fi.Size(),
	}
	docByPath := !loc.Doc || IsDomainDoc(rel, "")
	if f.Bytes > maxBytes {
		// Not opened, so a doc whose path doesn't mark it can't be judged
		// by its title and is left out.
		return f, docByPath, nil
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return f, false, err
	}
	f.Bytes = int64(len(data))
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		f.Content = contract.ContentBinary
		return f, docByPath, nil
	}
	if !docByPath && !IsDomainDoc(rel, Title(data)) {
		return f, false, nil
	}
	f.Content, f.Lines, f.ApproxTokens = contract.ContentText, countLines(data), (len(data)+3)/4
	return f, true, nil
}

// Match returns the first known location matching the snapshot-relative
// path rel.
func Match(rel string) (Location, bool) {
	for _, l := range Locations {
		if glob(strings.Split(l.Pattern, "/"), strings.Split(rel, "/")) {
			return l, true
		}
	}
	return Location{}, false
}

// MatchGlob reports whether the slash-separated pattern matches the
// relative path rel, with the semantics of Location patterns.
func MatchGlob(pattern, rel string) bool {
	return glob(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

func glob(pat, segs []string) bool {
	if len(pat) == 0 {
		return len(segs) == 0
	}
	if pat[0] == "**" {
		if len(pat) == 1 {
			// A trailing ** matches what is inside, not the directory.
			return len(segs) > 0
		}
		for i := 0; i <= len(segs); i++ {
			if glob(pat[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], segs[0])
	return ok && err == nil && glob(pat[1:], segs[1:])
}

// IsDomainDoc is the domain-document rule: a Markdown file under docs/ is
// an architecture, design, spec, or ADR document when a word of its path
// below docs/ (directory names and file name without extension) or of its
// title is one of docWords. Words are maximal runs of letters and digits,
// compared case-insensitively.
func IsDomainDoc(rel, title string) bool {
	below := strings.TrimPrefix(rel, "docs/")
	below = strings.TrimSuffix(below, path.Ext(below))
	return hasDocWord(below) || hasDocWord(title)
}

func hasDocWord(s string) bool {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	return slices.ContainsFunc(words, func(w string) bool { return docWords[w] })
}

// Title returns the text of a Markdown document's first level-one ATX
// heading ("# Title") outside fenced code blocks, or "". As in
// CommonMark, the heading may be indented by up to three spaces, and a
// fenced block opened by n backticks or tildes closes only on a line of
// at least n of the same character with nothing after it.
func Title(data []byte) string {
	var open fence
	for line := range strings.Lines(strings.TrimPrefix(string(data), "\uFEFF")) {
		line = strings.TrimRight(line, "\r\n")
		f, ok := parseFence(line)
		switch {
		case open.n == 0 && ok:
			open = f
			continue
		case open.n > 0:
			if ok && f.char == open.char && f.n >= open.n && f.info == "" {
				open = fence{}
			}
			continue
		}
		if t, ok := strings.CutPrefix(trimIndent(line), "# "); ok {
			return strings.TrimSpace(t)
		}
	}
	return ""
}

// fence is a Markdown code fence line: its character, run length, and
// the trimmed text after the run. A zero n means no fence.
type fence struct {
	char byte
	n    int
	info string
}

// trimIndent strips up to three leading spaces, the indent CommonMark
// allows before a block marker. A line indented further is returned
// unchanged, so it can't match one (it is an indented code block).
func trimIndent(line string) string {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 {
		return line
	}
	return rest
}

// parseFence reports whether line is a CommonMark code fence: up to
// three spaces of indent, then three or more backticks or tildes. A
// backtick fence's info string may not contain a backtick.
func parseFence(line string) (fence, bool) {
	rest := trimIndent(line)
	if rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return fence{}, false
	}
	c := rest[0]
	n := len(rest) - len(strings.TrimLeft(rest, string(c)))
	if n < 3 {
		return fence{}, false
	}
	info := strings.Trim(rest[n:], " \t")
	if c == '`' && strings.Contains(info, "`") {
		return fence{}, false
	}
	return fence{char: c, n: n, info: info}, true
}

func countLines(data []byte) int {
	n := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func totals(files []contract.InstructionFile) []contract.InstructionTotal {
	kinds := contract.InstructionKind("").Enum()
	out := make([]contract.InstructionTotal, len(kinds))
	for i, k := range kinds {
		out[i].Kind = contract.InstructionKind(k)
		for _, f := range files {
			if f.Kind == out[i].Kind {
				out[i].Files++
				out[i].Bytes += f.Bytes
				out[i].Lines += f.Lines
				out[i].ApproxTokens += f.ApproxTokens
			}
		}
	}
	return out
}
