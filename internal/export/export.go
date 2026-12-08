// Package export turns a run's findings into issues.
//
// The markdown target writes one document per finding in the run's export
// directory, in the format `tkt apply` reads (front matter, then a # title,
// then the body). The tkt target creates one ticket per finding with the
// tkt CLI (tkt.go). Every export is recorded in export/index.json, one
// entry per finding and target, so exporting again replaces entries
// instead of adding duplicates, and a finding whose document or ticket
// is already in place is left untouched.
package export

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
	"github.com/olddognewflex/sift/internal/storage"
)

// Action says what an export did with one finding.
type Action string

const (
	// ActionWrote: the document was new or differed, and was written.
	ActionWrote Action = "wrote"
	// ActionUnchanged: the document already held exactly these bytes, or
	// the ticket was already recorded and labelled.
	ActionUnchanged Action = "unchanged"
	// ActionWouldWrite: a dry run found the document new or different.
	ActionWouldWrite Action = "would write"

	// tkt target (tkt.go), and what a dry run would do.
	ActionCreated     Action = "created"
	ActionReused      Action = "reused"
	ActionLabeled     Action = "labeled"
	ActionWouldCreate Action = "would create"
	ActionWouldReuse  Action = "would reuse"
	ActionWouldLabel  Action = "would label"
	// ActionPending: an earlier create of a ticket for the finding's
	// fingerprint failed and may have filed one, so it was skipped (see
	// Options.Record and Options.RetryPending).
	ActionPending Action = "pending"
	// ActionRecorded: the ticket key given in Options.Record was recorded.
	ActionRecorded    Action = "recorded"
	ActionWouldRecord Action = "would record"
)

// Options configures one export.
type Options struct {
	Run *storage.Run
	// Target is where to export; empty chooses automatically.
	Target contract.ExportTarget
	// States is the full set of validation states to export.
	States []contract.ValidationState
	// DryRun reports what would be written and writes nothing.
	DryRun bool
	// RetryPending creates tickets for findings that a failed create left
	// pending (tkt target); without it they are skipped.
	RetryPending bool
	// Record maps finding IDs to the keys of tickets that already exist
	// for them, such as one a failed create filed (tkt target).
	Record map[string]string
	Now    func() time.Time
	// Log receives notes, such as a document that is being overwritten.
	// Nil discards them.
	Log io.Writer
}

// Item is the outcome for one exported finding.
type Item struct {
	FindingID   string
	Fingerprint string
	Title       string
	State       contract.ValidationState
	// File is the document's run-relative path (markdown target).
	File string
	// Key is the finding's ticket (tkt target); empty for would create.
	Key    string
	Action Action
}

// Result describes an export.
type Result struct {
	Target contract.ExportTarget
	// Dir is the run-relative directory documents are written to
	// (markdown target).
	Dir   string
	Items []Item
}

// CheckStates validates the states to export. Rejected findings were
// refuted and candidates were never validated, so neither is an issue.
func CheckStates(states []contract.ValidationState) error {
	if len(states) == 0 {
		return errors.New("at least one state is required")
	}
	for _, s := range states {
		switch {
		case !contract.Valid(s):
			return fmt.Errorf("%q is not one of %v", s, s.Enum())
		case s == contract.StateRejected:
			return errors.New("rejected findings are not exported: the validator refuted them")
		case s == contract.StateCandidate:
			return errors.New("candidate findings are not exported: they have not been validated")
		}
	}
	return nil
}

