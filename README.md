# kvstore

A self-healing, distributed key-value store written in Go.

> **Status:** Milestone 2 of 9 complete: in-memory store with a write-ahead log (data survives restarts), HTTP API, tests and benchmarks.

## Features (so far)

- Thread-safe in-memory store using `sync.RWMutex` (parallel reads, exclusive writes)
- **Write-ahead log (WAL):** every change is written to disk and `fsync`ed *before* it is applied, then replayed on startup, so data survives restarts and crashes
- **Crash recovery:** a half-written last record (crash mid-write) is detected, skipped and trimmed; corruption in the middle of the log is reported as an error
- REST-style HTTP API: `GET`, `PUT`, `DELETE`, plus a `/health` check
- Correct error handling: returns `500` if a write could not be saved to disk (never acknowledges unsaved data)
- Input safety: 1 MB request body limit, read/write timeouts
- Graceful shutdown on `SIGINT` / `SIGTERM` (ready for Kubernetes)
- Unit tests, HTTP tests, WAL recovery tests, a 100-goroutine concurrency test, and race-detector checks

## Quick start

Requires Go 1.22+.

```bash
make run          # start the server on :8080 (data stored in data/wal.log)
```

In another terminal:

```bash
curl -X PUT localhost:8080/key/city -d '{"value":"pune"}'   # 204 No Content
curl localhost:8080/key/city                               # {"key":"city","value":"pune"}
curl localhost:8080/key/missing                            # 404 {"error":"key not found"}
curl -X DELETE localhost:8080/key/city                     # 204 No Content
curl localhost:8080/health                                 # ok
```

### Restart demo

```bash
curl -X PUT localhost:8080/key/city -d '{"value":"pune"}'
cat data/wal.log            # {"op":"put","key":"city","value":"pune"}
# stop the server (Ctrl+C) and start it again with: make run
#   -> "loaded 1 keys from data/wal.log"
curl localhost:8080/key/city   # {"key":"city","value":"pune"}  (data survived)
```

### Options

| Flag    | Default        | Meaning                          |
|---------|----------------|----------------------------------|
| `-addr` | `:8080`        | Address to listen on             |
| `-data` | `data/wal.log` | Path to the write-ahead log file |

## API

| Method | Path         | Body              | Success           | Errors |
|--------|--------------|-------------------|-------------------|--------|
| GET    | `/health`    | n/a               | `200 ok`          | n/a    |
| GET    | `/key/{key}` | n/a               | `200` key + value | `404` not found |
| PUT    | `/key/{key}` | `{"value":"..."}` | `204`             | `400` invalid JSON, `500` disk write failed |
| DELETE | `/key/{key}` | n/a               | `204`             | `500` disk write failed |

## How the write-ahead log works

```
PUT /key/city {"value":"pune"}
        │
        ▼
1. append {"op":"put","key":"city","value":"pune"} to data/wal.log
2. fsync: force it from the OS cache onto the disk
3. update the in-memory map
4. reply 204 to the client          ← only after the data is safe on disk

On startup: read data/wal.log line by line and replay each change.
```

## Project layout

```
cmd/server/        program entry point (flags, server, graceful shutdown)
internal/store/    thread-safe key-value store + tests + benchmarks
internal/wal/      write-ahead log: append, fsync, replay, crash recovery + tests
internal/api/      HTTP handlers + tests
```

## Testing

```bash
make test    # unit + HTTP + WAL tests
make race    # same, with Go's race detector
make bench   # benchmarks
```

## Benchmarks

Measured on an Intel Core i5-1335U, Go 1.27, WSL2:

| Operation          | Time per op | Allocations | Notes |
|--------------------|-------------|-------------|-------|
| Get                | 29 ns       | 0 per op    | shared read lock, no allocation |
| Put (memory only)  | 636 ns      | 1 per op    | exclusive lock |
| Put (with WAL)     | 2,565 ns    | 4 per op    | JSON encode + write + `fsync` |

**Durability costs about 4× per write here.** On WSL2, `fsync` is unusually fast because the Linux disk is a
virtual disk file managed by Windows, which can acknowledge a flush early. On a native Linux server with
an SSD, an `fsync` typically takes 0.05–several ms, so the real cost is much higher. Batching several
writes per `fsync` (group commit) is the usual fix.

## Roadmap

- [x] **M1:** In-memory store, HTTP API, tests, benchmarks
- [x] **M2:** Write-ahead log: data survives restarts
- [ ] **M3:** Checksums, snapshots and a background scrubber (corruption detection)
- [ ] **M4:** Raft replication: 3 nodes, automatic leader failover
- [ ] **M5:** Docker + docker-compose cluster
- [ ] **M6:** Kubernetes deployment (StatefulSet)
- [ ] **M7:** Prometheus + Grafana monitoring, SLOs, ML-based failure prediction
- [ ] **M8:** Chaos tests, LLM-written incident reports, CI
- [ ] **M9:** Web control panel (live cluster view, kill-node demo)