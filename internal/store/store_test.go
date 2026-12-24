package store

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/AdvikaGitHub12/kvstore/internal/snapshot"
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
	s.Delete("k") // deleting again must not panic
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

// TestDataSurvivesRestart writes data, closes the store ("crash"),
// reopens it from the same log file and checks the data is back.
func TestDataSurvivesRestart(t *testing.T) {
	path := t.TempDir() + "/wal.log"

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Put("city", "pune")
	s.Put("role", "sde")
	s.Delete("role")
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	if got, err := s2.Get("city"); err != nil || got != "pune" {
		t.Fatalf("after restart got %q, %v; want pune", got, err)
	}
	if _, err := s2.Get("role"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted key came back after restart")
	}
}

func BenchmarkPutWithWAL(b *testing.B) {
	s, err := Open(b.TempDir() + "/wal.log")
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.Put(strconv.Itoa(i), "value")
	}
}

// TestSnapshotCompactsLog checks that a snapshot empties the log and that
// snapshot + remaining log rebuild everything after a restart.
func TestSnapshotCompactsLog(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "wal.log")

	s, err := Open(walPath)
	if err != nil {
		t.Fatal(err)
	}
	s.SetSnapshotEvery(3)
	for i := 1; i <= 5; i++ {
		s.Put("k"+strconv.Itoa(i), "v")
	}
	// 3 writes -> snapshot -> log emptied, then 2 more writes.
	if n := countLines(t, walPath); n != 2 {
		t.Fatalf("log has %d records, want 2 (the rest should be in the snapshot)", n)
	}
	s.wal.Close() // "crash": skip the final snapshot that Close would take

	s2, err := Open(walPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if s2.Len() != 5 {
		t.Fatalf("after restart got %d keys, want 5", s2.Len())
	}
}

// TestCrashBetweenSnapshotAndLogReset: the snapshot was saved but the log was
// not emptied yet. Replaying the old log on top of the snapshot must give the
// same data.
func TestCrashBetweenSnapshotAndLogReset(t *testing.T) {
	dir := t.TempDir()
	walPath := filepath.Join(dir, "wal.log")

	s, _ := Open(walPath)
	s.SetSnapshotEvery(0)
	s.Put("a", "1")
	s.Put("b", "2")
	s.Delete("a")
	snapshot.Save(filepath.Join(dir, "snapshot.json"), s.data) // snapshot saved...
	s.wal.Close()                                              // ...crash before the log reset

	s2, err := Open(walPath)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if v, _ := s2.Get("b"); v != "2" {
		t.Fatalf("b = %q, want 2", v)
	}
	if _, err := s2.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Fatal("deleted key a came back")
	}
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}
