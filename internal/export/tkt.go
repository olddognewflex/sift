package export

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/report"
)

// maxArg bounds a summary or issue body, each passed to tkt as one
// argument: Linux limits a single argument to 128 KiB.
const maxArg = 100 << 10

// tktTimeout bounds a tkt create or edit, which Ctrl-C does not stop;
// tktWaitDelay is how long output pipes may stay open after tkt exits or
// is killed. Variables so tests can shorten them.
var tktTimeout, tktWaitDelay = 10 * time.Minute, 5 * time.Second

// errNotStarted marks a tkt command that never ran.
var errNotStarted = errors.New("could not start")

// beforeCreate, when set (by tests only), runs after a create is marked
// pending and before tkt create starts.
var beforeCreate func()

// ResolveTarget chooses the concrete target for a configured one, for
// the repository at repoPath. markdown never calls tkt. tkt requires tkt
// to be on PATH and configured for the repository; empty (automatic)
// picks tkt when it is and markdown otherwise, with a note saying why.
func ResolveTarget(ctx context.Context, t contract.ExportTarget, repoPath string) (contract.ExportTarget, string, error) {
	switch t {
	case contract.ExportMarkdown:
		return t, "", nil
	case "", contract.ExportTkt:
		reason := probeTkt(ctx, repoPath)
		switch {
		case ctx.Err() != nil:
			return "", "", ctx.Err()
		case reason == "":
			return contract.ExportTkt, "", nil
		case t == "":
			return contract.ExportMarkdown, "sift: exporting to markdown: " + reason + " (set export.target to choose explicitly)", nil
		}
		return "", "", fmt.Errorf("export.target is tkt, but %s; nothing was exported", reason)
	}
	return "", "", fmt.Errorf("export target %q is not one of %v (empty chooses automatically)", t, t.Enum())
}

// probeTkt returns why tkt cannot be used for the repository, or "". tkt
// finds its configuration from its working directory (or TKT_CONFIG), so
// it runs in the repository.
func probeTkt(ctx context.Context, repo string) string {
	if !filepath.IsAbs(repo) {
		return fmt.Sprintf("the run's repository path %q is not absolute", repo)
	}
	if fi, err := os.Stat(repo); err != nil || !fi.IsDir() {
		return fmt.Sprintf("repository %s does not exist", repo)
	}
	if _, err := exec.LookPath("tkt"); err != nil {
		return "tkt is not on PATH"
	}
	stdout, stderr, err := runTkt(ctx, nil, repo, "cfg", "ticketing.provider")
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
		return fmt.Sprintf("tkt is not configured for %s: %s", repo, cmp.Or(line, err.Error()))
	}
	if p := strings.TrimSpace(string(stdout)); !labelProviders[p] {
		return fmt.Sprintf("tkt provider %q cannot add labels (tkt edit is not supported for it)", p)
	}
	return ""
}

// again is the sift export command that exports the same findings again;
// recovery hints add --record or --retry-pending to it. Finding IDs belong
// to one run, and --record refuses findings outside the selection.
func (j *job) again() string {
	states := make([]string, len(j.opts.States))
	for i, st := range j.opts.States {
		states[i] = string(st)
	}
	return fmt.Sprintf("sift export --run %s --state %s", j.run.ID, strings.Join(states, ","))
}

// labelProviders are the tkt providers whose adapter implements tkt edit,
// which Sift needs to add labels; tkt has no command to ask. The others
// inherit the base adapter's edit, which fails (tkt adapters/base.py), so a
// create would succeed and its labels never could. Add a provider here when
// tkt implements edit for it.
var labelProviders = map[string]bool{"markdown": true}

// runTkt runs tkt in dir and returns its stdout and stderr. With log nil
// (the read-only probe) cancelling ctx kills it. Otherwise (create, edit)
// it is left to finish, so a ticket being created is recorded: it runs in
// its own process group (tkt_unix.go), which the terminal's Ctrl-C does
// not reach, and only tktTimeout kills it.
func runTkt(ctx context.Context, log io.Writer, dir string, args ...string) ([]byte, string, error) {
	run := ctx
	if log != nil {
		var cancel context.CancelFunc
		run, cancel = context.WithTimeout(context.WithoutCancel(ctx), tktTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(run, "tkt", args...)
	cmd.Dir, cmd.WaitDelay = dir, tktWaitDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	ownProcessGroup(cmd)
	err := cmd.Start()
	if err != nil {
		err = fmt.Errorf("%w: %w", errNotStarted, err)
	} else {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err = <-done:
		case <-ctx.Done():
			if log != nil {
				risk := ""
				if args[0] == "create" {
					risk = " (may leave an unrecorded ticket)"
				}
				fmt.Fprintf(log, "sift: waiting for tkt %s to finish; press Ctrl-C again to abort%s\n", args[0], risk)
			}
			err = <-done
		}
		// Something tkt started kept its output open after it succeeded.
		if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
			err = nil
		}
	}
	if err != nil {
		if errors.Is(run.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %v", tktTimeout)
		}
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		err = fmt.Errorf("tkt %s: %w", args[0], err)
	}
	return stdout.Bytes(), stderr.String(), err
}

