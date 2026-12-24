// Command server starts the key-value store.
//
// Single node (Milestones 1-3):
//
//	go run ./cmd/server -addr :8080
//
// Three-node Raft cluster (Milestone 4), one command per terminal:
//
//	go run ./cmd/server -id node1 -addr :8081 -raft localhost:9081 -bootstrap
//	go run ./cmd/server -id node2 -addr :8082 -raft localhost:9082 -join http://localhost:8081
//	go run ./cmd/server -id node3 -addr :8083 -raft localhost:9083 -join http://localhost:8081
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/AdvikaGitHub12/kvstore/internal/api"
	"github.com/AdvikaGitHub12/kvstore/internal/cluster"
	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

func main() {
	addr := flag.String("addr", ":8080", "HTTP address to listen on")

	// Single-node mode.
	dataPath := flag.String("data", "data/wal.log", "single-node mode: path to the write-ahead log")
	snapEvery := flag.Int("snapshot-every", store.DefaultSnapshotEvery, "single-node mode: snapshot after this many log records (0 = only on shutdown)")

	// Cluster mode (used when -id is set).
	id := flag.String("id", "", "cluster mode: unique node name, for example node1")
	raftAddr := flag.String("raft", "", "cluster mode: Raft address other nodes can reach, for example localhost:9081")
	httpAdv := flag.String("advertise", "", "cluster mode: HTTP URL other nodes can reach (default http://localhost<addr>)")
	dir := flag.String("dir", "", "cluster mode: data directory (default data/<id>)")
	bootstrap := flag.Bool("bootstrap", false, "cluster mode: start a brand-new cluster with this node as its first member")
	join := flag.String("join", "", "cluster mode: HTTP URL of any existing member to join, for example http://localhost:8081")
	scrubEvery := flag.Duration("scrub-every", time.Minute, "cluster mode: how often to verify snapshot checksums on disk (0 = never)")
	flag.Parse()

	var backend api.Backend
	var shutdown func()

	if *id == "" {
		s, err := store.Open(*dataPath)
		if err != nil {
			log.Fatalf("open store: %v", err)
		}
		s.SetSnapshotEvery(*snapEvery)
		log.Printf("single-node mode: loaded %d keys from %s", s.Len(), filepath.Dir(*dataPath))
		backend, shutdown = s, func() { s.Close() }
	} else {
		if *raftAddr == "" {
			log.Fatal("cluster mode needs -raft, for example -raft localhost:9081")
		}
		if *httpAdv == "" {
			*httpAdv = "http://localhost" + *addr
		}
		if *dir == "" {
			*dir = filepath.Join("data", *id)
		}
		cfg := cluster.Config{
			ID: *id, RaftAddr: *raftAddr, HTTPAddr: *httpAdv, Dir: *dir, Bootstrap: *bootstrap,
			ScrubEvery: *scrubEvery,
		}
		node, err := cluster.Start(cfg)

		// Self-healing on startup: if this node's data on disk is corrupt, keep
		// it aside, start empty and copy everything back from a healthy replica.
		fresh := false
		if errors.Is(err, cluster.ErrCorruptLocalData) && *join != "" {
			moved, qerr := cluster.Quarantine(*dir)
			if qerr != nil {
				log.Fatalf("quarantine corrupt data: %v", qerr)
			}
			log.Printf("SELF-HEAL: local data is corrupt; moved it to %s and re-syncing from the cluster", moved)
			cfg.Bootstrap = false
			node, err = cluster.Start(cfg)
			fresh = true
		}
		if err != nil {
			if errors.Is(err, cluster.ErrCorruptLocalData) {
				log.Fatalf("start node: %v (start with -join <any healthy member> to heal from the cluster)", err)
			}
			log.Fatalf("start node: %v", err)
		}
		log.Printf("cluster mode: node %s, raft %s, data in %s", *id, *raftAddr, *dir)
		if *join != "" {
			go joinCluster(*join, *id, *raftAddr, *httpAdv, fresh)
		}
		backend, shutdown = node, func() { node.Shutdown() }
	}
	defer shutdown()

	srv := &http.Server{
		Addr:         *addr,
		Handler:      api.New(backend),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	// Start the server in the background so main can wait for Ctrl+C.
	go func() {
		log.Printf("kvstore listening on %s", *addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	// Graceful shutdown: wait for Ctrl+C (SIGINT) or a stop signal (SIGTERM).
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop

	log.Println("shutting down...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Printf("shutdown error: %v", err)
	}
	log.Println("bye")
}

// joinCluster asks an existing member to add this node, retrying until it works
// (the other node may still be starting up).
func joinCluster(memberURL, id, raftAddr, httpAddr string, fresh bool) {
	body, _ := json.Marshal(map[string]any{"id": id, "raft": raftAddr, "http": httpAddr, "fresh": fresh})
	url := strings.TrimSuffix(memberURL, "/") + "/join"

	for attempt := 1; attempt <= 30; attempt++ {
		resp, err := http.Post(url, "application/json", bytes.NewReader(body))
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				log.Printf("joined the cluster via %s", memberURL)
				return
			}
			err = fmt.Errorf("status %s", resp.Status)
		}
		log.Printf("join attempt %d failed (%v), retrying...", attempt, err)
		time.Sleep(time.Second)
	}
	log.Printf("could not join the cluster via %s, giving up", memberURL)
}
