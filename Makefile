.PHONY: run test race bench build node1 node2 node3 clean up down reset ps logs

run:
	go run ./cmd/server -addr :8080

test:
	go test ./...

race:
	go test -race ./...

bench:
	go test -bench=. -benchmem ./internal/store

build:
	go build -o bin/kvstore ./cmd/server

# 3-node Raft cluster: run each one in its own terminal.
node1:
	go run ./cmd/server -id node1 -addr :8081 -raft localhost:9081 -bootstrap -scrub-every 10s

node2:
	go run ./cmd/server -id node2 -addr :8082 -raft localhost:9082 -join http://localhost:8081 -scrub-every 10s

node3:
	go run ./cmd/server -id node3 -addr :8083 -raft localhost:9083 -join http://localhost:8081 -scrub-every 10s

clean:
	rm -rf data bin

# Docker cluster (Milestone 5): all 3 nodes with one command.
up:
	docker compose up --build -d

down:
	docker compose down

reset:
	docker compose down -v

ps:
	docker compose ps

logs:
	docker compose logs -f