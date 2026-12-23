# kvstore

A self-healing, distributed key-value store written in Go.

> **Status:** Milestone 1 of 9 complete: single-node in-memory store with an HTTP API, tests and benchmarks.

## Features (so far)

- Thread-safe in-memory store using `sync.RWMutex` (parallel reads, exclusive writes)
- REST-style HTTP API: `GET`, `PUT`, `DELETE`, plus a `/health` check
- Input safety: 1 MB request body limit, read/write timeouts
- Graceful shutdown on `SIGINT` / `SIGTERM` (ready for Kubernetes)
- Unit tests, HTTP tests, a 100-goroutine concurrency test, and race-detector checks

## Quick start

Requires Go 1.22+.

```bash
make run          # start the server on :8080
```

In another terminal:

```bash
curl -X PUT localhost:8080/key/city -d '{"value":"pune"}'   # 204 No Content
curl localhost:8080/key/city                               # {"key":"city","value":"pune"}
curl localhost:8080/key/missing                            # 404 {"error":"key not found"}
curl -X DELETE localhost:8080/key/city                     # 204 No Content
curl localhost:8080/health                                 # ok
```

## API

| Method | Path         | Body                | Success          | Errors |
|--------|--------------|---------------------|------------------|--------|
| GET    | `/health`    | n/a                 | `200 ok`         | n/a    |
| GET    | `/key/{key}` | n/a                 | `200` key + value | `404` not found |
| PUT    | `/key/{key}` | `{"value":"..."}`   | `204`            | `400` invalid JSON |
| DELETE | `/key/{key}` | n/a                 | `204`            | n/a    |

## Project layout

```
cmd/server/        program entry point (flags, server, graceful shutdown)
internal/store/    thread-safe key-value store + tests + benchmarks
internal/api/      HTTP handlers + tests
```

## Testing

```bash
make test    # unit + HTTP tests
make race    # same, with Go's race detector
make bench   # benchmarks
```

## Benchmarks (single node, in-memory)

Measured on an Intel Core i5-1335U, Go 1.27:

| Operation | Time per op | Throughput (approx.) | Allocations |
|-----------|-------------|----------------------|-------------|
| Put       | 660 ns      | ~1.5 million/s       | 1 per op    |
| Get       | 28.7 ns     | ~35 million/s        | 0 per op    |

Reads are about 23× faster than writes: they take a shared read lock and allocate nothing,
while writes take an exclusive lock and store a new entry.

## Roadmap

- [x] **M1:** In-memory store, HTTP API, tests, benchmarks
- [ ] **M2:** Write-ahead log: data survives restarts
- [ ] **M3:** Checksums, snapshots and a background scrubber (corruption detection)
- [ ] **M4:** Raft replication: 3 nodes, automatic leader failover
- [ ] **M5:** Docker + docker-compose cluster
- [ ] **M6:** Kubernetes deployment (StatefulSet)
- [ ] **M7:** Prometheus + Grafana monitoring, SLOs, ML-based failure prediction
- [ ] **M8:** Chaos tests, LLM-written incident reports, CI
- [ ] **M9:** Web control panel (live cluster view, kill-node demo)