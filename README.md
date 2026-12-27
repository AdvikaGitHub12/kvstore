# kvstore

A self-healing, distributed key-value store written in Go.

> **Status:** Milestone 4.5 complete: 3-node Raft cluster with automatic failover, plus a background scrubber that detects on-disk corruption and repairs it from the replicated state or from a healthy replica.

## Features (so far)

**Replication (Raft)**
- 3-node cluster using [`hashicorp/raft`](https://github.com/hashicorp/raft): one leader, two followers
- A write is acknowledged only after a **majority** of nodes has it on disk
- **Automatic failover:** if the leader dies, the others elect a new one in about 1–2 seconds; no data is lost and writes keep working
- **Catch-up:** a node that was down receives the writes it missed when it comes back
- **Leader forwarding:** writes sent to any node are forwarded to the current leader
- Cluster membership is itself replicated: each node's HTTP address is stored in the Raft log, so every node can find the leader

**Self-healing**
- **Background scrubber:** every node regularly re-reads its snapshots and verifies two checksums (Raft's CRC64 over the file, and our CRC32 over the data)
- **Runtime repair:** a corrupt snapshot is replaced with a fresh one written from the node's in-memory, replicated state, and the bad file is deleted, with no operator involved
- **Startup repair:** if every snapshot on a node is corrupt, the node refuses to load it, **quarantines** the data directory (kept for investigation, not deleted), starts empty and re-syncs everything from a healthy replica
- Safe re-join: a node that lost its data is removed and re-added to the cluster, so it cannot vote based on Raft state it no longer has
- Scrubber results (runs, corruptions found, repairs) are visible in `/status`

**Storage engine**
- Thread-safe in-memory store using `sync.RWMutex`
- **Write-ahead log** with `fsync` before acknowledging, crash recovery for torn writes
- **CRC32 checksums** on every log record and snapshot: corrupted data is never served
- **Atomic snapshots** (temp file + `fsync` + `rename`) with log compaction; Raft snapshots reuse the same checksummed format

**Operations**
- REST-style HTTP API plus `/status`, `/health` and admin endpoints
- Correct status codes: `400` bad input, `404` missing key, `500` write failed, `503` no leader / leader changed (retry)
- Graceful shutdown on `SIGINT` / `SIGTERM`, request size limits and timeouts
- Tests: unit, HTTP, WAL recovery, corruption, snapshots, 3-node **failover**, and **scrubber repair**, all under Go's race detector

## Quick start: 3-node cluster

Requires Go 1.22+. Run each node in its own terminal:

```bash
make clean   # optional: start from an empty cluster
make node1   # http :8081, raft :9081, starts a new cluster
make node2   # http :8082, raft :9082, joins node1
make node3   # http :8083, raft :9083, joins node1
```

In a fourth terminal:

```bash
curl localhost:8081/status
# {"id":"node1","state":"Leader","leader":"node1","term":"2",...,"members":["node1","node2","node3"]}

curl -X PUT localhost:8082/key/city -d '{"value":"pune"}'   # sent to a follower, forwarded to the leader
curl localhost:8083/key/city                               # {"key":"city","value":"pune"}  on every node
```

### Failover demo

```bash
# stop node1 (the leader) with Ctrl+C
curl localhost:8083/status          # "leader":"node3" (or node2), "term":"3"  <- new election
curl localhost:8083/key/city        # {"key":"city","value":"pune"}            <- no data lost
curl -X PUT localhost:8083/key/role -d '{"value":"sre"}'                       # writes still work (2 of 3)

make node1                          # restart node1
curl localhost:8081/key/role        # {"key":"role","value":"sre"}             <- caught up
curl localhost:8081/status          # "state":"Follower","leader":"node3"
```

### Self-healing demo 1: corruption while running

The Makefile runs the scrubber every 10 seconds (the default is every minute).

```bash
curl -X POST localhost:8082/admin/snapshot                    # node2 writes a snapshot now
sed -i 's/pune/puna/' data/node2/snapshots/*/state.bin       # silently corrupt it on disk
# within 10 s, node2 logs:
#   scrubber: snapshot 2-9-... is CORRUPT: CRC mismatch
#   scrubber: repaired 1 corrupt snapshot(s) from the replicated state
curl localhost:8082/status          # "scrub":{...,"totals":{"runs":43,"corrupt":1,"repaired":1}}
```

### Self-healing demo 2: corrupt disk on startup

```bash
curl -X POST localhost:8083/admin/snapshot
# stop node3 with Ctrl+C, then corrupt every snapshot it has:
sed -i 's/pune/puna/' data/node3/snapshots/*/state.bin
make node3
#   raft: failed to open snapshot ... error="CRC mismatch"
#   SELF-HEAL: local data is corrupt; moved it to data/node3.corrupt-... and re-syncing from the cluster
#   joined the cluster via http://localhost:8081
ls -d data/node3*                   # data/node3  data/node3.corrupt-1798126429
curl localhost:8083/key/city        # {"key":"city","value":"pune"}   <- healed from the other nodes
```

## Single-node mode

Without `-id`, the server runs as a single node with its own write-ahead log (Milestones 1–3):

```bash
make run     # http :8080, data in data/wal.log + data/snapshot.json
```

## API

| Method | Path              | Body                                 | Success           | Errors |
|--------|-------------------|--------------------------------------|-------------------|--------|
| GET    | `/health`         | n/a                                  | `200 ok`          | n/a    |
| GET    | `/key/{key}`      | n/a                                  | `200` key + value | `404` not found |
| PUT    | `/key/{key}`      | `{"value":"..."}`                    | `204`             | `400` bad input, `503` no leader, `500` write failed |
| DELETE | `/key/{key}`      | n/a                                  | `204`             | `503` no leader, `500` write failed |
| GET    | `/status`         | n/a (cluster mode)                   | `200` node, cluster and scrubber info | n/a |
| POST   | `/join`           | `{"id":"..","raft":"..","http":"..","fresh":false}` (cluster mode) | `204` | `400`, `503` |
| POST   | `/admin/snapshot` | n/a (cluster mode, this node only)   | `204`             | `500`  |
| POST   | `/admin/scrub`    | n/a (cluster mode, this node only)   | `200` scrub report | n/a   |

Keys starting with `_` are reserved for cluster metadata.

## How it works

```
             PUT /key/city                   (sent to any node)
                  │
   follower ──────┘ forwards to the leader
                  ▼
          ┌──────────────┐  1. append to Raft log (raft.db, fsync)
          │    LEADER    │  2. send to followers
          └──────┬───────┘
          ┌──────┴───────┐
          ▼              ▼
     ┌─────────┐    ┌─────────┐   3. followers append + fsync, reply OK
     │follower │    │follower │
     └─────────┘    └─────────┘
                  │
   4. majority (2 of 3) has it → committed
   5. every node applies it to its in-memory store (the Raft "FSM")
   6. client gets 204
```

**Leader election.** The leader sends heartbeats. If followers stop hearing them, one becomes a
*candidate*, starts a new *term* and asks for votes. A candidate needs a majority, so two leaders can
never be elected in the same term, even if the network splits.

**Why 3 nodes.** A majority of 3 is 2, so the cluster tolerates 1 failed node. A node cut off on its own
cannot reach a majority, so it cannot accept writes, which prevents two different versions of the data.

**Reads** are served from the local copy of whichever node you ask. On a follower this can be a few
milliseconds behind the leader (a deliberate trade-off for speed; reading through the leader would make
every read up to date).

**Self-healing.** Disks can silently return wrong data ("bit rot"). Checksums detect it; replication
makes it repairable:

```
 scrubber (every N s) ── verify CRC64 + CRC32 of each snapshot
        │
        ├─ all good ─────────────────────────────► healthy
        │
        └─ corrupt ─► write a fresh snapshot from memory
                      (memory = the replicated, agreed-on state) ─► delete bad file

 startup ── no snapshot passes its checksum
        └─► quarantine data dir ─► start empty ─► re-join (fresh) ─► leader sends full copy
```

## Project layout

```
cmd/server/          entry point: single-node or cluster mode, graceful shutdown, auto-join, startup self-heal
internal/cluster/    Raft node (start, join, apply, status), FSM, scrubber + failover and repair tests
internal/api/        HTTP handlers, leader forwarding, admin endpoints + tests
internal/store/      thread-safe key-value store + tests + benchmarks
internal/wal/        single-node write-ahead log: checksums, fsync, crash recovery + tests
internal/snapshot/   atomic, checksummed snapshots (used by both modes) + tests
```

## Testing

```bash
make test    # all tests, including the 3-node failover and scrubber tests (~8 s)
make race    # same, with Go's race detector
make bench   # benchmarks
```

## Benchmarks (single node)

Measured on an Intel Core i5-1335U, Go 1.27, WSL2:

| Operation          | Time per op | Allocations | Notes |
|--------------------|-------------|-------------|-------|
| Get                | 29 ns       | 0 per op    | shared read lock, no allocation |
| Put (memory only)  | 636 ns      | 1 per op    | exclusive lock |
| Put (with WAL)     | 2,565 ns    | 4 per op    | JSON encode + write + `fsync` |

On WSL2, `fsync` is unusually fast because the Linux disk is a virtual disk managed by Windows. On a
native Linux server with an SSD, an `fsync` typically takes 0.05–several ms, so the real cost is higher.

## Roadmap

- [x] **M1:** In-memory store, HTTP API, tests, benchmarks
- [x] **M2:** Write-ahead log: data survives restarts
- [x] **M3:** CRC32 checksums, atomic snapshots + log compaction
- [x] **M4:** Raft replication: 3 nodes, automatic leader failover
- [x] **M4.5:** Self-healing scrubber: detect local corruption and repair from a healthy replica
- [ ] **M5:** Docker + docker-compose cluster
- [ ] **M6:** Kubernetes deployment (StatefulSet)
- [ ] **M7:** Prometheus + Grafana monitoring, SLOs, ML-based failure prediction
- [ ] **M8:** Chaos tests, LLM-written incident reports, CI
- [ ] **M9:** Web control panel (live cluster view, kill-node demo)