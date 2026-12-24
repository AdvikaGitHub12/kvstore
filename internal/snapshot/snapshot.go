// Package snapshot saves and loads a full copy of the store's data.
//
// A snapshot lets the write-ahead log be emptied ("compacted"): on startup we
// load the snapshot first, then replay only the few log records written after it.
//
// The file is one line: "<crc32 in hex> <json map>", so corruption is detected.
// It is written atomically: to a temporary file first, then renamed over the old
// one, so a crash mid-write never leaves a half-written snapshot behind.
package snapshot

import (
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrCorrupt means the snapshot's checksum does not match its data.
var ErrCorrupt = errors.New("snapshot: checksum mismatch")

// Encode writes data to w in the snapshot format: "<crc32 hex> <json map>\n".
func Encode(w io.Writer, data map[string]string) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%08x %s\n", crc32.ChecksumIEEE(b), b)
	return err
}

// Decode reads data written by Encode and verifies its checksum.
func Decode(r io.Reader) (map[string]string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	line := strings.TrimSuffix(string(b), "\n")
	if len(line) < 10 || line[8] != ' ' {
		return nil, errors.New("snapshot: malformed data")
	}
	var want uint32
	if _, err := fmt.Sscanf(line[:8], "%08x", &want); err != nil {
		return nil, err
	}
	payload := []byte(line[9:])
	if crc32.ChecksumIEEE(payload) != want {
		return nil, ErrCorrupt
	}
	data := make(map[string]string)
	if err := json.Unmarshal(payload, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// Save writes data to path atomically.
func Save(path string, data map[string]string) error {
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if err := Encode(f, data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil { // make sure the bytes are on disk
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// Rename is atomic: readers see either the old snapshot or the new one, never half.
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path)) // make the rename itself survive a power cut
}

// Load reads the snapshot at path. A missing file means "no snapshot yet".
func Load(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]string), nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Decode(f)
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