// createTicket creates the finding's ticket and returns its key. Values
// are always passed as --flag=value: tkt's argument parser would read a
// separate value that starts with - as another flag.
func createTicket(ctx context.Context, log io.Writer, repo string, it report.Item, summary, body string) (string, error) {
	out, _, err := runTkt(ctx, log, repo, "create", "--json", "--type="+issueType(it.State),
		"--summary="+summary, "--priority="+priority(it.Severity), "--body="+body)
	if err != nil {
		return "", err
	}
	var r struct {
		Key string `json:"key"`
	}
	if json.Unmarshal(out, &r) != nil || !contract.ValidTktKey(r.Key) {
		return "", fmt.Errorf("tkt create printed no usable ticket key (%.200q)", out)
	}
	return r.Key, nil
}

// summaryOf is a title on one line, without control characters.
func summaryOf(title string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, title)), " ")
}

// tkt exports each finding to a ticket and saves the index after every
// ticket action, so an interrupted or failed export does not forget a
// ticket (see the README for the limits). Before each create it records
// the finding as pending; a failed create leaves it pending, because tkt
// may have filed the ticket anyway. A pending create blocks every finding
// with its fingerprint, in this run or any other of the repository, that
// has no known ticket, until Options.Record names the ticket or
// Options.RetryPending creates one. A finding with a recorded ticket is
// only labelled if its labels are missing; one whose fingerprint already
// has a ticket in this run, or in another run of the repository, reuses
// that ticket.
func (j *job) tkt(ctx context.Context, repo string) (Result, error) {
	summaries, bodies := make([]string, len(j.items)), make([]string, len(j.items))
	for i, it := range j.items {
		summaries[i], bodies[i] = summaryOf(it.Title), report.IssueBody(it, j.links.info(it, j.run.ID, j.fps[i]))
		if summaries[i] == "" {
			return j.res, fmt.Errorf("finding %s's title has no printable text for a ticket summary; nothing was exported (to export the others, leave out its %s state with --state)", it.ID, it.State)
		}
		if n := max(len(summaries[i]), len(bodies[i])); n > maxArg {
			return j.res, fmt.Errorf("finding %s's issue is %d bytes, over the %d bytes tkt can be passed in one argument; nothing was exported (to export the others, leave out its %s state with --state)", it.ID, n, maxArg, it.State)
		}
		if strings.ContainsRune(summaries[i]+bodies[i], 0) {
			return j.res, fmt.Errorf("finding %s's issue contains a NUL byte, which cannot be passed to tkt; nothing was exported (to export the others, leave out its %s state with --state)", it.ID, it.State)
		}
		if e, ok := find(j.index.Entries, it.ID, contract.ExportTkt); ok && e.Key != "" && j.opts.Record[it.ID] != "" && j.opts.Record[it.ID] != e.Key {
			return j.res, fmt.Errorf("--record %s=%s: %s already has ticket %s; nothing was exported", it.ID, j.opts.Record[it.ID], it.ID, e.Key)
		}
	}
	// Run took the repository's export lock before this (writing exports
	// only), so other tkt exports of the repository cannot file tickets
	// that this read misses. Keep this read after that lock.
	prior, err := priorTickets(j.run, repo, j.log)
	if err != nil {
		return j.res, err
	}
	// Tickets and pending creates already in this run's index.
	seen, pendingFP := map[string]contract.ExportEntry{}, map[string]bool{}
	for _, e := range j.index.Entries {
		if _, dup := seen[e.Fingerprint]; !dup && e.Target == contract.ExportTkt && e.Key != "" {
			seen[e.Fingerprint] = e
		}
		pendingFP[e.Fingerprint] = pendingFP[e.Fingerprint] || e.Pending
	}
	// A key given with --record is the ticket of its fingerprint for every
	// finding here, whichever comes first. Warn when it looks wrong.
	byKey := map[string][2]string{} // key -> first finding ID and fingerprint given it
	for i, it := range j.items {
		key, ok := j.opts.Record[it.ID]
		if !ok {
			continue
		}
		fp, warn := j.fps[i], func(format string, a ...any) {
			fmt.Fprintf(j.log, "sift: warning: --record %s=%s: "+format+"\n", append([]any{it.ID, key}, a...)...)
		}
		if f, dup := byKey[key]; !dup {
			byKey[key] = [2]string{it.ID, fp}
		} else if f[1] != fp {
			fmt.Fprintf(j.log, "sift: warning: --record: %s is given for %s and %s, which have different fingerprints %s and %s\n", key, f[0], it.ID, f[1], fp)
		}
		for _, e := range j.index.Entries {
			if e.Target == contract.ExportTkt && e.Key == key && e.Fingerprint != fp && e.FindingID != it.ID {
				warn("%s is already the ticket of %s in this run, which has fingerprint %s", key, e.FindingID, e.Fingerprint)
			}
		}
		for _, pfp := range slices.Sorted(maps.Keys(prior)) {
			if p := prior[pfp]; p.key == key && pfp != fp {
				warn("%s is already the ticket of fingerprint %s in run %s", key, pfp, p.origin)
			}
		}
		if known := cmp.Or(seen[fp].Key, prior[fp].key); known != "" && known != key {
			warn("fingerprint %s already has ticket %s", fp, known)
		}
		if seen[fp].Key == "" {
			seen[fp] = contract.ExportEntry{Key: key}
			if p := prior[fp]; p.key == key {
				seen[fp] = contract.ExportEntry{Key: key, SourceRun: p.origin, Labeled: p.labeled}
			}
		}
	}
	var pending []string
	for i, it := range j.items {
		if err := ctx.Err(); err != nil {
			return j.res, err
		}
		fp := j.fps[i]
		item := Item{FindingID: it.ID, Fingerprint: fp, Title: it.Title, State: it.State}
		e, ok := find(j.index.Entries, it.ID, contract.ExportTkt)
		own := ok && e.Pending
		if ok && !own && e.Fingerprint != fp {
			fmt.Fprintf(j.log, "sift: %s's fingerprint changed from %s to %s; it no longer uses %s\n", it.ID, e.Fingerprint, fp, e.Key)
			ok = false
		}
		fresh := contract.ExportEntry{FindingID: it.ID, Fingerprint: fp, Target: contract.ExportTkt, ExportedAt: j.now().UTC()}
		action, blockedBy := ActionUnchanged, ""
		key, recording := j.opts.Record[it.ID]
		switch {
		case recording:
			if !ok || e.Key != key {
				e, action = fresh, ActionRecorded
				e.Key = key
			}
		case own && !j.opts.RetryPending:
			blockedBy = j.run.ID
		case ok && !own:
			// Its own ticket: labelled already, or labelled below.
		default:
			e, action = fresh, ActionReused
			if s, hit := seen[fp]; hit {
				e.Key, e.SourceRun, e.Labeled = s.Key, s.SourceRun, s.Labeled
			} else if p := prior[fp]; p.key != "" {
				e.Key, e.SourceRun, e.Labeled = p.key, p.origin, p.labeled
			} else if pendingFP[fp] && !j.opts.RetryPending {
				blockedBy = j.run.ID
			} else if p.pending && !j.opts.RetryPending {
				blockedBy = p.origin
			} else {
				action = ActionCreated
			}
			if e.SourceRun == j.run.ID {
				e.SourceRun = "" // this run created it, then lost its entry
			}
		}
		if blockedBy != "" {
			what := "an earlier create of its ticket"
			if !own {
				what = fmt.Sprintf("a create for its fingerprint %s in run %s", fp, blockedBy)
			}
			fmt.Fprintf(j.log, "sift: skipping %s: %s failed and may have filed a ticket; check tkt for a ticket like %q (the failed create may have used an earlier title): if it exists, run %s --record %s=<KEY>; if not, %s --retry-pending\n", it.ID, what, summaries[i], j.again(), it.ID, j.again())
			pending = append(pending, it.ID)
			item.Action = ActionPending
			j.res.Items = append(j.res.Items, item)
			continue
		}
		if j.opts.DryRun {
			if dry, ok := map[Action]Action{ActionCreated: ActionWouldCreate, ActionReused: ActionWouldReuse, ActionRecorded: ActionWouldRecord}[action]; ok {
				action = dry
			} else if !e.Labeled {
				action = ActionWouldLabel
			}
			seen[fp] = e
			item.Key, item.Action = e.Key, action
			j.res.Items = append(j.res.Items, item)
			continue
		}
		done := len(j.res.Items)
		switch action {
		case ActionCreated:
			if e.Key, err = j.create(ctx, repo, it, summaries[i], bodies[i], e); err != nil {
				if errors.Is(err, context.Canceled) {
					return j.res, err
				}
				return j.res, fmt.Errorf("%w; exported %d before failing", err, done)
			}
		case ActionReused, ActionRecorded:
			if err := j.record(e); err != nil {
				return j.res, fmt.Errorf("record ticket %s for %s: %w; exported %d before failing; rerun to continue", e.Key, it.ID, err, done)
			}
		}
		item.Key, item.Action = e.Key, action
		if !e.Labeled {
			// Interrupted (perhaps during a create): keep what was done,
			// and leave the labels for the next export.
			if err := ctx.Err(); err != nil {
				if action != ActionUnchanged {
					j.res.Items = append(j.res.Items, item)
				}
				return j.res, err
			}
			if _, _, err := runTkt(ctx, j.log, repo, "edit", e.Key, "--json", "--add-label=sift", "--add-label="+fp); err != nil {
				what := "is recorded"
				if action == ActionCreated {
					what = "was created and recorded"
				}
				return j.res, fmt.Errorf("label ticket for %s: %w; ticket %s %s, and a rerun adds its labels; exported %d before failing", it.ID, err, e.Key, what, done)
			}
			e.Labeled = true
			if err := j.record(e); err != nil {
				return j.res, fmt.Errorf("record labels of ticket %s for %s: %w; exported %d before failing; rerun to continue", e.Key, it.ID, err, done)
			}
			if item.Action == ActionUnchanged {
				item.Action = ActionLabeled
			}
		}
		seen[fp] = e
		j.res.Items = append(j.res.Items, item)
	}
	if len(pending) > 0 {
		return j.res, fmt.Errorf("skipped %d finding(s) with a pending create (%s): check tkt for their tickets, then run %s with --record ID=KEY for each that exists, or --retry-pending to create them", len(pending), strings.Join(pending, ", "), j.again())
	}
	return j.res, nil
}

