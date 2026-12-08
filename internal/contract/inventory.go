package contract

import (
	"fmt"
)

// KindInstructionInventory is the inventory of agent-facing instruction
// files in an audit's snapshot (artifacts/instruction-inventory.json).
const KindInstructionInventory = "instruction_inventory"

// InstructionKind classifies an agent-facing file.
type InstructionKind string

const (
	// InstructionRoot is a top-level instruction file (AGENTS.md, CLAUDE.md,
	// GEMINI.md at the repository root, and .claude/CLAUDE.md).
	InstructionRoot InstructionKind = "root_instructions"
	// InstructionNested is an instruction file in a subdirectory.
	InstructionNested InstructionKind = "nested_instructions"
	// InstructionSkill is a skill, command, or subagent definition.
	InstructionSkill InstructionKind = "skill"
	// InstructionRule is a tool-specific rule or steering file.
	InstructionRule InstructionKind = "rule"
	// InstructionDomainDoc is an architecture, design, spec, or ADR document.
	InstructionDomainDoc InstructionKind = "domain_doc"
)

func (InstructionKind) Enum() []string {
	return []string{"root_instructions", "nested_instructions", "skill", "rule", "domain_doc"}
}

// AutoLoaded reports whether a harness loads files of this kind into an
// agent's context without being asked. Skills and docs are opened on demand.
func (k InstructionKind) AutoLoaded() bool {
	return k == InstructionRoot || k == InstructionNested || k == InstructionRule
}

// InstructionContent says whether a file's content was read and counted.
type InstructionContent string

const (
	ContentText InstructionContent = "text"
	// ContentBinary: a NUL byte or invalid UTF-8; lines and tokens are not
	// counted.
	ContentBinary InstructionContent = "binary"
	// ContentOversized: larger than max_file_bytes; the file is not opened.
	ContentOversized InstructionContent = "oversized"
)

func (InstructionContent) Enum() []string { return []string{"text", "binary", "oversized"} }

// InventorySkipReason says why a path was left out of the inventory.
type InventorySkipReason string

const (
	// SkipSymlinkNotExported and SkipSubmoduleNotExported: snapshot export
	// drops symlinks and submodules, so what they hold is absent from the
	// snapshot (see repository.skipped_paths).
	SkipSymlinkNotExported   InventorySkipReason = "symlink_not_exported"
	SkipSubmoduleNotExported InventorySkipReason = "submodule_not_exported"
	// The rest arise only for symlinks inside the snapshot, which export
	// never creates.
	SkipSymlinkOutside InventorySkipReason = "symlink_outside_snapshot"
	SkipSymlinkBroken  InventorySkipReason = "broken_symlink"
	// SkipSymlinkDirectory: symlinks to directories are never followed.
	SkipSymlinkDirectory InventorySkipReason = "symlink_directory"
)

func (InventorySkipReason) Enum() []string {
	return []string{"symlink_not_exported", "submodule_not_exported", "symlink_outside_snapshot", "broken_symlink", "symlink_directory"}
}

// InstructionFile is one inventoried file.
type InstructionFile struct {
	Path         string             `json:"path" desc:"Path relative to the snapshot root, using forward slashes."`
	Kind         InstructionKind    `json:"kind"`
	Pattern      string             `json:"pattern" desc:"The known-location pattern that matched."`
	AutoLoaded   bool               `json:"auto_loaded" desc:"A harness loads it without being asked; otherwise it is opened on demand."`
	Content      InstructionContent `json:"content"`
	Bytes        int64              `json:"bytes"`
	Lines        int                `json:"lines" desc:"Text only; 0 when the content was not read."`
	ApproxTokens int                `json:"approx_tokens" desc:"Text only, see token_estimator; 0 when the content was not read."`
	LinkTarget   string             `json:"link_target,omitempty" desc:"For a symlink inside the snapshot: the snapshot-relative path it resolves to."`
}

// InstructionTotal sums the files of one kind.
type InstructionTotal struct {
	Kind         InstructionKind `json:"kind"`
	Files        int             `json:"files"`
	Bytes        int64           `json:"bytes"`
	Lines        int             `json:"lines"`
	ApproxTokens int             `json:"approx_tokens"`
}

// InventorySkip is a path the inventory did not record.
type InventorySkip struct {
	Path   string              `json:"path"`
	Reason InventorySkipReason `json:"reason"`
}

