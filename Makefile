.PHONY: run test race bench build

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