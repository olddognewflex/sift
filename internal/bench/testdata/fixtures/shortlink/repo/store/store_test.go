package store

import (
	"errors"
	"testing"
)

func TestSaveAndLookup(t *testing.T) {
	s := New()
	if err := s.Save("abc1234", "https://example.com/a"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Lookup("abc1234")
	if err != nil || got != "https://example.com/a" {
		t.Fatalf("Lookup = %q, %v", got, err)
	}
}

func TestSaveKeepsExistingLink(t *testing.T) {
	s := New()
	if err := s.Save("abc1234", "https://example.com/a"); err != nil {
		t.Fatal(err)
	}
	if err := s.Save("abc1234", "https://example.com/b"); !errors.Is(err, ErrExists) {
		t.Fatalf("second Save = %v, want ErrExists", err)
	}
	if got, _ := s.Lookup("abc1234"); got != "https://example.com/a" {
		t.Fatalf("Lookup = %q, want the first target", got)
	}
}

func TestLookupUnknown(t *testing.T) {
	if _, err := New().Lookup("zzzzzzz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Lookup = %v, want ErrNotFound", err)
	}
}