// create marks the finding pending, creates its ticket and records it
// (e with the key). If the create may have filed a ticket but no key was
// recorded, the finding stays pending; if tkt never ran, or ctx was
// cancelled before it started, the previous entry is put back.
func (j *job) create(ctx context.Context, repo string, it report.Item, summary, body string, e contract.ExportEntry) (string, error) {
	prev, hadPrev := find(j.index.Entries, it.ID, contract.ExportTkt)
	restore := func(err error) error {
		if hadPrev {
			j.index.Entries = upsert(j.index.Entries, prev)
		} else {
			j.index.Entries = slices.DeleteFunc(j.index.Entries, func(x contract.ExportEntry) bool { return x.FindingID == it.ID && x.Target == contract.ExportTkt })
		}
		if serr := j.save(); serr != nil {
			return errors.Join(err, fmt.Errorf("could not clear %s's pending mark: %w; tkt create never ran for it, so `%s --retry-pending` is safe", it.ID, serr, j.again()))
		}
		return err
	}
	marker := e
	marker.Pending = true
	if err := j.record(marker); err != nil {
		return "", fmt.Errorf("record pending create for %s: %w; no ticket was created for it", it.ID, err)
	}
	if beforeCreate != nil {
		beforeCreate()
	}
	if err := ctx.Err(); err != nil {
		return "", restore(err)
	}
	key, err := createTicket(ctx, j.log, repo, it, summary, body)
	switch {
	case errors.Is(err, errNotStarted):
		return "", restore(fmt.Errorf("create ticket for %s: %w; no ticket was created", it.ID, err))
	case err != nil:
		return "", fmt.Errorf("create ticket for %s: %w; a ticket may have been created: check tkt (summary %q): if it was, run `%s --record %s=<KEY>`, otherwise `%s --retry-pending`", it.ID, err, summary, j.again(), it.ID, j.again())
	}
	e.Key = key
	if err := j.record(e); err != nil {
		return "", fmt.Errorf("tkt created ticket %s for %s, but it could not be recorded: %w; %s stays pending: once the index can be saved, run `%s --record %s=%s`", key, it.ID, err, it.ID, j.again(), it.ID, key)
	}
	return key, nil
}

// record puts e in the index and saves it.
func (j *job) record(e contract.ExportEntry) error {
	j.index.Entries = upsert(j.index.Entries, e)
	return j.save()
}
