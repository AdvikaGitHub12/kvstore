# kvstore

A self-healing, distributed key-value store written in Go.

> **Status:** Milestone 5 complete: 3-node Raft cluster with automatic failover and a self-healing scrubber, packaged as a 26 MB Docker image and started with one command.

## Features (so far)

**Replication (Raft)**
- 3-node cluster using [`hashicorp/raft`](https://github.com/hashicorp/raft): one leader, two followers
- A write is acknowledged only after a **majority** of nodes has it on disk
- **Automatic failover:** if the leader dies, the others elect a new one in about 1–2 seconds; no data is lost and writes keep working
- **Catch-up:** a node that was down receives the writes it missed when it comes back
- **Leader forwarding:** writes (and join requests) sent to any node are forwarded to the current leader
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

**Deployment (Docker)**
- **Multi-stage Dockerfile:** builds in a Go image, ships only the static binary on Alpine (**26 MB** image)
- Runs as a **non-root** user, with a Docker **health check** on `/health`
- **docker-compose:** 3 nodes, a private network where nodes find each other by name, one **named volume** per node so data survives restarts
- node2 and node3 start only once node1 is **healthy**
- Nodes are addressed by **hostname**, not IP, so a container that restarts with a new IP rejoins correctly
- `SIGTERM` from `docker stop` triggers a graceful shutdown

**Operations**
- REST-style HTTP API plus `/status`, `/health` and admin endpoints
- Correct status codes: `400` bad input, `404` missing key, `500` write failed, `503` no leader / leader changed (retry)
- Request size limits and timeouts
- Tests: unit, HTTP, WAL recovery, corruption, snapshots, 3-node **failover**, and **scrubber repair**, all under Go's race detector

## Quick start: Docker (recommended)

Requires Docker with Compose.

```bash
make up      # build the image and start node1, node2, node3 in the background
make ps      # all three should be "Up (healthy)"
```

```bash
curl localhost:8081/status
# {"id":"node1","state":"Leader","leader":"node1","term":"2",...,"members":["node1","node2","node3"]}

curl -X PUT localhost:8082/key/city -d '{"value":"pune"}'   # sent to a follower, forwarded to the leader
curl localhost:8083/key/city                               # {"key":"city","value":"pune"}  on every node
```

| Command      | What it does |
|--------------|--------------|
| `make up`    | Build the image and start the cluster |
| `make ps`    | Show the containers and their health |
| `make logs`  | Follow the logs of all nodes (Ctrl+C stops following, not the nodes) |
| `make down`  | Stop and remove the containers, **keep the data** |
| `make reset` | Stop the containers and **delete the data** volumes |

### Failover demo

```bash
docker stop node1                   # kill the leader
curl localhost:8082/status          # "leader":"node2" (or node3), "term":"3"  <- new election
curl localhost:8083/key/city        # {"key":"city","value":"pune"}            <- no data lost
curl -X PUT localhost:8083/key/role -d '{"value":"sre"}'                       # writes still work (2 of 3)

docker start node1                  # bring it back
curl localhost:8081/key/role        # {"key":"role","value":"sre"}             <- caught up
curl localhost:8081/status          # "state":"Follower","leader":"node2"
```

### Self-healing demo: corrupt a node's disk

```bash
curl -X POST localhost:8083/admin/snapshot      # node3 writes a snapshot now
docker stop node3
# silently corrupt every snapshot in node3's volume:
docker run --rm -v kvstore_node3-data:/data alpine \
  sh -c "sed -i 's/pune/puna/' /data/node/snapshots/*/state.bin"
docker start node3
docker logs node3 2>&1 | grep -E "CRC|SELF-HEAL|joined"
#   raft: failed to open snapshot ... error="CRC mismatch"
#   SELF-HEAL: local data is corrupt; moved it to /data/node.corrupt-... and re-syncing from the cluster
#   joined the cluster via http://node1:8080
curl localhost:8083/key/city                    # {"key":"city","value":"pune"}   <- healed from the other nodes
```

The scrubber also repairs corruption **while a node is running** (it checks every 10 s in this setup):

```bash
curl -X POST localhost:8082/admin/snapshot
docker run --rm -v kvstore_node2-data:/data alpine \
  sh -c "sed -i 's/pune/puna/' /data/node/snapshots/*/state.bin"
docker logs node2 2>&1 | grep scrubber
#   scrubber: snapshot ... is CORRUPT: CRC mismatch
#   scrubber: repaired 1 corrupt snapshot(s) from the replicated state
```

## Quick start: without Docker

Requires Go 1.22+. Run each node in its own terminal:

```bash
make clean   # optional: start from an empty cluster
make node1   # http :8081, raft :9081, starts a new cluster
make node2   # http :8082, raft :9082, joins node1
make node3   # http :8083, raft :9083, joins node1
```

The same demos work; stop a node with Ctrl+C, and its data is in `data/node1`, `data/node2`, `data/node3`.

Without `-id`, the server runs as a single node with its own write-ahead log (Milestones 1–3): `make run`.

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

**In Docker.** Each node is a container on a private network, listening on HTTP 8080 and Raft 9000 and
reaching the others as `node1:9000`, `node2:9000`, `node3:9000`. Your computer reaches them on ports
8081–8083. Each node's Raft log and snapshots live in its own named volume (`/data/node`), so
`docker stop`, `docker start` and `make down` / `make up` keep the data.

## Project layout

```
cmd/server/          entry point: single-node or cluster mode, graceful shutdown, auto-join, startup self-heal
internal/cluster/    Raft node (start, join, apply, status), FSM, scrubber + failover and repair tests
internal/api/        HTTP handlers, leader forwarding, admin endpoints + tests
internal/store/      thread-safe key-value store + tests + benchmarks
internal/wal/        single-node write-ahead log: checksums, fsync, crash recovery + tests
internal/snapshot/   atomic, checksummed snapshots (used by both modes) + tests
Dockerfile           multi-stage build: Go builder -> 26 MB Alpine image, non-root, health check
docker-compose.yml   3-node cluster with named volumes and health-gated startup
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
- [x] **M5:** Docker image + docker-compose cluster
- [ ] **M6:** Kubernetes deployment (StatefulSet)
- [ ] **M7:** Prometheus + Grafana monitoring, SLOs, ML-based failure prediction
- [ ] **M8:** Chaos tests, LLM-written incident reports, CI
- [ ] **M9:** Web control panel (live cluster view, kill-node demo)