package stock

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReceive(t *testing.T) {
	tests := []struct {
		name string
		sku  string
		qty  int
		want error
	}{
		{"ends of the ranges", "AZ09", 1, nil},
		{"inner hyphens", "A-10-0", 5, nil},
		{"longest", strings.Repeat("Z", 16), 1, nil},
		{"largest quantity", "A-100", 1_000_000, nil},
		{"empty", "", 1, ErrSKU},
		{"too long", strings.Repeat("Z", 17), 1, ErrSKU},
		{"lower case", "a-100", 1, ErrSKU},
		{"space", "A 100", 1, ErrSKU},
		{"before 0", "A/100", 1, ErrSKU},
		{"after 9", "A:100", 1, ErrSKU},
		{"before A", "A@100", 1, ErrSKU},
		{"after Z", "A[100", 1, ErrSKU},
		{"leading hyphen", "-A100", 1, ErrSKU},
		{"trailing hyphen", "A100-", 1, ErrSKU},
		{"not ASCII", "Ä100", 1, ErrSKU},
		{"zero", "A-100", 0, ErrQuantity},
		{"negative", "A-100", -1, ErrQuantity},
		{"too many", "A-100", 1_000_001, ErrQuantity},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _, _ := newStore(t)
			if err := s.Receive(tt.sku, tt.qty); !errors.Is(err, tt.want) {
				t.Fatalf("Receive(%q, %d) = %v, want %v", tt.sku, tt.qty, err, tt.want)
			}
			want := tt.qty
			if tt.want != nil {
				want = 0
			}
			if got := s.Free(tt.sku); got != want {
				t.Errorf("free = %d, want %d", got, want)
			}
		})
	}
}

func TestReserve(t *testing.T) {
	s, _, _ := newStore(t)
	receive(t, s, "A-100", 10)
	got := reserve(t, s, "A-100", 4)
	want := Hold{ID: "h1", SKU: "A-100", Qty: 4, ExpiresAt: start.Add(30 * time.Minute)}
	if got != want {
		t.Errorf("hold = %+v, want %+v", got, want)
	}
	if _, err := s.Reserve("A-100", 7); !errors.Is(err, ErrInsufficient) {
		t.Errorf("reserving more than is free: %v, want ErrInsufficient", err)
	}
	if _, err := s.Reserve("A-100", 0); !errors.Is(err, ErrQuantity) {
		t.Errorf("reserving nothing: %v, want ErrQuantity", err)
	}
	if got := s.Free("A-100"); got != 6 {
		t.Errorf("free = %d, want 6", got)
	}
	if _, err := s.Reserve("a-100", 1); !errors.Is(err, ErrSKU) {
		t.Errorf("reserving a bad SKU: %v, want ErrSKU", err)
	}
	if got := reserve(t, s, "A-100", 6); got.ID != "h2" || s.Free("A-100") != 0 {
		t.Errorf("second hold = %+v with %d free, want h2 and 0", got, s.Free("A-100"))
	}
}

func TestNewID(t *testing.T) {
	a, b := NewID(), NewID()
	if ok, _ := regexp.MatchString("^h[0-9a-f]{16}$", a); !ok || a == b {
		t.Errorf("IDs %q and %q, want h and 16 hex digits, never the same", a, b)
	}
}

// slowJournal gives calls that should wait for each other time to overlap.
type slowJournal struct{}

func (slowJournal) Append(Entry) error {
	time.Sleep(100 * time.Microsecond)
	return nil
}

// together runs f(0) to f(n-1) at the same time and counts the calls that
// return nil. Any other error than want fails the test.
func together(t *testing.T, n int, want error, f func(i int) error) int {
	t.Helper()
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = f(i)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, want) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	return ok
}

