package cluster

import (
	"fmt"
	"net"
	"testing"
	"time"
)

// freePort asks the OS for a port nobody is using.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func startNode(t *testing.T, id string, bootstrap bool) *Node {
	t.Helper()
	n, err := Start(Config{
		ID:        id,
		RaftAddr:  fmt.Sprintf("127.0.0.1:%d", freePort(t)),
		HTTPAddr:  "http://" + id, // not used in this test
		Dir:       t.TempDir(),
		Bootstrap: bootstrap,
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// waitFor retries check until it returns true or the timeout passes.
func waitFor(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func leaderOf(nodes []*Node) *Node {
	for _, n := range nodes {
		if n.IsLeader() {
			return n
		}
	}
	return nil
}

// TestReplicationAndFailover is the whole point of Milestone 4:
// 3 nodes, a write reaches all of them, the leader dies, a new leader
// is elected, and the cluster keeps accepting writes.
func TestReplicationAndFailover(t *testing.T) {
	if testing.Short() {
		t.Skip("cluster test takes a few seconds")
	}
	n1 := startNode(t, "node1", true)
	waitFor(t, "node1 to become leader", n1.IsLeader)

	n2 := startNode(t, "node2", false)
	n3 := startNode(t, "node3", false)
	for _, n := range []*Node{n2, n3} {
		if err := n1.Join(n.cfg.ID, n.cfg.RaftAddr, n.cfg.HTTPAddr, false); err != nil {
			t.Fatal(err)
		}
	}
	nodes := []*Node{n1, n2, n3}
	defer func() {
		for _, n := range nodes {
			n.Shutdown()
		}
	}()

	// 1. A write on the leader appears on every node.
	if err := n1.Put("city", "pune"); err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		waitFor(t, n.cfg.ID+" to receive city=pune", func() bool {
			v, err := n.Get("city")
			return err == nil && v == "pune"
		})
	}

	// 2. Followers refuse writes (the API forwards them to the leader).
	if err := n2.Put("x", "1"); err != ErrNotLeader {
		t.Fatalf("follower Put: got %v, want ErrNotLeader", err)
	}

	// 3. Kill the leader. The other two elect a new one.
	n1.Shutdown()
	nodes = []*Node{n2, n3}
	waitFor(t, "a new leader", func() bool { return leaderOf(nodes) != nil })
	newLeader := leaderOf(nodes)
	t.Logf("new leader after failover: %s", newLeader.cfg.ID)

	// 4. The cluster still works: old data is there and new writes succeed.
	if v, _ := newLeader.Get("city"); v != "pune" {
		t.Fatalf("data lost in failover: city = %q", v)
	}
	if err := newLeader.Put("role", "sre"); err != nil {
		t.Fatalf("write after failover: %v", err)
	}
	for _, n := range nodes {
		waitFor(t, n.cfg.ID+" to receive role=sre", func() bool {
			v, err := n.Get("role")
			return err == nil && v == "sre"
		})
	}
}
