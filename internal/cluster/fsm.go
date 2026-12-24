package cluster

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/hashicorp/raft"

	"github.com/AdvikaGitHub12/kvstore/internal/snapshot"
	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

// command is one change, as it travels through the Raft log.
type command struct {
	Op    string `json:"op"` // "put" or "delete"
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
}

// fsm is the Raft "finite state machine": the thing the log is applied to.
// Raft guarantees every node calls Apply with the same commands in the same
// order, so every node's store ends up identical.
type fsm struct {
	store *store.Store
}

// Apply is called once a command is committed (stored on a majority of nodes).
func (f *fsm) Apply(l *raft.Log) interface{} {
	var c command
	if err := json.Unmarshal(l.Data, &c); err != nil {
		return err
	}
	switch c.Op {
	case "put":
		return f.store.Put(c.Key, c.Value)
	case "delete":
		return f.store.Delete(c.Key)
	default:
		return fmt.Errorf("unknown command %q", c.Op)
	}
}

// Snapshot captures the current data so Raft can throw away old log entries.
func (f *fsm) Snapshot() (raft.FSMSnapshot, error) {
	return &fsmSnapshot{data: f.store.Dump()}, nil
}

// Restore replaces all data with a snapshot (on restart, or when a node is
// too far behind and the leader sends it a whole snapshot instead of log entries).
func (f *fsm) Restore(rc io.ReadCloser) error {
	defer rc.Close()
	data, err := snapshot.Decode(rc) // same checksummed format as Milestone 3
	if err != nil {
		return err
	}
	f.store.Replace(data)
	return nil
}

type fsmSnapshot struct {
	data map[string]string
}

// Persist writes the snapshot. Raft runs this in the background.
func (s *fsmSnapshot) Persist(sink raft.SnapshotSink) error {
	if err := snapshot.Encode(sink, s.data); err != nil {
		sink.Cancel()
		return err
	}
	return sink.Close()
}

func (s *fsmSnapshot) Release() {}
