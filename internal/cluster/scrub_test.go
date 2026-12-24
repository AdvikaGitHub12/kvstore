package cluster

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// corruptSnapshots flips "pune" to "puna" inside every snapshot file on disk,
// like a disk silently changing a few bits.
func corruptSnapshots(t *testing.T, dir string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "snapshots", "*", "state.bin"))
	if len(files) == 0 {
		t.Fatal("no snapshot files to corrupt")
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(f, bytes.Replace(b, []byte("pune"), []byte("puna"), 1), 0o644)
	}
}

func singleNode(t *testing.T, dir, raftAddr string) *Node {
	t.Helper()
	n, err := Start(Config{ID: "node1", RaftAddr: raftAddr, HTTPAddr: "http://node1", Dir: dir, Bootstrap: true})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "leader", n.IsLeader)
	return n
}

// TestScrubberRepairsCorruptSnapshot: corrupt the snapshot on disk while the
// node runs; the scrubber finds it and replaces it with a good one.
func TestScrubberRepairsCorruptSnapshot(t *testing.T) {
	dir := t.TempDir()
	addr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	n := singleNode(t, dir, addr)

	n.Put("city", "pune")
	if err := n.Snapshot(); err != nil {
		t.Fatal(err)
	}
	if rep := n.Scrub(); !rep.Healthy || rep.Checked != 1 {
		t.Fatalf("clean scrub: %+v", rep)
	}

	corruptSnapshots(t, dir)

	rep := n.Scrub()
	if rep.Corrupt != 1 || rep.Repaired != 1 || !rep.Healthy {
		t.Fatalf("scrub after corruption: %+v", rep)
	}
	if rep := n.Scrub(); rep.Corrupt != 0 || !rep.Healthy {
		t.Fatalf("scrub after repair should be clean: %+v", rep)
	}

	// The repaired snapshot must really work: restart from it.
	n.Shutdown()
	n2 := singleNode(t, dir, addr)
	defer n2.Shutdown()
	if v, _ := n2.Get("city"); v != "pune" {
		t.Fatalf("after restart city = %q, want pune", v)
	}
}

// TestCorruptDataIsDetectedOnStartup: if every snapshot is corrupt, the node
// refuses to start with wrong data and reports ErrCorruptLocalData.
func TestCorruptDataIsDetectedOnStartup(t *testing.T) {
	dir := t.TempDir()
	addr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	n := singleNode(t, dir, addr)
	n.Put("city", "pune")
	n.Snapshot()
	n.Shutdown()

	corruptSnapshots(t, dir)

	_, err := Start(Config{ID: "node1", RaftAddr: addr, HTTPAddr: "http://node1", Dir: dir})
	if !errors.Is(err, ErrCorruptLocalData) {
		t.Fatalf("got %v, want ErrCorruptLocalData", err)
	}
}
