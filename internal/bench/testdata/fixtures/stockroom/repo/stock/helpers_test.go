package stock

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

var start = time.Date(2024, 3, 1, 9, 0, 0, 0, time.UTC)

var errDisk = errors.New("disk full")

// memJournal keeps entries in memory and refuses them while err is set.
type memJournal struct {
	entries []Entry
	err     error
}

func (m *memJournal) Append(e Entry) error {
	if m.err != nil {
		return m.err
	}
	m.entries = append(m.entries, e)
	return nil
}

// clock is a time source tests can move.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newStore(t *testing.T) (*Store, *memJournal, *clock) {
	t.Helper()
	j, c := &memJournal{}, &clock{t: start}
	return NewStore(j, c.now, 30*time.Minute, counter()), j, c
}

// counter returns a source of IDs h1, h2 and so on. The store calls it with
// its lock held.
func counter() func() string {
	n := 0
	return func() string {
		n++
		return fmt.Sprintf("h%d", n)
	}
}

func receive(t *testing.T, s *Store, sku string, qty int) {
	t.Helper()
	if err := s.Receive(sku, qty); err != nil {
		t.Fatalf("Receive(%s, %d): %v", sku, qty, err)
	}
}

func reserve(t *testing.T, s *Store, sku string, qty int) Hold {
	t.Helper()
	h, err := s.Reserve(sku, qty)
	if err != nil {
		t.Fatalf("Reserve(%s, %d): %v", sku, qty, err)
	}
	return h
}

// state requires the free stock of sku and the operations journaled so far.
func state(t *testing.T, s *Store, j *memJournal, sku string, free int, ops ...Op) {
	t.Helper()
	if got := s.Free(sku); got != free {
		t.Fatalf("free %s = %d, want %d", sku, got, free)
	}
	if len(j.entries) != len(ops) {
		t.Fatalf("journal has %d entries, want %v", len(j.entries), ops)
	}
	for i, op := range ops {
		if j.entries[i].Op != op {
			t.Fatalf("journal entry %d is %s, want %s", i, j.entries[i].Op, op)
		}
	}
}