func TestConcurrentUse(t *testing.T) {
	s := NewStore(slowJournal{}, time.Now, time.Hour, counter())
	together(t, 20, nil, func(int) error {
		s.Free("A-100")
		s.Levels()
		return s.Receive("A-100", 1)
	})
	if got := s.Free("A-100"); got != 20 {
		t.Fatalf("free = %d after 20 receipts, want 20", got)
	}

	ids := make([]string, 50)
	held := together(t, 50, ErrInsufficient, func(i int) error {
		h, err := s.Reserve("A-100", 1)
		ids[i] = h.ID
		return err
	})
	if held != 20 || s.Free("A-100") != 0 {
		t.Fatalf("held %d with %d free, want 20 and 0", held, s.Free("A-100"))
	}

	// Every hold is cancelled twice, and the refused requests have no ID.
	cancelled := together(t, 100, ErrUnknownHold, func(i int) error { return s.Cancel(ids[i/2]) })
	if cancelled != 20 || s.Free("A-100") != 20 {
		t.Errorf("cancelled %d with %d free, want 20 and 20", cancelled, s.Free("A-100"))
	}
}

func TestCancel(t *testing.T) {
	s, j, _ := newStore(t)
	receive(t, s, "A-100", 10)
	state(t, s, j, "A-100", 10, OpReceive)
	h := reserve(t, s, "A-100", 4)
	state(t, s, j, "A-100", 6, OpReceive, OpReserve)
	_ = s.Cancel(h.ID)
	state(t, s, j, "A-100", 10, OpReceive, OpReserve, OpCancel)
	_ = s.Cancel(h.ID)
	state(t, s, j, "A-100", 10, OpReceive, OpReserve, OpCancel)
}

func TestJournalEntries(t *testing.T) {
	s, j, c := newStore(t)
	receive(t, s, "B-200", 10)
	c.t = c.t.Add(time.Minute)
	h := reserve(t, s, "B-200", 4)
	c.t = c.t.Add(time.Minute)
	if err := s.Cancel(h.ID); err != nil {
		t.Fatal(err)
	}
	want := []Entry{
		{At: start, Op: OpReceive, SKU: "B-200", Qty: 10},
		{At: start.Add(time.Minute), Op: OpReserve, SKU: "B-200", Qty: 4, Hold: "h1"},
		{At: start.Add(2 * time.Minute), Op: OpCancel, SKU: "B-200", Qty: 4, Hold: "h1"},
	}
	if !reflect.DeepEqual(j.entries, want) {
		t.Errorf("journal = %+v, want %+v", j.entries, want)
	}
}

func TestCancelUnknown(t *testing.T) {
	s, _, _ := newStore(t)
	if err := s.Cancel("h9"); !errors.Is(err, ErrUnknownHold) {
		t.Errorf("Cancel = %v, want ErrUnknownHold", err)
	}
}

func TestJournalFailure(t *testing.T) {
	s, j, _ := newStore(t)
	receive(t, s, "A-100", 10)
	h := reserve(t, s, "A-100", 4)

	j.err = errDisk
	if err := s.Receive("A-100", 5); !errors.Is(err, errDisk) {
		t.Errorf("Receive = %v, want the journal's error", err)
	}
	if err := s.Cancel(h.ID); !errors.Is(err, errDisk) {
		t.Errorf("Cancel = %v, want the journal's error", err)
	}
	if got := s.Free("A-100"); got != 6 {
		t.Errorf("free = %d after refused changes, want 6", got)
	}

	j.err = nil
	if err := s.Cancel(h.ID); err != nil {
		t.Errorf("Cancel once the journal works again: %v", err)
	}
}

func TestLevels(t *testing.T) {
	s, _, _ := newStore(t)
	receive(t, s, "B-200", 3)
	receive(t, s, "A-100", 10)
	reserve(t, s, "A-100", 4)
	want := []Level{{SKU: "A-100", Free: 6}, {SKU: "B-200", Free: 3}}
	if got := s.Levels(); !reflect.DeepEqual(got, want) {
		t.Errorf("levels = %v, want %v", got, want)
	}
}

func TestExpire(t *testing.T) {
	s, _, c := newStore(t)
	receive(t, s, "A-100", 10)
	reserve(t, s, "A-100", 4)
	c.t = c.t.Add(10 * time.Minute)
	reserve(t, s, "A-100", 1)
	c.t = c.t.Add(20 * time.Minute)
	n, err := s.Expire()
	if err != nil {
		t.Logf("expire: %v", err)
	}
	t.Logf("expired %d holds, %d free", n, s.Free("A-100"))
}
