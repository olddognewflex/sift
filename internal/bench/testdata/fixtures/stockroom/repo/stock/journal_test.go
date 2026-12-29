package stock

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestFileJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stock.log")
	// Opened twice, to check a restart keeps the earlier lines.
	for _, e := range []Entry{
		{At: start, Op: OpReceive, SKU: "A-100", Qty: 10},
		{At: start, Op: OpReserve, SKU: "A-100", Qty: 4, Hold: "h1"},
	} {
		j, err := OpenJournal(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Append(e); err != nil {
			t.Fatal(err)
		}
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
		if err := j.Append(e); err == nil {
			t.Error("Append on a closed journal succeeded")
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-100","qty":10}
{"at":"2024-03-01T09:00:00Z","op":"reserve","sku":"A-100","qty":4,"hold":"h1"}
`
	if string(got) != want {
		t.Errorf("journal:\n%swant:\n%s", got, want)
	}
}

// fullDisk writes only the first room bytes of a line while full is set.
type fullDisk struct {
	io.WriteCloser
	full bool
	room int
}

func (d *fullDisk) Write(p []byte) (int, error) {
	if !d.full {
		return d.WriteCloser.Write(p)
	}
	n, err := d.WriteCloser.Write(p[:d.room])
	return n, errors.Join(errDisk, err)
}

func TestFileJournalTornLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stock.log")
	// A crash cut the last line short.
	if err := os.WriteFile(path, []byte(`{"at":"2024`), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	disk := &fullDisk{WriteCloser: j.f}
	j.f = disk
	for _, step := range []struct {
		sku  string
		full bool
		room int
	}{
		{sku: "A-1"},
		{sku: "A-2", full: true, room: 5},
		{sku: "A-3", full: true}, // nothing written: the line is still torn
		{sku: "A-4"},
		{sku: "A-5", full: true}, // nothing written: the last line is whole
		{sku: "A-6"},
		{sku: "A-7", full: true, room: 64}, // all but the newline
		{sku: "A-8"},
	} {
		disk.full, disk.room = step.full, step.room
		err := j.Append(Entry{At: start, Op: OpReceive, SKU: step.sku, Qty: 1})
		if step.full != errors.Is(err, errDisk) || !step.full && err != nil {
			t.Errorf("Append %s with full = %v: %v", step.sku, step.full, err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"at":"2024 cut
{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-1","qty":1}
{"at" cut
{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-4","qty":1}
{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-6","qty":1}
{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-7","qty":1} cut
{"at":"2024-03-01T09:00:00Z","op":"receive","sku":"A-8","qty":1}
`
	if string(got) != want {
		t.Errorf("journal:\n%swant:\n%s", got, want)
	}
}

func TestOpenJournalError(t *testing.T) {
	if _, err := OpenJournal(filepath.Join(t.TempDir(), "missing", "stock.log")); err == nil {
		t.Error("opened a journal in a directory that does not exist")
	}
}
