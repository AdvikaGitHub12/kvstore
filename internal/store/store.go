// Package store holds the key-value data in memory, backed by a write-ahead
// log and periodic snapshots so the data survives restarts.
package store

import (
	"errors"
	"log"
	"path/filepath"
	"sync"

	"github.com/AdvikaGitHub12/kvstore/internal/snapshot"
	"github.com/AdvikaGitHub12/kvstore/internal/wal"
)

// ErrNotFound is returned when a key does not exist.
var ErrNotFound = errors.New("key not found")

// DefaultSnapshotEvery is how many log records to collect before taking a snapshot.
const DefaultSnapshotEvery = 1000

// Store is a thread-safe key-value store.
type Store struct {
	mu   sync.RWMutex
	data map[string]string

	wal       *wal.WAL // nil = in-memory only (used in tests)
	snapPath  string
	snapEvery int // 0 = never snapshot automatically
	sinceSnap int // log records written since the last snapshot
}

// New creates an empty, in-memory-only store.
func New() *Store {
	return &Store{data: make(map[string]string)}
}

// Open creates a store backed by the write-ahead log at walPath.
// A snapshot is kept next to it as snapshot.json.
//
// Startup = load the snapshot, then replay the log records written after it.
func Open(walPath string) (*Store, error) {
	snapPath := filepath.Join(filepath.Dir(walPath), "snapshot.json")

	data, err := snapshot.Load(snapPath)
	if err != nil {
		return nil, err
	}

	w, err := wal.Open(walPath)
	if err != nil {
		return nil, err
	}

	s := &Store{data: data, wal: w, snapPath: snapPath, snapEvery: DefaultSnapshotEvery}
	err = w.Replay(func(r wal.Record) {
		switch r.Op {
		case wal.OpPut:
			s.data[r.Key] = r.Value
		case wal.OpDelete:
			delete(s.data, r.Key)
		}
		s.sinceSnap++
	})
	if err != nil {
		w.Close()
		return nil, err
	}
	return s, nil
}

// SetSnapshotEvery changes how many log records trigger a snapshot (0 = never).
func (s *Store) SetSnapshotEvery(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapEvery = n
}

// Get returns the value for key, or ErrNotFound.
func (s *Store) Get(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	v, ok := s.data[key]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

// Put sets key to value. The change is written to the log first.
func (s *Store) Put(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.wal != nil {
		if err := s.wal.Append(wal.Record{Op: wal.OpPut, Key: key, Value: value}); err != nil {
			return err
		}
	}
	s.data[key] = value
	s.maybeSnapshot()
	return nil
}

// Delete removes key. The change is written to the log first.
func (s *Store) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.wal != nil {
		if err := s.wal.Append(wal.Record{Op: wal.OpDelete, Key: key}); err != nil {
			return err
		}
	}
	delete(s.data, key)
	s.maybeSnapshot()
	return nil
}

// Len returns the number of keys stored.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return len(s.data)
}

// Dump returns a copy of all data (used for Raft snapshots).
func (s *Store) Dump() map[string]string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make(map[string]string, len(s.data))
	for k, v := range s.data {
		out[k] = v
	}
	return out
}

// Replace swaps in a whole new data set (used when Raft restores a snapshot).
func (s *Store) Replace(data map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data = data
}

// Snapshot saves all data to the snapshot file and empties the log.
func (s *Store) Snapshot() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

// Close takes a final snapshot (so the next startup is fast) and closes the log.
func (s *Store) Close() error {
	if s.wal == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.snapshotLocked(); err != nil {
		log.Printf("final snapshot failed (data is still safe in the log): %v", err)
	}
	return s.wal.Close()
}

// maybeSnapshot takes a snapshot once enough log records have built up.
// The caller must hold s.mu.
//
// We also wait until the log is at least as long as the data itself, so that
// rewriting a big snapshot is never done more often than it is worth.
func (s *Store) maybeSnapshot() {
	if s.wal == nil || s.snapEvery <= 0 {
		return
	}
	s.sinceSnap++
	if s.sinceSnap < s.snapEvery || s.sinceSnap < len(s.data) {
		return
	}
	if err := s.snapshotLocked(); err != nil {
		// Not fatal: the write is already safe in the log. Try again next time.
		log.Printf("snapshot failed (data is still safe in the log): %v", err)
	}
}

// snapshotLocked does the actual work. The caller must hold s.mu.
//
// Order matters: save the snapshot FIRST, then empty the log. If we crash in
// between, the next startup loads the new snapshot and replays the old log on
// top of it, which gives the same result, because replaying a put or delete
// that is already applied changes nothing.
func (s *Store) snapshotLocked() error {
	if s.wal == nil {
		return nil
	}
	if err := snapshot.Save(s.snapPath, s.data); err != nil {
		return err
	}
	if err := s.wal.Reset(); err != nil {
		return err
	}
	s.sinceSnap = 0
	return nil
}
