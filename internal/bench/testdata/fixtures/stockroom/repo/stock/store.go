// Package stock keeps the free stock of a warehouse and the holds on it.
package stock

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// maxQty bounds one receipt or hold.
const maxQty = 1_000_000

var (
	ErrSKU          = errors.New("invalid SKU")
	ErrQuantity     = errors.New("quantity out of range")
	ErrInsufficient = errors.New("not enough free stock")
	ErrUnknownHold  = errors.New("no such hold")
)

// Hold is stock set aside for an order.
type Hold struct {
	ID        string    `json:"id"`
	SKU       string    `json:"sku"`
	Qty       int       `json:"qty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Level is the free stock of one SKU.
type Level struct {
	SKU  string
	Free int
}

// Store is safe for concurrent use.
type Store struct {
	journal Journal
	now     func() time.Time
	ttl     time.Duration
	newID   func() string

	mu    sync.Mutex
	free  map[string]int
	holds map[string]Hold
}

// NewID returns a random hold ID. Holds from before a restart are still in
// the journal and on paperwork, so an ID must never come up again.
func NewID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "h" + hex.EncodeToString(b)
}

// NewStore returns an empty store whose holds last for ttl and are named by
// newID, which must not repeat itself.
func NewStore(j Journal, now func() time.Time, ttl time.Duration, newID func() string) *Store {
	return &Store{journal: j, now: now, ttl: ttl, newID: newID, free: map[string]int{}, holds: map[string]Hold{}}
}

// Receive adds qty units of sku to the free stock.
func (s *Store) Receive(sku string, qty int) error {
	if err := check(sku, qty); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.journal.Append(Entry{At: s.now(), Op: OpReceive, SKU: sku, Qty: qty}); err != nil {
		return fmt.Errorf("receive %s: %w", sku, err)
	}
	s.free[sku] += qty
	return nil
}

// Reserve sets qty units of sku aside.
func (s *Store) Reserve(sku string, qty int) (Hold, error) {
	if err := check(sku, qty); err != nil {
		return Hold{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.free[sku] < qty {
		return Hold{}, ErrInsufficient
	}
	now := s.now()
	h := Hold{ID: s.newID(), SKU: sku, Qty: qty, ExpiresAt: now.Add(s.ttl)}
	s.free[sku] -= qty
	s.holds[h.ID] = h
	if err := s.journal.Append(Entry{At: now, Op: OpReserve, SKU: sku, Qty: qty, Hold: h.ID}); err != nil {
		delete(s.holds, h.ID)
		s.free[sku] += qty
		return Hold{}, fmt.Errorf("reserve %s: %w", sku, err)
	}
	return h, nil
}

// Free returns the free stock of sku, 0 for one never received.
func (s *Store) Free(sku string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.free[sku]
}

// Ship ends a hold whose stock has left the building. The stock was taken
// from the free count when it was reserved, so the count does not change.
func (s *Store) Ship(id string) (Hold, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.holds[id]
	if !ok {
		return Hold{}, ErrUnknownHold
	}
	if err := s.journal.Append(Entry{At: s.now(), Op: OpShip, SKU: h.SKU, Qty: h.Qty, Hold: id}); err != nil {
		return Hold{}, fmt.Errorf("ship %s: %w", id, err)
	}
	delete(s.holds, id)
	return h, nil
}

// Cancel ends a hold and frees its stock.
func (s *Store) Cancel(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	h, ok := s.holds[id]
	if !ok {
		return ErrUnknownHold
	}
	return s.giveBack(h, OpCancel)
}

// Expire frees the stock of every hold past its expiry and returns how
// many there were.
func (s *Store) Expire() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now, n := s.now(), 0
	for _, h := range s.holds {
		if now.Before(h.ExpiresAt) {
			continue
		}
		if err := s.giveBack(h, OpExpire); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// Levels returns the free stock of every SKU received, sorted by SKU.
func (s *Store) Levels() []Level {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Level, 0, len(s.free))
	for sku, n := range s.free {
		out = append(out, Level{SKU: sku, Free: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SKU < out[j].SKU })
	return out
}

// giveBack returns a hold's stock to the free count. s.mu must be held.
func (s *Store) giveBack(h Hold, op Op) error {
	if err := s.journal.Append(Entry{At: s.now(), Op: op, SKU: h.SKU, Qty: h.Qty, Hold: h.ID}); err != nil {
		return fmt.Errorf("%s %s: %w", op, h.ID, err)
	}
	delete(s.holds, h.ID)
	s.free[h.SKU] += h.Qty
	return nil
}

func check(sku string, qty int) error {
	if !validSKU(sku) {
		return ErrSKU
	}
	if qty < 1 || qty > maxQty {
		return ErrQuantity
	}
	return nil
}

// validSKU accepts 1 to 16 upper-case letters, digits and inner hyphens.
func validSKU(sku string) bool {
	if len(sku) == 0 || len(sku) > 16 {
		return false
	}
	for i, c := range sku {
		switch {
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-' && i > 0 && i < len(sku)-1:
		default:
			return false
		}
	}
	return true
}