// Run exports the findings of an audit run that are in one of opts.States.
func Run(ctx context.Context, opts Options) (Result, error) {
	if err := CheckStates(opts.States); err != nil {
		return Result{}, err
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	log := opts.Log
	if log == nil {
		log = io.Discard
	}
	run := opts.Run
	data, err := report.Load(run)
	if err != nil {
		return Result{}, err
	}
	if v := data.Manifest.Verifies; v != nil {
		return Result{}, fmt.Errorf("run %s is a verify run (of %s); export findings from an audit run", run.ID, v.Run)
	}
	var items []report.Item
	for _, it := range data.Items {
		if slices.Contains(opts.States, it.State) {
			items = append(items, it)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(opts.Record)) {
		if !contract.ValidTktKey(opts.Record[id]) {
			return Result{}, fmt.Errorf("--record %s=%s: %q is not a ticket key", id, opts.Record[id], opts.Record[id])
		}
		if !slices.ContainsFunc(items, func(it report.Item) bool { return it.ID == id }) {
			return Result{}, fmt.Errorf("--record %s=%s: finding %s is not among the findings of run %s being exported (see --state)", id, opts.Record[id], id, run.ID)
		}
	}
	if len(items) == 0 {
		return Result{Target: opts.Target}, nil
	}
	slices.SortFunc(items, func(a, b report.Item) int { return cmp.Compare(a.ID, b.ID) })
	repo := data.Manifest.Repository.Path
	target, note, err := ResolveTarget(ctx, opts.Target, repo)
	if err != nil {
		return Result{}, err
	}
	if note != "" {
		fmt.Fprintln(log, note)
	}
	if (len(opts.Record) > 0 || opts.RetryPending) && target != contract.ExportTkt {
		return Result{}, fmt.Errorf("--record and --retry-pending apply only to the tkt target, and this export goes to %s; nothing was exported", target)
	}
	// Read the remote before taking the lock, so git never runs under it.
	lk := newLinks(ctx, data.Manifest.Repository)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	// Check every finding ID before writing anything. IDs are only
	// required to be non-blank, so a crafted run could otherwise name a
	// file outside the run directory. The tkt target names no files, but
	// keeps the same allowlist: IDs also go into --record ID=KEY and into
	// messages, and it keeps "=", "," and path characters out of them.
	files := make([]string, len(items))
	fps := make([]string, len(items))
	byFP := map[string]string{}
	for i, it := range items {
		if !safeID.MatchString(it.ID) {
			return Result{}, fmt.Errorf("finding ID %q in run %s cannot be used as a file name (want letters, digits, - and _, starting with a letter or digit); nothing was exported", it.ID, run.ID)
		}
		// Only Markdown names files after finding IDs; the tkt index
		// tells F1 and f1 apart.
		if target == contract.ExportMarkdown {
			// On case-insensitive filesystems (macOS, Windows) such IDs
			// would share one file and overwrite each other. Compare with
			// every finding in the run, whatever its state: an export with
			// another --state would otherwise write the other one over
			// this file.
			for _, other := range data.Items {
				if other.ID != it.ID && strings.EqualFold(other.ID, it.ID) {
					a, b := min(other.ID, it.ID), max(other.ID, it.ID)
					return Result{}, fmt.Errorf("finding IDs %q and %q in run %s differ only in letter case and would share a file; nothing was exported", a, b, run.ID)
				}
			}
			files[i] = path.Join(storage.ExportDir, it.ID+".md")
			if !contract.ValidRelPath(files[i]) {
				return Result{}, fmt.Errorf("export path %q for finding %s is not a clean run-relative path; nothing was exported", files[i], it.ID)
			}
		}
		fps[i] = Fingerprint(it.Finding)
		if other, ok := byFP[fps[i]]; ok {
			fmt.Fprintf(log, "sift: %s and %s share fingerprint %s; trackers will treat them as one issue\n", other, it.ID, fps[i])
		} else {
			byFP[fps[i]] = it.ID
		}
	}

	// A writing tkt export takes the repository's export lock first, so
	// no other tkt export of the repository from this runs directory
	// changes its index while this one reads other runs' indexes
	// (priorTickets) and files tickets.
	if target == contract.ExportTkt && !opts.DryRun {
		unlockRepo, err := acquireRepoLock(ctx, filepath.Dir(run.Dir), repo, func() {
			fmt.Fprintf(log, "sift: waiting for another tkt export of %s to finish; press Ctrl-C to stop (nothing has been exported yet)\n", repo)
		})
		if err != nil {
			return Result{}, err
		}
		defer unlockRepo()
	}

	// Every file operation below goes through root, so a symbolic link
	// that leads out of the run (export/ itself, or a document) is
	// refused instead of followed.
	root, err := run.OpenRoot()
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	// Hold the run's lock from reading the index until the updated index
	// is in place, so concurrent exports cannot drop each other's entries.
	// A dry run writes nothing and takes it shared, for a consistent view.
	// Locks are always taken repository first, then run, so two exports
	// cannot each hold one and wait for the other. Ctrl-C while waiting
	// for either returns context.Canceled, with nothing written.
	unlock, err := acquireLock(ctx, root, !opts.DryRun)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	if lockedHook != nil {
		lockedHook(run)
	}

	index, err := readIndex(run, root)
	if err != nil {
		return Result{}, err
	}
	j := &job{opts: opts, run: run, root: root, index: index, items: items, fps: fps, links: lk, now: now, log: log, res: Result{Target: target}}
	if target == contract.ExportTkt {
		return j.tkt(ctx, repo)
	}
	j.res.Dir = storage.ExportDir
	return j.markdown(ctx, files)
}

// job is one export in progress, once the run is locked and its index
// read.
type job struct {
	opts  Options
	run   *storage.Run
	root  *os.Root
	index *contract.ExportIndex
	items []report.Item
	fps   []string
	links links
	now   func() time.Time
	log   io.Writer
	res   Result
}

// save writes the index, sorted, in place of the old one.
func (j *job) save() error {
	slices.SortFunc(j.index.Entries, func(a, b contract.ExportEntry) int {
		return cmp.Or(cmp.Compare(a.FindingID, b.FindingID), cmp.Compare(a.Target, b.Target))
	})
	data, err := storage.EncodeJSON(storage.ExportIndexFile, j.index)
	if err == nil {
		err = storage.WriteAtomicIn(j.root, storage.ExportIndexFile, data)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", storage.ExportIndexFile, err)
	}
	return nil
}

// markdown writes one document per finding and saves the index once, at
// the end.
func (j *job) markdown(ctx context.Context, files []string) (Result, error) {
	opts, run, root, index, res, now, log := j.opts, j.run, j.root, j.index, j.res, j.now, j.log
	target := contract.ExportMarkdown
	// A file the index records for another finding (for example one whose
	// ID differs only in letter case) must not be overwritten.
	for i, it := range j.items {
		for _, e := range index.Entries {
			if e.FindingID != it.ID && e.File != "" && strings.EqualFold(e.File, files[i]) {
				return Result{}, fmt.Errorf("finding %q would be written to %s, which %s records for finding %q; nothing was exported", it.ID, files[i], storage.ExportIndexFile, e.FindingID)
			}
		}
	}
	changed := false
	// On interrupt or a failed read or write, stop, but still record the
	// documents written so far.
	var stopped error
	for i, it := range j.items {
		if stopped = ctx.Err(); stopped != nil {
			break
		}
		fp, rel := j.fps[i], files[i]
		doc := []byte(Document(it, j.links.info(it, run.ID, fp)))
		old, err := root.ReadFile(filepath.FromSlash(rel))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			stopped = fmt.Errorf("read %s: %w", rel, err)
			break
		}
		exists := err == nil
		action := ActionUnchanged
		entry := contract.ExportEntry{FindingID: it.ID, Fingerprint: fp, Target: target, File: rel}
		prev, hasPrev := find(index.Entries, it.ID, target)
		switch {
		case exists && bytes.Equal(old, doc):
			// Keep the recorded time: the document has not changed. With
			// no entry (the index was lost), record the document now.
			entry.ExportedAt = now().UTC()
			if hasPrev {
				entry.ExportedAt = prev.ExportedAt
			}
		case opts.DryRun:
			action = ActionWouldWrite
		default:
			if exists {
				fmt.Fprintf(log, "sift: %s differs from the generated document; overwriting it\n", rel)
			}
			if err := storage.WriteAtomicIn(root, rel, doc); err != nil {
				stopped = fmt.Errorf("write %s: %w", rel, err)
				break
			}
			action = ActionWrote
			entry.ExportedAt = now().UTC()
		}
		if stopped != nil {
			break
		}
		if !opts.DryRun && (!hasPrev || prev != entry) {
			index.Entries = upsert(index.Entries, entry)
			changed = true
		}
		res.Items = append(res.Items, Item{FindingID: it.ID, Fingerprint: fp, Title: it.Title, State: it.State, File: rel, Action: action})
	}
	if changed {
		if err := j.save(); err != nil {
			return res, errors.Join(stopped, err)
		}
	}
	return res, stopped
}

// safeID matches finding IDs that are a single, safe file name component,
// such as Sift's own CORR-001. The check stays here, not in the finding
// contract, so runs that existing code accepts still load.
var safeID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// readIndex reads the run's export index through root, or returns an
// empty one if the run has none yet.
func readIndex(run *storage.Run, root *os.Root) (*contract.ExportIndex, error) {
	// Decode into a zero value, so a field missing from the file is
	// missing, not a default.
	index := &contract.ExportIndex{}
	err := run.ReadJSONIn(root, storage.ExportIndexFile, index)
	if errors.Is(err, os.ErrNotExist) {
		return &contract.ExportIndex{Header: contract.NewHeader(contract.KindExportIndex, run.ID), Entries: []contract.ExportEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	if index.RunID != run.ID {
		return nil, fmt.Errorf("artifact %s in run %s belongs to run %s", storage.ExportIndexFile, run.ID, index.RunID)
	}
	return index, nil
}

// lockedHook, when set (by tests only), runs once Run holds the run's lock.
var lockedHook func(*storage.Run)

// acquireLock is lockRun, the platform's lock (lock_flock.go or
// lock_other.go). Tests replace it to exercise another platform's
// behaviour.
var acquireLock = lockRun

// acquireRepoLock is lockRepo, the platform's repository export lock.
// Tests replace it to show what happens without it.
var acquireRepoLock = lockRepo

// repoLockName is the name, in the runs directory, of the export lock
// file of the repository at recorded path repo: a hash of the cleaned
// path, so any path gives one safe file name and priorTickets' notion of
// "the same repository" gives the same lock.
func repoLockName(repo string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(repo)))
	return ".export-" + hex.EncodeToString(sum[:]) + ".lock"
}

// noLock is the lock for platforms that cannot lock a run (lock_other.go),
// here so its behaviour can be tested on every platform. A dry run needs
// no lock; a writing export is refused before it writes anything.
func noLock(goos string) func(context.Context, *os.Root, bool) (func(), error) {
	return func(_ context.Context, _ *os.Root, exclusive bool) (func(), error) {
		if exclusive {
			return nil, fmt.Errorf("cannot serialize export index updates on %s, so exporting is not supported here (use --dry-run to preview)", goos)
		}
		return func() {}, nil
	}
}

func find(entries []contract.ExportEntry, id string, target contract.ExportTarget) (contract.ExportEntry, bool) {
	for _, e := range entries {
		if e.FindingID == id && e.Target == target {
			return e, true
		}
	}
	return contract.ExportEntry{}, false
}

// upsert replaces the entry for e's finding and target, or appends e.
func upsert(entries []contract.ExportEntry, e contract.ExportEntry) []contract.ExportEntry {
	for i := range entries {
		if entries[i].FindingID == e.FindingID && entries[i].Target == e.Target {
			entries[i] = e
			return entries
		}
	}
	return append(entries, e)
}

// Document renders a finding as a `tkt apply` document: front matter, a #
// title line, then the issue body.
func Document(it report.Item, info report.IssueInfo) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "type: %s\n", issueType(it.State))
	fmt.Fprintf(&b, "priority: %s\n", priority(it.Severity))
	fmt.Fprintf(&b, "labels: [sift, %s]\n", info.Fingerprint)
	b.WriteString("---\n")
	fmt.Fprintf(&b, "# %s\n\n", strings.Join(strings.Fields(it.Title), " "))
	b.WriteString(report.IssueBody(it, info))
	return b.String()
}

// issueType is a confirmed defect's Bug; anything else is a Story to look
// into.
func issueType(s contract.ValidationState) string {
	if s == contract.StateConfirmed {
		return "Bug"
	}
	return "Story"
}

// priority maps an effective severity onto tkt's priority names.
func priority(s contract.Severity) string {
	switch s {
	case contract.SeverityCritical:
		return "Highest"
	case contract.SeverityHigh:
		return "High"
	case contract.SeverityMedium:
		return "Medium"
	case contract.SeverityLow:
		return "Low"
	}
	return "Lowest"
}
