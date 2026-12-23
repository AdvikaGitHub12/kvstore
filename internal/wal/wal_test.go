package wal

import (
	"os"
	"path/filepath"
	"testing"
)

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
	os.WriteFile(path, []byte(`{"op":"put","key":"a","value":"1"}`+"\n"+`{"op":"put","ke`), 0o644)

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
	os.WriteFile(path, []byte("garbage\n"+`{"op":"put","key":"a","value":"1"}`+"\n"), 0o644)

	w, _ := Open(path)
	defer w.Close()
	if err := w.Replay(func(Record) {}); err == nil {
		t.Fatal("expected an error for a corrupt middle line")
	}
}

func TestAppendAfterTornLineStaysReadable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.log")
	os.WriteFile(path, []byte(`{"op":"put","key":"a","value":"1"}`+"\n"+`{"op":"put","ke`), 0o644)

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
