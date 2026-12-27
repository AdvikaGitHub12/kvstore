// Package cluster replicates the store across several nodes with Raft.
//
// Every write goes to the leader, which appends it to the Raft log and copies
// it to the followers. Once a majority has it, the write is committed and
// applied to every node's store. If the leader dies, the others elect a new one.
package cluster

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/raft"
	raftboltdb "github.com/hashicorp/raft-boltdb/v2"

	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

// ErrNotLeader means the write must be sent to the leader instead.
var ErrNotLeader = errors.New("this node is not the leader")

// ErrCorruptLocalData means every snapshot on this node's disk failed its
// checksum, so the node cannot rebuild its data by itself. It can be healed by
// quarantining its data directory and re-syncing from the rest of the cluster.
var ErrCorruptLocalData = errors.New("local Raft data is corrupt")

// nodePrefix marks reserved keys that store each node's HTTP address.
// Cluster membership is itself replicated data, so every node can find
// the leader's HTTP address.
const nodePrefix = "_nodes/"

// Config describes one node.
type Config struct {
	ID        string // unique name, for example "node1"
	RaftAddr  string // address other nodes use for Raft traffic, for example "localhost:9081"
	HTTPAddr  string // URL other nodes use for HTTP, for example "http://localhost:8081"
	Dir       string // where this node keeps its Raft log and snapshots
	Bootstrap bool   // true only for the very first node of a new cluster

	ScrubEvery time.Duration // how often the background scrubber runs (0 = never)
}

// Node is one member of the cluster.
type Node struct {
	cfg       Config
	raft      *raft.Raft
	store     *store.Store
	db        *raftboltdb.BoltStore
	snaps     *raft.FileSnapshotStore
	transport *raft.NetworkTransport

	scrubMu   sync.Mutex
	lastScrub ScrubReport
	totals    scrubTotals
	stopScrub chan struct{}
}

// Start starts a node. A brand-new node with Bootstrap=true forms a
// one-node cluster and becomes its leader; other nodes join it later.
func Start(cfg Config) (*Node, error) {
	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, err
	}

	rc := raft.DefaultConfig()
	rc.LocalID = raft.ServerID(cfg.ID)
	rc.SnapshotThreshold = 1000 // snapshot after ~1000 new log entries, like Milestone 3

	// Listen on all interfaces, but tell other nodes to use RaftAddr.
	_, port, err := net.SplitHostPort(cfg.RaftAddr)
	if err != nil {
		return nil, err
	}
	advertise, err := net.ResolveTCPAddr("tcp", cfg.RaftAddr)
	if err != nil {
		return nil, err
	}
	transport, err := raft.NewTCPTransport(":"+port, advertise, 3, 10*time.Second, os.Stderr)
	if err != nil {
		return nil, err
	}

	snaps, err := raft.NewFileSnapshotStore(cfg.Dir, 2, os.Stderr)
	if err != nil {
		return nil, err
	}
	// raft.db holds the Raft log (this is now our write-ahead log) and Raft's own state.
	db, err := raftboltdb.NewBoltStore(filepath.Join(cfg.Dir, "raft.db"))
	if err != nil {
		return nil, err
	}

	st := store.New() // in memory; Raft's log + snapshots make it durable
	r, err := raft.NewRaft(rc, &fsm{store: st}, db, db, snaps, transport)
	if err != nil {
		db.Close()
		transport.Close()
		if strings.Contains(err.Error(), "failed to load any existing snapshots") {
			return nil, fmt.Errorf("%w: %v", ErrCorruptLocalData, err)
		}
		return nil, err
	}

	if cfg.Bootstrap {
		has, err := raft.HasExistingState(db, db, snaps)
		if err != nil {
			return nil, err
		}
		if !has { // only bootstrap once, never on a restart
			r.BootstrapCluster(raft.Configuration{Servers: []raft.Server{
				{ID: rc.LocalID, Address: raft.ServerAddress(cfg.RaftAddr)},
			}})
		}
	}

	n := &Node{
		cfg: cfg, raft: r, store: st, db: db, snaps: snaps, transport: transport,
		stopScrub: make(chan struct{}),
	}
	go n.announceWhenLeader()
	if cfg.ScrubEvery > 0 {
		go n.scrubLoop(cfg.ScrubEvery)
	}
	return n, nil
}

// announceWhenLeader records this node's HTTP address each time it becomes
// leader, so followers know where to forward writes.
func (n *Node) announceWhenLeader() {
	for isLeader := range n.raft.LeaderCh() {
		if isLeader {
			if err := n.apply(command{Op: "put", Key: nodePrefix + n.cfg.ID, Value: n.cfg.HTTPAddr}); err != nil {
				fmt.Fprintf(os.Stderr, "announce leader address: %v\n", err)
			}
		}
	}
}

