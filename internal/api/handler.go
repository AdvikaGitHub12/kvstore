// Package api exposes the store over HTTP.
//
// Endpoints:
//
//	GET    /health      -> 200 "ok"
//	GET    /key/{key}   -> 200 {"key":"..","value":".."} or 404
//	PUT    /key/{key}   body {"value":".."} -> 204
//	DELETE /key/{key}   -> 204
//
// In cluster mode, also:
//
//	GET    /status          -> this node's view of the cluster
//	POST   /join            body {"id":"..","raft":"..","http":"..","fresh":false} -> 204
//	POST   /admin/snapshot  -> take a Raft snapshot now
//	POST   /admin/scrub     -> run the scrubber now and return its report
//
// Writes sent to a follower are forwarded to the leader automatically.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/AdvikaGitHub12/kvstore/internal/cluster"
	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

// Backend is anything that can store keys: a single-node *store.Store
// or a replicated *cluster.Node.
type Backend interface {
	Get(key string) (string, error)
	Put(key, value string) error
	Delete(key string) error
}

// Cluster is the extra behaviour a replicated backend has.
type Cluster interface {
	IsLeader() bool
	LeaderHTTP() (string, error)
	Join(id, raftAddr, httpAddr string, fresh bool) error
	Status() any
	Snapshot() error
	Scrub() cluster.ScrubReport
}

// Handler connects HTTP requests to the backend.
type Handler struct {
	backend Backend
	cluster Cluster // nil in single-node mode
}

// New returns an http.Handler with all routes registered.
func New(b Backend) http.Handler {
	h := &Handler{backend: b}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("GET /key/{key}", h.get)
	mux.HandleFunc("PUT /key/{key}", h.put)
	mux.HandleFunc("DELETE /key/{key}", h.delete)

	// If the backend is also a cluster, add the cluster endpoints.
	if c, ok := b.(Cluster); ok {
		h.cluster = c
		mux.HandleFunc("GET /status", h.status)
		mux.HandleFunc("POST /join", h.join)
		mux.HandleFunc("POST /admin/snapshot", h.snapshot)
		mux.HandleFunc("POST /admin/scrub", h.scrub)
	}

	return mux
}

type putRequest struct {
	Value string `json:"value"`
}

type getResponse struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type joinRequest struct {
	ID    string `json:"id"`
	Raft  string `json:"raft"`
	HTTP  string `json:"http"`
	Fresh bool   `json:"fresh"` // the node lost its data and is re-syncing
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok"))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !validKey(w, key) {
		return
	}

	value, err := h.backend.Get(key)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}

	writeJSON(w, http.StatusOK, getResponse{Key: key, Value: value})
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !validKey(w, key) || h.forwardToLeader(w, r) {
		return
	}

	// Limit body size so a huge request can't use up all our memory.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MB

	var req putRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, `body must be JSON like {"value":"..."}`)
		return
	}

	if err := h.backend.Put(key, req.Value); err != nil {
		writeWriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	if !validKey(w, key) || h.forwardToLeader(w, r) {
		return
	}
	if err := h.backend.Delete(key); err != nil {
		writeWriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.cluster.Status())
}

func (h *Handler) join(w http.ResponseWriter, r *http.Request) {
	if h.forwardToLeader(w, r) {
		return
	}
	var req joinRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" || req.Raft == "" || req.HTTP == "" {
		writeError(w, http.StatusBadRequest, `body must be JSON like {"id":"..","raft":"..","http":".."}`)
		return
	}
	if err := h.cluster.Join(req.ID, req.Raft, req.HTTP, req.Fresh); err != nil {
		writeWriteError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// snapshot runs on THIS node (every node keeps its own snapshots).
func (h *Handler) snapshot(w http.ResponseWriter, r *http.Request) {
	if err := h.cluster.Snapshot(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// scrub runs on THIS node and returns what it found.
func (h *Handler) scrub(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.cluster.Scrub())
}

// forwardToLeader sends the request on to the leader if this node is a
// follower. It returns true if the request was handled here.
func (h *Handler) forwardToLeader(w http.ResponseWriter, r *http.Request) bool {
	if h.cluster == nil || h.cluster.IsLeader() {
		return false // single node, or we are the leader: handle it ourselves
	}
	// Forward at most once, so two confused nodes can't bounce a request forever.
	if r.Header.Get("X-Forwarded-By-Kvstore") != "" {
		writeError(w, http.StatusServiceUnavailable, "leader changed, please retry")
		return true
	}
	leader, err := h.cluster.LeaderHTTP()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error()+", please retry")
		return true
	}
	u, err := url.Parse(leader)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "bad leader address")
		return true
	}
	r.Header.Set("X-Forwarded-By-Kvstore", "1")
	httputil.NewSingleHostReverseProxy(u).ServeHTTP(w, r)
	return true
}

// validKey rejects keys starting with "_", which the cluster uses internally.
func validKey(w http.ResponseWriter, key string) bool {
	if strings.HasPrefix(key, "_") {
		writeError(w, http.StatusBadRequest, `keys starting with "_" are reserved`)
		return false
	}
	return true
}

// writeWriteError turns a failed write into the right status code.
func writeWriteError(w http.ResponseWriter, err error) {
	if errors.Is(err, cluster.ErrNotLeader) {
		writeError(w, http.StatusServiceUnavailable, "leader changed, please retry")
		return
	}
	writeError(w, http.StatusInternalServerError, "could not save the write")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
