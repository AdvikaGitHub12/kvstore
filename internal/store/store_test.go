package store

import (
	"errors"
	"strconv"
	"sync"
	"testing"
)

func TestPutGet(t *testing.T) {
	s := New()
	s.Put("city", "pune")

	got, err := s.Get("city")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "pune" {
		t.Fatalf("got %q, want %q", got, "pune")
	}
}

func TestGetMissing(t *testing.T) {
	s := New()
	_, err := s.Get("nope")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
}

func TestOverwrite(t *testing.T) {
	s := New()
	s.Put("k", "v1")
	s.Put("k", "v2")
	if got, _ := s.Get("k"); got != "v2" {
		t.Fatalf("got %q, want v2", got)
	}
}

func TestDelete(t *testing.T) {
	s := New()
	s.Put("k", "v")
	s.Delete("k")
	if _, err := s.Get("k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("key still present after delete")
	}
	s.Delete("k") // deleting again must not crash
}

// TestConcurrentAccess starts 100 goroutines writing and reading at once.
// Run with `go test -race` to prove there are no data races.
func TestConcurrentAccess(t *testing.T) {
	s := New()
	var wg sync.WaitGroup

	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			k := strconv.Itoa(i)
			s.Put(k, k)
			_, _ = s.Get(k)
		}(i)
	}

	wg.Wait()
	if s.Len() != 100 {
		t.Fatalf("got %d keys, want 100", s.Len())
	}
}

func BenchmarkPut(b *testing.B) {
	s := New()
	for i := 0; i < b.N; i++ {
		s.Put(strconv.Itoa(i), "value")
	}
}

func BenchmarkGet(b *testing.B) {
	s := New()
	s.Put("k", "v")
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = s.Get("k")
	}
}