// InstructionInventory lists every agent-facing file in a snapshot. It is
// computed in code and, apart from run_id, depends only on the snapshot's
// content and the paths its export skipped (the digest covers only the
// former). An empty inventory is valid.
type InstructionInventory struct {
	Header
	SnapshotDigest string             `json:"snapshot_digest"`
	TokenEstimator string             `json:"token_estimator" desc:"How approx_tokens is computed."`
	MaxFileBytes   int64              `json:"max_file_bytes" desc:"Larger files are recorded as oversized and not read."`
	Files          []InstructionFile  `json:"files" desc:"Sorted by path."`
	Totals         []InstructionTotal `json:"totals" desc:"One per kind, in kind order."`
	Skipped        []InventorySkip    `json:"skipped" desc:"Sorted by path."`
}

func (inv InstructionInventory) Validate() error {
	var p problems
	inv.Header.validate(&p, KindInstructionInventory)
	p.required("snapshot_digest", inv.SnapshotDigest)
	p.required("token_estimator", inv.TokenEstimator)
	if inv.MaxFileBytes < 1 {
		p.add("max_file_bytes", "must be positive")
	}
	sums := map[InstructionKind]*InstructionTotal{}
	for i, f := range inv.Files {
		fld := fmt.Sprintf("files[%d]", i)
		if !ValidRelPath(f.Path) {
			p.add(fld+".path", "%q is not a clean relative path", f.Path)
		}
		if i > 0 && inv.Files[i-1].Path >= f.Path {
			p.add(fld+".path", "%q is not sorted after %q, or is a duplicate", f.Path, inv.Files[i-1].Path)
		}
		checkEnum(&p, fld+".kind", f.Kind)
		checkEnum(&p, fld+".content", f.Content)
		p.required(fld+".pattern", f.Pattern)
		if f.AutoLoaded != f.Kind.AutoLoaded() {
			p.add(fld+".auto_loaded", "is %t, but kind %s implies %t", f.AutoLoaded, f.Kind, f.Kind.AutoLoaded())
		}
		if f.LinkTarget != "" && !ValidRelPath(f.LinkTarget) {
			p.add(fld+".link_target", "%q is not a clean relative path", f.LinkTarget)
		}
		switch {
		case f.Bytes < 0 || f.Lines < 0 || f.ApproxTokens < 0:
			p.add(fld, "counts must not be negative")
		case f.Content != ContentText && (f.Lines != 0 || f.ApproxTokens != 0):
			p.add(fld, "%s content is not read, so it has no line or token count", f.Content)
		case f.Content == ContentOversized && f.Bytes <= inv.MaxFileBytes:
			p.add(fld+".bytes", "%d does not exceed max_file_bytes", f.Bytes)
		case f.Content != ContentOversized && f.Bytes > inv.MaxFileBytes:
			p.add(fld+".bytes", "%d exceeds max_file_bytes but content is %s", f.Bytes, f.Content)
		}
		t := sums[f.Kind]
		if t == nil {
			t = &InstructionTotal{Kind: f.Kind}
			sums[f.Kind] = t
		}
		t.Files++
		t.Bytes += f.Bytes
		t.Lines += f.Lines
		t.ApproxTokens += f.ApproxTokens
	}
	kinds := InstructionKind("").Enum()
	if len(inv.Totals) != len(kinds) {
		p.add("totals", "have %d entries, want one per kind (%d)", len(inv.Totals), len(kinds))
	} else {
		for i, t := range inv.Totals {
			want := InstructionTotal{Kind: InstructionKind(kinds[i])}
			if s := sums[want.Kind]; s != nil {
				want = *s
			}
			if t != want {
				p.add(fmt.Sprintf("totals[%d]", i), "got %+v, want %+v", t, want)
			}
		}
	}
	for i, s := range inv.Skipped {
		fld := fmt.Sprintf("skipped[%d]", i)
		if !ValidRelPath(s.Path) {
			p.add(fld+".path", "%q is not a clean relative path", s.Path)
		}
		if i > 0 && inv.Skipped[i-1].Path >= s.Path {
			p.add(fld+".path", "%q is not sorted after %q, or is a duplicate", s.Path, inv.Skipped[i-1].Path)
		}
		checkEnum(&p, fld+".reason", s.Reason)
	}
	return p.err()
}
