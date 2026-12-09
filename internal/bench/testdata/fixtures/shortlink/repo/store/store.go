// Package store keeps short links in memory.
package store

import (
	"errors"
	"sync"
)

// ErrNotFound is returned by Lookup for a code that was never saved.
var ErrNotFound = errors.New("store: code not found")

// ErrExists is returned by Save for a code that is already taken.
var ErrExists = errors.New("store: code already exists")

// Store maps codes to target URLs. It is safe for concurrent use.
type Store struct {
	mu    sync.RWMutex
	links map[string]string
}

// New returns an empty store.
func New() *Store {
	return &Store{links: map[string]string{}}
}

// Save records target under code, or fails with ErrExists if the code is
// taken. A saved link is never replaced.
func (s *Store) Save(code, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.links[code]; ok {
		return ErrExists
	}
	s.links[code] = target
	return nil
}

// Lookup returns the target saved under code.
func (s *Store) Lookup(code string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	target, ok := s.links[code]
	if !ok {
		return "", ErrNotFound
	}
	return target, nil
}
