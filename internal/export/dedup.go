package export

import (
	"cmp"
	"fmt"
	"io"
	"path/filepath"

	"github.com/olddognewflex/sift/internal/contract"
	"github.com/olddognewflex/sift/internal/storage"
)

// priorTicket is a ticket another run exported a fingerprint to, or,
// with pending set, a create in that run that failed and may have filed
// one.
type priorTicket struct {
	key     string
	origin  string // the run that created the ticket, or whose create is pending
	labeled bool
	pending bool
}

// priorTickets maps fingerprints to the tickets that other audit runs of
// the same repository (the same recorded path) in run's runs directory
// exported them to; the earliest run wins, and a ticket beats a pending
// create. tkt cannot search by label, so
// this is how a new run avoids filing a finding again. It is best effort:
// runs that cannot be read are skipped. Other runs' locks are not taken,
// but writing tkt exports call it while holding the repository's export
// lock (lockRepo), so no other tkt export of the repository from this
// runs directory changes its index meanwhile. Dry runs do not take that
// lock.
func priorTickets(run *storage.Run, repo string, log io.Writer) (map[string]priorTicket, error) {
	store := storage.Store{Root: filepath.Dir(run.Dir)}
	ids, err := store.List()
	if err != nil {
		return nil, err
	}
	out := map[string]priorTicket{}
	for _, id := range ids {
		other := &storage.Run{ID: id, Dir: filepath.Join(store.Root, id)}
		if id == run.ID {
			continue
		}
		m, err := other.Manifest()
		if err != nil || m.Verifies != nil || filepath.Clean(m.Repository.Path) != filepath.Clean(repo) {
			continue
		}
		index, err := otherIndex(other)
		if err != nil {
			fmt.Fprintf(log, "sift: ignoring run %s's export index when looking for existing tickets: %v\n", id, err)
			continue
		}
		for _, e := range index.Entries {
			old, ok := out[e.Fingerprint]
			switch {
			case e.Target != contract.ExportTkt:
			case e.Key != "" && (!ok || old.pending):
				out[e.Fingerprint] = priorTicket{key: e.Key, origin: cmp.Or(e.SourceRun, id), labeled: e.Labeled}
			case e.Pending && !ok:
				out[e.Fingerprint] = priorTicket{origin: id, pending: true}
			}
		}
	}
	return out, nil
}

// otherIndex reads another run's export index through that run's own
// root, so a symbolic link out of it is refused. A missing index is empty.
func otherIndex(run *storage.Run) (*contract.ExportIndex, error) {
	root, err := run.OpenRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readIndex(run, root)
}
