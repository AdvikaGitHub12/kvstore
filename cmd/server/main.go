// Command server starts the key-value store HTTP server.
//
// Usage:
//
//	go run ./cmd/server -addr :8080 -data data/wal.log -snapshot-every 1000
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AdvikaGitHub12/kvstore/internal/api"
	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

func main() {
	addr := flag.String("addr", ":8080", "address to listen on")
	dataPath := flag.String("data", "data/wal.log", "path to the write-ahead log file")
	snapEvery := flag.Int("snapshot-every", store.DefaultSnapshotEvery, "take a snapshot after this many log records (0 = only on shutdown)")
	flag.Parse()

	s, err := store.Open(*dataPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer s.Close()
	s.SetSnapshotEvery(*snapEvery)
	log.Printf("loaded %d keys from %s", s.Len(), filepath.Dir(*dataPath))

	srv := &http.Server{
		Addr:         *addr,
		Handler:      api.New(s),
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
