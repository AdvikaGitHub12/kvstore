package wal

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// line returns a correctly checksummed log line for r (helper for tests).
func line(t *testing.T, r Record) []byte {
	t.Helper()
	b, err := encode(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAppendAndReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.log")
	w, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	w.Append(Record{Op: OpPut, Key: "a", Value: "1"})
	w.Append(Record{Op: OpPut, Key: "b", Value: "2"})
	w.Append(Record{Op: OpDelete, Key: "a"})
	w.Close()

	w2, _ := Open(path)
	defer w2.Close()
	var got []Record
	if err := w2.Replay(func(r Record) { got = append(got, r) }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2].Op != OpDelete || got[1].Value != "2" {
		t.Fatalf("unexpected records: %+v", got)
	}
}

func TestTornLastLineIsSkipped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.log")
	good := line(t, Record{Op: OpPut, Key: "a", Value: "1"})
	torn := line(t, Record{Op: OpPut, Key: "b", Value: "2"})[:15] // crash mid-write
	os.WriteFile(path, append(good, torn...), 0o644)

	w, _ := Open(path)
	defer w.Close()
	n := 0
	if err := w.Replay(func(Record) { n++ }); err != nil {
		t.Fatalf("torn last line should be skipped, got error: %v", err)
	}
	if n != 1 {
		t.Fatalf("got %d records, want 1", n)
	}
}

func TestCorruptMiddleLineIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.log")
	data := append(line(t, Record{Op: OpPut, Key: "city", Value: "pune"}),
		line(t, Record{Op: OpPut, Key: "b", Value: "2"})...)
	os.WriteFile(path, data, 0o644)

	w, _ := Open(path)
	defer w.Close()
	corruptFile(t, path, "pune", "puna")
	if err := w.Replay(func(Record) {}); err == nil {
		t.Fatal("expected an error for a corrupt middle line")
	}
}

// TestChecksumCatchesValidLookingCorruption is the reason checksums exist:
// "pune" -> "puna" is still perfectly valid JSON, so without a checksum
// the store would silently return the wrong value.
func TestChecksumCatchesValidLookingCorruption(t *testing.T) {
	good := line(t, Record{Op: OpPut, Key: "city", Value: "pune"})
	bad := bytes.Replace(good, []byte("pune"), []byte("puna"), 1)

	if _, err := decode(bytes.TrimSuffix(good, []byte("\n"))); err != nil {
		t.Fatalf("good line rejected: %v", err)
	}
	if _, err := decode(bytes.TrimSuffix(bad, []byte("\n"))); err != errChecksum {
		t.Fatalf("got %v, want errChecksum", err)
	}
}

func TestAppendAfterTornLineStaysReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.log")
	good := line(t, Record{Op: OpPut, Key: "a", Value: "1"})
	os.WriteFile(path, append(good, []byte("1234abcd {\"op\":\"pu")...), 0o644)

	w, _ := Open(path)
	w.Replay(func(Record) {})
	w.Append(Record{Op: OpPut, Key: "b", Value: "2"})
	w.Close()

	w2, _ := Open(path)
	defer w2.Close()
	n := 0
	if err := w2.Replay(func(Record) { n++ }); err != nil {
		t.Fatalf("log should be clean after recovery, got: %v", err)
	}
	if n != 2 {
		t.Fatalf("got %d records, want 2", n)
	}
}

// corruptFile replaces old with new inside the file, like a flipped bit on disk.
func corruptFile(t *testing.T, path, old, new string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte(old), []byte(new), 1)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
