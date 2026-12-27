# ---- Stage 1: build the binary ----
FROM golang:1.27-alpine AS build
WORKDIR /src

# Download dependencies first, so Docker can cache this step.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO_ENABLED=0 makes a static binary that runs on any Linux.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /kvstore ./cmd/server

# ---- Stage 2: a small image with just the binary ----
FROM alpine:3.22
RUN adduser -D -u 10001 kv && mkdir /data && chown kv /data
COPY --from=build /kvstore /usr/local/bin/kvstore
USER kv
VOLUME /data
EXPOSE 8080 9000
HEALTHCHECK --interval=5s --timeout=2s --retries=3 \
  CMD wget -qO- http://localhost:8080/health || exit 1
ENTRYPOINT ["kvstore"]