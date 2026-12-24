package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/AdvikaGitHub12/kvstore/internal/store"
)

// do sends a fake HTTP request to the handler and returns the response.
func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPutThenGet(t *testing.T) {
	h := New(store.New())

	if rec := do(t, h, "PUT", "/key/city", `{"value":"pune"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, want 204", rec.Code)
	}

	rec := do(t, h, "GET", "/key/city", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"value":"pune"`) {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestGetMissingReturns404(t *testing.T) {
	h := New(store.New())
	if rec := do(t, h, "GET", "/key/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestBadJSONReturns400(t *testing.T) {
	h := New(store.New())
	if rec := do(t, h, "PUT", "/key/x", `not json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestDelete(t *testing.T) {
	h := New(store.New())
	do(t, h, "PUT", "/key/x", `{"value":"1"}`)

	if rec := do(t, h, "DELETE", "/key/x", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rec.Code)
	}
	if rec := do(t, h, "GET", "/key/x", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("key still exists after DELETE")
	}
}

func TestHealth(t *testing.T) {
	h := New(store.New())
	if rec := do(t, h, "GET", "/health", ""); rec.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", rec.Code)
	}
}

func TestReservedKeyReturns400(t *testing.T) {
	h := New(store.New())
	if rec := do(t, h, "PUT", "/key/_nodes", `{"value":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestNoClusterEndpointsInSingleNodeMode(t *testing.T) {
	h := New(store.New())
	if rec := do(t, h, "GET", "/status", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}
