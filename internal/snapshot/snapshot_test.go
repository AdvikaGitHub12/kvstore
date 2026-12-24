package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	in := map[string]string{"city": "pune", "role": "sde"}

	if err := Save(path, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || out["city"] != "pune" || out["role"] != "sde" {
		t.Fatalf("got %v, want %v", out, in)
	}
}

func TestMissingSnapshotIsEmpty(t *testing.T) {
	out, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil || len(out) != 0 {
		t.Fatalf("got %v, %v; want empty map, nil", out, err)
	}
}

func TestCorruptSnapshotIsDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	Save(path, map[string]string{"city": "pune"})

	b, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(b), "pune", "puna", 1)), 0o644)

	if _, err := Load(path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v, want ErrCorrupt", err)
	}
}

func TestNoTempFileLeftBehind(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.json")
	Save(path, map[string]string{"a": "1"})
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("temporary file should be renamed away")
	}
}
