package cluster

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/hashicorp/raft"

	"github.com/AdvikaGitHub12/kvstore/internal/snapshot"
)

// ScrubReport is the result of one scrubber run.
type ScrubReport struct {
	Time     string `json:"time,omitempty"`
	Checked  int    `json:"checked"`  // snapshots verified
	Corrupt  int    `json:"corrupt"`  // snapshots that failed a checksum
	Repaired int    `json:"repaired"` // corrupt snapshots replaced with a good one
	Healthy  bool   `json:"healthy"`
	Error    string `json:"error,omitempty"`
}

type scrubTotals struct {
	Runs     int `json:"runs"`
	Corrupt  int `json:"corrupt"`
	Repaired int `json:"repaired"`
}

// ScrubStatus is what /status shows about the scrubber.
type ScrubStatus struct {
	Last   ScrubReport `json:"last"`
	Totals scrubTotals `json:"totals"`
}

// scrubLoop runs the scrubber in the background until the node shuts down.
func (n *Node) scrubLoop(every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			n.Scrub()
		case <-n.stopScrub:
			return
		}
	}
}

// Scrub re-reads every snapshot on disk and verifies its checksums
// (Raft's CRC64 over the whole file, and our CRC32 inside it).
//
// If a snapshot is corrupt, the node heals itself: its in-memory data is the
// replicated, agreed-on state of the cluster, so it writes a fresh snapshot from
// that and deletes the corrupt one. Nobody has to notice or intervene.
func (n *Node) Scrub() ScrubReport {
	n.scrubMu.Lock()
	defer n.scrubMu.Unlock()

	rep := ScrubReport{Time: time.Now().Format(time.RFC3339)}
	metas, err := n.snaps.List() // newest first
	if err != nil {
		rep.Error = err.Error()
		return n.record(rep)
	}

	var corrupt []*raft.SnapshotMeta
	for _, m := range metas {
		err := verifySnapshot(n.snaps, m.ID)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Raft deleted an old snapshot while we were looking: not corruption
		}
		rep.Checked++
		if err != nil {
			log.Printf("scrubber: snapshot %s is CORRUPT: %v", m.ID, err)
			corrupt = append(corrupt, m)
		}
	}
	rep.Corrupt = len(corrupt)

	if len(corrupt) > 0 {
		latestIsCorrupt := corrupt[0].ID == metas[0].ID
		if err := n.repair(corrupt, latestIsCorrupt); err != nil {
			rep.Error = "repair failed: " + err.Error()
			log.Printf("scrubber: %s", rep.Error)
			return n.record(rep)
		}
		rep.Repaired = len(corrupt)
		log.Printf("scrubber: repaired %d corrupt snapshot(s) from the replicated state", rep.Repaired)
	}
	rep.Healthy = rep.Error == "" && rep.Corrupt == rep.Repaired
	return n.record(rep)
}

func (n *Node) record(rep ScrubReport) ScrubReport {
	n.lastScrub = rep
	n.totals.Runs++
	n.totals.Corrupt += rep.Corrupt
	n.totals.Repaired += rep.Repaired
	return rep
}

// verifySnapshot reads a whole snapshot and checks both checksums.
func verifySnapshot(store *raft.FileSnapshotStore, id string) error {
	_, rc, err := store.Open(id) // Raft checks its CRC64 here
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = snapshot.Decode(rc) // our CRC32 from Milestone 3
	return err
}

// repair replaces corrupt snapshots. The caller must hold scrubMu.
func (n *Node) repair(corrupt []*raft.SnapshotMeta, latestIsCorrupt bool) error {
	if latestIsCorrupt {
		// Write a new, good snapshot from the in-memory (replicated) data.
		err := n.raft.Snapshot().Error()
		if errors.Is(err, raft.ErrNothingNewToSnapshot) {
			// No writes since that snapshot, so Raft won't make a new one.
			// Our memory holds exactly that state: rewrite it ourselves.
			err = n.rewriteSnapshot(corrupt[0])
		}
		if err != nil {
			return err
		}
	}
	for _, m := range corrupt {
		if err := os.RemoveAll(filepath.Join(n.cfg.Dir, "snapshots", m.ID)); err != nil {
			return err
		}
	}
	return nil
}

// rewriteSnapshot writes the current data as a new snapshot with the same
// position in the log as m. If a write sneaks in meanwhile, the snapshot holds
// slightly newer data; Raft then replays that write on top, which is harmless
// because applying the same put or delete twice gives the same result.
func (n *Node) rewriteSnapshot(m *raft.SnapshotMeta) error {
	sink, err := n.snaps.Create(m.Version, m.Index, m.Term, m.Configuration, m.ConfigurationIndex, n.transport)
	if err != nil {
		return fmt.Errorf("create snapshot: %w", err)
	}
	return (&fsmSnapshot{data: n.store.Dump()}).Persist(sink)
}

// Quarantine moves a corrupt data directory aside (it is kept for investigation,
// not deleted) so the node can start empty and re-sync from the cluster.
func Quarantine(dir string) (string, error) {
	moved := fmt.Sprintf("%s.corrupt-%d", dir, time.Now().Unix())
	return moved, os.Rename(dir, moved)
}
