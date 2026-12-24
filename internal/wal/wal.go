// Package wal is an append-only write-ahead log.
//
// Every change is written to disk (and fsynced) BEFORE it is applied in
// memory. On startup the log is replayed line by line to rebuild the data.
//
// Each line is "<crc32 in hex> <json record>", for example:
//
//	1f2e3d4c {"op":"put","key":"city","value":"pune"}
//
// The checksum lets Replay detect corrupted data (for example a flipped bit
// on the disk) instead of silently loading a wrong value.
package wal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sync"
)

// Op is the kind of change recorded in the log.
type Op string

const (
	OpPut    Op = "put"
	OpDelete Op = "delete"
)

// Record is one line in the log.
type Record struct {
	Op    Op     `json:"op"`
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// WAL is an open log file.
type WAL struct {
	mu   sync.Mutex
	f    *os.File
	path string
}

// Open opens (or creates) the log file at path.
func Open(path string) (*WAL, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &WAL{f: f, path: path}, nil
}

// Append writes one record with its checksum and forces it to disk with fsync.
func (w *WAL) Append(r Record) error {
	b, err := encode(r)
	if err != nil {
		return err
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.f.Write(b); err != nil {
		return err
	}
	// Without Sync the data may only be in the OS cache and lost on power failure.
	return w.f.Sync()
}

// Replay calls fn for every record in the log, oldest first.
//
// If the LAST line is broken (the program crashed in the middle of writing it),
// that line was never confirmed to the client, so it is skipped and cut off the
// file. Otherwise the next Append would be glued onto the broken line.
// A broken line in the MIDDLE means real corruption and returns an error.
func (w *WAL) Replay(fn func(Record)) error {
	f, err := os.Open(w.path)
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 2<<20) // allow lines up to 2 MB

	var good int64 // bytes of the file that hold complete, valid records
	line, badLine := 0, 0
	for sc.Scan() {
		line++
		if badLine != 0 {
			return fmt.Errorf("wal: corrupt record at line %d (checksum mismatch or bad data)", badLine)
		}
		r, err := decode(sc.Bytes())
		if err != nil {
			badLine = line // maybe a torn last write; decide on the next loop
			continue
		}
		good += int64(len(sc.Bytes())) + 1 // +1 for the newline
		fn(r)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if badLine != 0 {
		// Torn last line: cut it off so new records start on a clean line.
		return os.Truncate(w.path, good)
	}
	return nil
}

// Reset empties the log. Called right after a snapshot has been saved,
// because every record in the log is now included in the snapshot.
func (w *WAL) Reset() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.f.Truncate(0); err != nil {
		return err
	}
	return w.f.Sync()
}

// Close closes the log file.
func (w *WAL) Close() error {
	return w.f.Close()
}

// encode turns a record into one log line: "<crc32 hex> <json>\n".
func encode(r Record) ([]byte, error) {
	data, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	line := fmt.Sprintf("%08x %s\n", crc32.ChecksumIEEE(data), data)
	return []byte(line), nil
}

// errChecksum means the stored checksum does not match the data.
var errChecksum = errors.New("wal: checksum mismatch")

// decode checks a line's checksum and turns it back into a record.
func decode(line []byte) (Record, error) {
	var r Record
	if len(line) < 10 || line[8] != ' ' {
		return r, errors.New("wal: malformed line")
	}
	var want uint32
	if _, err := fmt.Sscanf(string(line[:8]), "%08x", &want); err != nil {
		return r, err
	}
	data := line[9:]
	if crc32.ChecksumIEEE(data) != want {
		return r, errChecksum
	}
	err := json.Unmarshal(data, &r)
	return r, err
}