// apply sends a command through Raft and waits until it is committed and applied.
func (n *Node) apply(c command) error {
	if n.raft.State() != raft.Leader {
		return ErrNotLeader
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f := n.raft.Apply(b, 5*time.Second)
	if err := f.Error(); err != nil {
		if errors.Is(err, raft.ErrNotLeader) || errors.Is(err, raft.ErrLeadershipLost) {
			return ErrNotLeader
		}
		return err
	}
	if err, ok := f.Response().(error); ok && err != nil {
		return err
	}
	return nil
}

// Get reads from this node's local copy.
// On a follower this can be a few milliseconds behind the leader.
func (n *Node) Get(key string) (string, error) { return n.store.Get(key) }

// Put replicates a write. Only works on the leader.
func (n *Node) Put(key, value string) error {
	return n.apply(command{Op: "put", Key: key, Value: value})
}

// Delete replicates a delete. Only works on the leader.
func (n *Node) Delete(key string) error {
	return n.apply(command{Op: "delete", Key: key})
}

// IsLeader reports whether this node is currently the leader.
func (n *Node) IsLeader() bool { return n.raft.State() == raft.Leader }

// LeaderHTTP returns the leader's HTTP URL.
func (n *Node) LeaderHTTP() (string, error) {
	_, id := n.raft.LeaderWithID()
	if id == "" {
		return "", errors.New("no leader elected right now")
	}
	addr, err := n.store.Get(nodePrefix + string(id))
	if err != nil {
		return "", fmt.Errorf("leader %s has not announced its address yet", id)
	}
	return addr, nil
}

// Join adds a node to the cluster. Only works on the leader.
//
// fresh=true means the node lost its data (it was healed by wiping its
// corrupt data directory). It is removed and added again, so it cannot use a
// vote it no longer remembers casting.
func (n *Node) Join(id, raftAddr, httpAddr string, fresh bool) error {
	if !n.IsLeader() {
		return ErrNotLeader
	}
	cf := n.raft.GetConfiguration()
	if err := cf.Error(); err != nil {
		return err
	}
	already := false
	for _, s := range cf.Configuration().Servers {
		if s.ID == raft.ServerID(id) && s.Address == raft.ServerAddress(raftAddr) {
			already = true // a restarted node joining again: nothing to change
		}
	}
	if already && fresh {
		if err := n.raft.RemoveServer(raft.ServerID(id), 0, 0).Error(); err != nil {
			return err
		}
		already = false
	}
	if !already {
		if err := n.raft.AddVoter(raft.ServerID(id), raft.ServerAddress(raftAddr), 0, 0).Error(); err != nil {
			return err
		}
	}
	return n.apply(command{Op: "put", Key: nodePrefix + id, Value: httpAddr})
}

// Status is a summary of this node's view of the cluster.
type Status struct {
	ID      string      `json:"id"`
	State   string      `json:"state"` // Leader, Follower or Candidate
	Leader  string      `json:"leader"`
	Term    string      `json:"term"`
	Applied uint64      `json:"applied_index"`
	Keys    int         `json:"keys"`
	Members []string    `json:"members"`
	Scrub   ScrubStatus `json:"scrub"`
}

// Status returns this node's view of the cluster.
func (n *Node) Status() any {
	_, leader := n.raft.LeaderWithID()
	st := Status{
		ID:      n.cfg.ID,
		State:   n.raft.State().String(),
		Leader:  string(leader),
		Term:    n.raft.Stats()["term"],
		Applied: n.raft.AppliedIndex(),
	}
	for k := range n.store.Dump() {
		if !strings.HasPrefix(k, nodePrefix) {
			st.Keys++
		}
	}
	if cf := n.raft.GetConfiguration(); cf.Error() == nil {
		for _, s := range cf.Configuration().Servers {
			st.Members = append(st.Members, string(s.ID))
		}
		sort.Strings(st.Members)
	}
	n.scrubMu.Lock()
	st.Scrub = ScrubStatus{Last: n.lastScrub, Totals: n.totals}
	n.scrubMu.Unlock()
	return st
}

// Snapshot asks Raft to take a snapshot now (normally it happens every ~1000 writes).
func (n *Node) Snapshot() error {
	err := n.raft.Snapshot().Error()
	if errors.Is(err, raft.ErrNothingNewToSnapshot) {
		return nil // the latest snapshot is already up to date
	}
	return err
}

// Shutdown stops this node.
func (n *Node) Shutdown() error {
	close(n.stopScrub)
	err := n.raft.Shutdown().Error()
	n.db.Close()
	return err
}
