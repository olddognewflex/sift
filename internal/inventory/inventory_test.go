package inventory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/inventory"
	"github.com/olddognewflex/sift/internal/source"
	"github.com/olddognewflex/sift/internal/testutil"
)

// tree writes files (snapshot-relative path → content) under a new
// directory and returns it.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func build(t *testing.T, root string, max int64) (contract.InstructionInventory, []string) {
	t.Helper()
	inv, warnings, err := inventory.Build(root, inventory.Options{RunID: "run-1", SnapshotDigest: "sha256:abc", MaxFileBytes: max})
	if err != nil {
		t.Fatal(err)
	}
	return inv, warnings
}

func byPath(inv contract.InstructionInventory) map[string]contract.InstructionFile {
	out := map[string]contract.InstructionFile{}
	for _, f := range inv.Files {
		out[f.Path] = f
	}
	return out
}

func marshal(t *testing.T, inv contract.InstructionInventory) []byte {
	t.Helper()
	data, err := json.MarshalIndent(inv, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fixture has a file for every known location, plus decoys that must not
// be inventoried.
var fixture = map[string]string{
	// Instruction files.
	"AGENTS.md":                       "# Agents\nRun make test.\n",
	"CLAUDE.md":                       "# Claude\n",
	".claude/CLAUDE.md":               "project memory\n",
	"GEMINI.md":                       "# Gemini\n",
	"services/api/AGENTS.md":          "api rules\n",
	"internal/store/CLAUDE.md":        "store rules\n",
	"a/b/c/CLAUDE.md":                 "deep\n",
	"web/GEMINI.md":                   "web\n",
	".claude/skills/deploy/SKILL.md":  "---\nname: deploy\n---\n",
	".claude/skills/a/b/SKILL.md":     "nested skill\n",
	".claude/commands/review.md":      "review the diff\n",
	".claude/commands/git/commit.md":  "commit\n",
	".claude/agents/reviewer.md":      "reviewer\n",
	".cursorrules":                    "be terse\n",
	".cursor/rules/go.mdc":            "go rules\n",
	".kiro/steering/product.md":       "steering\n",
	".github/copilot-instructions.md": "copilot\n",
	".windsurfrules":                  "windsurf\n",
	"docs/architecture.md":            "# Overview\n",
	"docs/decisions/0001-x.md":        "# Use Git\n",
	"docs/api-spec.markdown":          "spec\n",
	"docs/Design/overview.mdx":        "# Overview\n",
	"docs/guide.md":                   "# System Architecture\n",
	// Decoys.
	"README.md": "# Project\n",
	"main.go":   "package main\n",
	// Not beside an AGENTS.md: case-insensitive filesystems (macOS)
	// would make the two one file.
	"lib/agents.md":                 "lowercase is not AGENTS.md\n",
	".claude/settings.json":         "{}\n",
	".claude/skills/deploy/ref.md":  "a skill's supporting file\n",
	"docs/benchmark.md":             "# Benchmark\n",
	"docs/specials.md":              "# Specials\n",
	"docs/fenced.md":                "```sh\n# design notes\n```\n# Usage\n",
	"docs/architecture.txt":         "not markdown\n",
	"design.md":                     "# Design\n",
	"pkg/docs/architecture.md":      "# Architecture\n",
	".github/workflows/ci.yml":      "on: push\n",
	".kiro/settings/mcp.json":       "{}\n",
	"services/api/AGENTS.md.backup": "not AGENTS.md\n",
}

func TestEveryKnownLocation(t *testing.T) {
	inv, warnings := build(t, tree(t, fixture), 0)
	if len(warnings) != 0 || len(inv.Skipped) != 0 {
		t.Errorf("warnings = %v, skipped = %v", warnings, inv.Skipped)
	}
	want := map[string]struct {
		kind    contract.InstructionKind
		pattern string
	}{
		"AGENTS.md":                       {contract.InstructionRoot, "AGENTS.md"},
		"CLAUDE.md":                       {contract.InstructionRoot, "CLAUDE.md"},
		".claude/CLAUDE.md":               {contract.InstructionRoot, ".claude/CLAUDE.md"},
		"GEMINI.md":                       {contract.InstructionRoot, "GEMINI.md"},
		"services/api/AGENTS.md":          {contract.InstructionNested, "**/AGENTS.md"},
		"internal/store/CLAUDE.md":        {contract.InstructionNested, "**/CLAUDE.md"},
		"a/b/c/CLAUDE.md":                 {contract.InstructionNested, "**/CLAUDE.md"},
		"web/GEMINI.md":                   {contract.InstructionNested, "**/GEMINI.md"},
		".claude/skills/deploy/SKILL.md":  {contract.InstructionSkill, ".claude/skills/**/SKILL.md"},
		".claude/skills/a/b/SKILL.md":     {contract.InstructionSkill, ".claude/skills/**/SKILL.md"},
		".claude/commands/review.md":      {contract.InstructionSkill, ".claude/commands/**"},
		".claude/commands/git/commit.md":  {contract.InstructionSkill, ".claude/commands/**"},
		".claude/agents/reviewer.md":      {contract.InstructionSkill, ".claude/agents/**"},
		".cursorrules":                    {contract.InstructionRule, ".cursorrules"},
		".cursor/rules/go.mdc":            {contract.InstructionRule, ".cursor/rules/**"},
		".kiro/steering/product.md":       {contract.InstructionRule, ".kiro/steering/**"},
		".github/copilot-instructions.md": {contract.InstructionRule, ".github/copilot-instructions.md"},
		".windsurfrules":                  {contract.InstructionRule, ".windsurfrules"},
		"docs/architecture.md":            {contract.InstructionDomainDoc, "docs/**/*.md"},
		"docs/decisions/0001-x.md":        {contract.InstructionDomainDoc, "docs/**/*.md"},
		"docs/api-spec.markdown":          {contract.InstructionDomainDoc, "docs/**/*.markdown"},
		"docs/Design/overview.mdx":        {contract.InstructionDomainDoc, "docs/**/*.mdx"},
		"docs/guide.md":                   {contract.InstructionDomainDoc, "docs/**/*.md"},
	}
	got := byPath(inv)
	for p, w := range want {
		f, ok := got[p]
		if !ok {
			t.Errorf("%s not inventoried", p)
			continue
		}
		if f.Kind != w.kind || f.Pattern != w.pattern || f.AutoLoaded != w.kind.AutoLoaded() || f.Content != contract.ContentText {
			t.Errorf("%s = %+v, want kind %s pattern %s", p, f, w.kind, w.pattern)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("decoy %s was inventoried", p)
		}
	}
	// Every row of the table has a fixture, so a new row needs one too.
	for _, l := range inventory.Locations {
		if !slices.ContainsFunc(inv.Files, func(f contract.InstructionFile) bool { return f.Pattern == l.Pattern }) {
			t.Errorf("location %s has no fixture", l.Pattern)
		}
	}
}

func TestAutoLoadedByKind(t *testing.T) {
	auto := map[contract.InstructionKind]bool{
		contract.InstructionRoot: true, contract.InstructionNested: true, contract.InstructionRule: true,
		contract.InstructionSkill: false, contract.InstructionDomainDoc: false,
	}
	for k, want := range auto {
		if k.AutoLoaded() != want {
			t.Errorf("%s.AutoLoaded() = %t", k, !want)
		}
	}
}

func TestCountsAndTotals(t *testing.T) {
	root := tree(t, map[string]string{
		"AGENTS.md":           "one\ntwo\nthree", // 13 bytes, no trailing newline
		"CLAUDE.md":           "",                // empty
		"x/CLAUDE.md":         "a\n\nb\n",        // 5 bytes, 3 lines
		".claude/agents/r.md": "héllo wörld\n",   // multi-byte UTF-8
	})
	inv, _ := build(t, root, 0)
	got := byPath(inv)
	check := func(p string, bytes int64, lines, tokens int) {
		t.Helper()
		f := got[p]
		if f.Bytes != bytes || f.Lines != lines || f.ApproxTokens != tokens {
			t.Errorf("%s: bytes %d lines %d tokens %d, want %d %d %d", p, f.Bytes, f.Lines, f.ApproxTokens, bytes, lines, tokens)
		}
	}
	check("AGENTS.md", 13, 3, 4)
	check("CLAUDE.md", 0, 0, 0)
	check("x/CLAUDE.md", 5, 3, 2)
	check(".claude/agents/r.md", 14, 1, 4)
	if inv.TokenEstimator != inventory.TokenEstimator || inv.MaxFileBytes != inventory.DefaultMaxFileBytes {
		t.Errorf("estimator %q, max %d", inv.TokenEstimator, inv.MaxFileBytes)
	}
	want := []contract.InstructionTotal{
		{Kind: contract.InstructionRoot, Files: 2, Bytes: 13, Lines: 3, ApproxTokens: 4},
		{Kind: contract.InstructionNested, Files: 1, Bytes: 5, Lines: 3, ApproxTokens: 2},
		{Kind: contract.InstructionSkill, Files: 1, Bytes: 14, Lines: 1, ApproxTokens: 4},
		{Kind: contract.InstructionRule},
		{Kind: contract.InstructionDomainDoc},
	}
	if !slices.Equal(inv.Totals, want) {
		t.Errorf("totals = %+v\nwant     %+v", inv.Totals, want)
	}
}

func TestEmptyInventoryIsValid(t *testing.T) {
	inv, warnings := build(t, tree(t, map[string]string{"main.go": "package main\n", "docs/usage.md": "# Usage\n"}), 0)
	if len(inv.Files) != 0 || len(warnings) != 0 {
		t.Fatalf("files = %v, warnings = %v", inv.Files, warnings)
	}
	data := marshal(t, inv)
	for _, s := range []string{`"files": []`, `"skipped": []`, `"kind": "domain_doc"`} {
		if !bytes.Contains(data, []byte(s)) {
			t.Errorf("empty inventory lacks %s:\n%s", s, data)
		}
	}
	var back contract.InstructionInventory
	if err := contract.Decode(data, &back); err != nil {
		t.Fatal(err)
	}
}

func TestSymlinks(t *testing.T) {
	outside := tree(t, map[string]string{"secret.md": "outside the snapshot\n", "skills/x/SKILL.md": "outside\n"})
	root := tree(t, map[string]string{
		"AGENTS.md":            "# Agents\n",
		"rules-src/go.mdc":     "go\n",
		"docs/architecture.md": "# Architecture\n",
	})
	link := func(target, rel string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(outside, "secret.md"), "CLAUDE.md")   // file outside
	link(filepath.Join(outside, "skills"), ".claude/skills") // directory outside
	link("../../nowhere.md", ".kiro/steering/gone.md")       // broken
	link("AGENTS.md", "pkg/CLAUDE.md")                       // relative, wrong dir: broken
	link("../AGENTS.md", "web/CLAUDE.md")                    // inside, file
	link("../docs/architecture.md", "notes/design.md")       // inside, but not a location
	link(filepath.Join(root, "rules-src"), ".cursor/rules")  // inside, directory: not followed
	link(outside, "vendor/lib")                              // outside, but cannot hide a location

	inv, warnings, err := inventory.Build(root, inventory.Options{
		RunID: "run-1", SnapshotDigest: "sha256:abc",
		// What snapshot export reports for symlinks it dropped.
		ExportSkipped: []string{
			"GEMINI.md (symlink)", "vendor/x (symlink)", "lib (submodule)", "docs/specs (symlink)",
			".claude/skills/shared (submodule)", "x.md (unsafe path)", ".claude/skills/cloned/ (submodule)",
			"docs/x\nwarning: forged (symlink)",
			"a\\b/CLAUDE.md (symlink)", // unsafe path: export doesn't check symlink paths
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantSkipped := []contract.InventorySkip{
		{Path: ".claude/skills", Reason: contract.SkipSymlinkOutside},
		{Path: ".claude/skills/cloned", Reason: contract.SkipSubmoduleNotExported},
		{Path: ".claude/skills/shared", Reason: contract.SkipSubmoduleNotExported},
		{Path: ".cursor/rules", Reason: contract.SkipSymlinkDirectory},
		{Path: ".kiro/steering/gone.md", Reason: contract.SkipSymlinkBroken},
		{Path: "CLAUDE.md", Reason: contract.SkipSymlinkOutside},
		{Path: "GEMINI.md", Reason: contract.SkipSymlinkNotExported},
		{Path: "docs/specs", Reason: contract.SkipSymlinkNotExported},
		{Path: "docs/x\nwarning: forged", Reason: contract.SkipSymlinkNotExported},
		{Path: "pkg/CLAUDE.md", Reason: contract.SkipSymlinkBroken},
	}
	if !slices.Equal(inv.Skipped, wantSkipped) {
		t.Errorf("skipped = %+v", inv.Skipped)
	}
	if len(warnings) != len(wantSkipped) {
		t.Errorf("warnings = %v, want one per skipped symlink", warnings)
	}
	for _, w := range warnings {
		if strings.ContainsAny(w, "\n\x1b") {
			t.Errorf("warning carries a raw control character: %q", w)
		}
	}
	for _, s := range wantSkipped {
		if !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, strconv.Quote(s.Path)+": "+string(s.Reason)) }) {
			t.Errorf("no warning for %s in %v", s.Path, warnings)
		}
	}
	got := byPath(inv)
	if f := got["web/CLAUDE.md"]; f.LinkTarget != "AGENTS.md" || f.Kind != contract.InstructionNested || f.Bytes != 9 || f.Lines != 1 {
		t.Errorf("in-snapshot symlink = %+v", f)
	}
	var paths []string
	for _, f := range inv.Files {
		paths = append(paths, f.Path)
		if strings.Contains(f.Path, "SKILL.md") || strings.HasPrefix(f.Path, ".cursor/") {
			t.Errorf("followed a directory symlink to %s", f.Path)
		}
	}
	if want := []string{"AGENTS.md", "docs/architecture.md", "web/CLAUDE.md"}; !slices.Equal(paths, want) {
		t.Errorf("files = %v, want %v", paths, want)
	}
	if bytes.Contains(marshal(t, inv), []byte("outside the snapshot")) {
		t.Error("content outside the snapshot leaked into the inventory")
	}
}

func TestBinaryAndOversized(t *testing.T) {
	root := tree(t, map[string]string{
		".cursor/rules/logo.mdc":       "PNG\x00\x01\x02",
		".kiro/steering/latin1.md":     "caf\xe9\n",
		"AGENTS.md":                    strings.Repeat("x", 65),
		"docs/decisions/0002-big.md":   strings.Repeat("y", 65),
		"docs/big.md":                  "# Architecture\n" + strings.Repeat("z", 64),
		"docs/binary.md":               "# Design\x00",
		"docs/decisions/0003-small.md": "# ADR\n",
	})
	// Oversized files are never opened: make them unreadable to prove it.
	for _, rel := range []string{"AGENTS.md", "docs/decisions/0002-big.md", "docs/big.md"} {
		if err := os.Chmod(filepath.Join(root, filepath.FromSlash(rel)), 0); err != nil {
			t.Fatal(err)
		}
	}
	if f, err := os.Open(filepath.Join(root, "AGENTS.md")); err == nil {
		f.Close()
		t.Skip("running with privileges that ignore file modes")
	}
	inv, _ := build(t, root, 64)
	got := byPath(inv)
	want := map[string]struct {
		content contract.InstructionContent
		bytes   int64
	}{
		".cursor/rules/logo.mdc":       {contract.ContentBinary, 6},
		".kiro/steering/latin1.md":     {contract.ContentBinary, 5},
		"AGENTS.md":                    {contract.ContentOversized, 65},
		"docs/decisions/0002-big.md":   {contract.ContentOversized, 65},
		"docs/decisions/0003-small.md": {contract.ContentText, 6},
	}
	// A doc whose path does not mark it is judged by its title, which is
	// not read from an oversized or binary file, so it is left out.
	for _, p := range []string{"docs/big.md", "docs/binary.md"} {
		if _, ok := got[p]; ok {
			t.Errorf("%s inventoried without a readable title", p)
		}
	}
	if len(got) != len(want) {
		t.Errorf("files = %+v", inv.Files)
	}
	for p, w := range want {
		f := got[p]
		if f.Content != w.content || f.Bytes != w.bytes {
			t.Errorf("%s = %+v, want %s %d bytes", p, f, w.content, w.bytes)
		}
		if f.Content != contract.ContentText && (f.Lines != 0 || f.ApproxTokens != 0) {
			t.Errorf("%s: unread content was counted: %+v", p, f)
		}
	}
	if inv.Totals[0].Bytes != 65 || inv.Totals[0].Lines != 0 {
		t.Errorf("root totals = %+v", inv.Totals[0])
	}
}

func TestDomainDocRule(t *testing.T) {
	cases := []struct {
		path, title string
		want        bool
	}{
		{"docs/architecture.md", "", true},
		{"docs/decisions/0001-snapshot.md", "", true},
		{"docs/adr/0001.md", "", true},
		{"docs/ADRs/use-go.md", "", true},
		{"docs/api-spec.md", "", true},
		{"docs/specs/auth.md", "", true},
		{"docs/system_design.md", "", true},
		{"docs/overview.md", "Sift Architecture (MVP)", true},
		{"docs/overview.md", "ADR 0002: Claude Code harness", true},
		{"docs/overview.md", "Payment Specification", true},
		{"docs/overview.md", "Usage", false},
		{"docs/specials.md", "", false},
		{"docs/designer-notes.md", "", false},
		{"docs/architectures.md", "", false},
	}
	for _, c := range cases {
		if got := inventory.IsDomainDoc(c.path, c.title); got != c.want {
			t.Errorf("IsDomainDoc(%q, %q) = %t", c.path, c.title, got)
		}
	}
	titles := map[string]string{
		"# Title\n":                       "Title",
		"intro\n# Second\n# Third\n":      "Second",
		"## Sub\n":                        "",
		"#NoSpace\n":                      "",
		"```\n# comment\n```\n# Real\r\n": "Real",
		"~~~\n# comment\n~~~\n":           "",
		// A shorter or different fence inside a block does not close it.
		"````md\n```\n# Usage\n```\n````\n# Architecture\n": "Architecture",
		"~~~\n```\n# Design\n~~~\n# Usage\n":                "Usage",
		"```\n~~~\n# Inner\n```\n# Outer\n":                 "Outer",
		// A closing fence may be longer, but carries no info string.
		"```\n# a\n```` go\n# b\n`````\n# Real\n": "Real",
		// Fences may be indented by up to three spaces.
		"   ```\n# Inner\n   ```\n# Outer\n": "Outer",
		"    ```\n# Real\n":                  "Real",
		// A backtick in a backtick fence's info string is not a fence.
		"``` a`b\n# Real\n": "Real",
		// Headings may be indented by up to three spaces.
		"   # Architecture\n":             "Architecture",
		" # First\n# Second\n":            "First",
		"    # Code\n# Real\n":            "Real",
		"```\n   # Inner\n```\n# Outer\n": "Outer",
	}
	for in, want := range titles {
		if got := inventory.Title([]byte(in)); got != want {
			t.Errorf("Title(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTrailingDoubleStarNeedsASegment(t *testing.T) {
	for rel, want := range map[string]bool{".claude/commands": false, ".claude/commands/x.md": true, ".kiro/steering": false} {
		if _, got := inventory.Match(rel); got != want {
			t.Errorf("Match(%q) = %t", rel, got)
		}
	}
}

func TestRelevant(t *testing.T) {
	for rel, want := range map[string]bool{
		"CLAUDE.md": true, "pkg/CLAUDE.md": true, ".cursorrules": true,
		".claude": true, ".claude/skills": true, ".claude/skills/x": true,
		".cursor/rules": true, ".kiro": true, "docs": true, "docs/adr": true,
		".github": true, ".github/workflows": false,
		"vendor": false, "vendor/lib": false, "pkg/sub": false, "notes/design.md": false,
		// Git doesn't say whether a symlink's target is a directory, so
		// anything below a root-anchored ** row could hide a file.
		"docs/img/logo.png": true, ".claude/skills/x/ref.md": true,
	} {
		if got := inventory.Relevant(rel); got != want {
			t.Errorf("Relevant(%q) = %t", rel, got)
		}
	}
}

// TestReproducible: the same snapshot content gives identical bytes,
// however and wherever the snapshot was written.
func TestReproducible(t *testing.T) {
	a, _ := build(t, tree(t, fixture), 0)
	b, _ := build(t, tree(t, fixture), 0)
	if !bytes.Equal(marshal(t, a), marshal(t, b)) {
		t.Fatal("two builds of the same content differ")
	}

	ctx := context.Background()
	repo := testutil.GitRepo(t, fixture)
	st, err := source.Inspect(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	var out [][]byte
	var digests []string
	for _, dir := range []string{"one", "two"} {
		dest := filepath.Join(t.TempDir(), dir)
		snap, err := source.Export(ctx, st, contract.DirtyRefuse, dest)
		if err != nil {
			t.Fatal(err)
		}
		inv, _, err := inventory.Build(dest, inventory.Options{RunID: "run-1", SnapshotDigest: snap.Digest})
		if err != nil {
			t.Fatal(err)
		}
		out, digests = append(out, marshal(t, inv)), append(digests, snap.Digest)
	}
	if digests[0] != digests[1] || !bytes.Equal(out[0], out[1]) {
		t.Fatalf("two exports of one commit gave different inventories:\n%s\n%s", out[0], out[1])
	}
	if !bytes.Contains(out[0], []byte(digests[0])) {
		t.Error("inventory does not record the snapshot digest")
	}
}
