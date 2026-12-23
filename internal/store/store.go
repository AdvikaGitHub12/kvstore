// Package store holds the key-value data in memory, optionally backed by a
// write-ahead log so the data survives restarts.
package store

import (
	"errors"
	"sync"

	"github.com/AdvikaGitHub12/kvstore/internal/wal"
)

// ErrNotFound is returned when a key does not exist.
var ErrNotFound = errors.New("key not found")

// Store is a thread-safe key-value store.
type Store struct {
	mu   sync.RWMutex
	data map[string]string
	wal  *wal.WAL // nil = in-memory only (used in tests)
}

// New creates an empty, in-memory-only store.
func New() *Store {
	return &Store{data: make(map[string]string)}
}

// Open creates a store backed by the write-ahead log at path.
// Existing records in the log are replayed to rebuild the data.
func Open(path string) (*Store, error) {
	w, err := wal.Open(path)
	if err != nil {
		return nil, err
	}
	s := New()
	err = w.Replay(func(r wal.Record) {
		switch r.Op {
		case wal.OpPut:
			s.data[r.Key] = r.Value
		case wal.OpDelete:
			delete(s.data, r.Key)
		}
	})
	if err != nil {
		w.Close()
		return nil, err
	}
	s.wal = w
	return s, nil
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
	return nil
}

// Len returns the number of keys stored.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return len(s.data)
}

// Close closes the log file, if any.
func (s *Store) Close() error {
	if s.wal == nil {
		return nil
	}
	return s.wal.Close()
}
