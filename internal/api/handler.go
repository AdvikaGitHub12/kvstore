// Package api exposes the store over HTTP.
//
// Endpoints:
//
//	GET    /health      -> 200 "ok"
//	GET    /key/{key}   -> 200 {"key":"..","value":".."} or 404
//	PUT    /key/{key}   body {"value":".."} -> 204
//	DELETE /key/{key}   -> 204
package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

// Handler connects HTTP requests to the store.
type Handler struct {
	store *store.Store
}

// New returns an http.Handler with all routes registered.
func New(s *store.Store) http.Handler {
	h := &Handler{store: s}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", h.health)
	mux.HandleFunc("GET /key/{key}", h.get)
	mux.HandleFunc("PUT /key/{key}", h.put)
	mux.HandleFunc("DELETE /key/{key}", h.delete)

	return mux
}

type putRequest struct {
	Value string `json:"value"`
}

type getResponse struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	w.Write([]byte("ok"))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")

	value, err := h.store.Get(key)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "key not found")
		return
	}

	writeJSON(w, http.StatusOK, getResponse{Key: key, Value: value})
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")

	// Limit body size so a huge request can't use up all our memory.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1 MB

	var req putRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, `body must be JSON like {"value":"..."}`)
		return
	}

	if err := h.store.Put(key, req.Value); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save to disk")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request) {
	if err := h.store.Delete(r.PathValue("key")); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save to disk")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
