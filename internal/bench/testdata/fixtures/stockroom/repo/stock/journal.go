package stock

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"
)

// Op names a change to the stock.
type Op string

const (
	OpReceive Op = "receive"
	OpReserve Op = "reserve"
	OpShip    Op = "ship"
	OpCancel  Op = "cancel"
	OpExpire  Op = "expire"
)

// Entry is one journal line.
type Entry struct {
	At   time.Time `json:"at"`
	Op   Op        `json:"op"`
	SKU  string    `json:"sku"`
	Qty  int       `json:"qty"`
	Hold string    `json:"hold,omitempty"`
}

// Journal records changes. The store calls Append with its lock held, so
// calls never overlap.
type Journal interface {
	Append(Entry) error
}

// FileJournal appends entries to a file, one JSON object per line. A crash
// or a full disk can cut a line short. That line stays in the file, ended
// with cutMark, and the next entry starts on a line of its own.
type FileJournal struct {
	f    io.WriteCloser
	torn bool // the file does not end with a newline
}

// cutMark ends a line that was cut short. It keeps the line from being valid
// JSON even when only its newline was missing: that change was never made.
const cutMark = " cut\n"

// OpenJournal opens the journal at path, creating it if needed.
func OpenJournal(path string) (*FileJournal, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	torn, err := endsTorn(f)
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("open journal: %w", err)
	}
	return &FileJournal{f: f, torn: torn}, nil
}

// endsTorn reports whether f has content that does not end with a newline.
func endsTorn(f *os.File) (bool, error) {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false, err
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, info.Size()-1); err != nil {
		return false, err
	}
	return last[0] != '\n', nil
}

// Append writes e as one line.
func (j *FileJournal) Append(e Entry) error {
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if j.torn {
		line = append([]byte(cutMark), line...)
	}
	n, err := j.f.Write(line)
	if n > 0 {
		j.torn = line[n-1] != '\n'
	}
	return err
}

// Close closes the file.
func (j *FileJournal) Close() error { return j.f.Close() }
