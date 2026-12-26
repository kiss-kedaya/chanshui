package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func TestHealthEndpointReflectsDBStatus(t *testing.T) {
	store, err := history.Open(filepath.Join(t.TempDir(), "health.db"))
	if err != nil {
		t.Fatalf("history.Open: %v", err)
	}
	srv, err := New(store, Options{AllowPrivate: true, Workers: 1, QueueSize: 4})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	t.Cleanup(func() {
		srv.Close()
		_ = store.Close()
	})

	h := srv.Handler()

	// Healthy DB -> HTTP 200 with status=ok and db_ok=true.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("healthy /api/health status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var okBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &okBody); err != nil {
		t.Fatalf("unmarshal ok body: %v", err)
	}
	if okBody["status"] != "ok" || okBody["db_ok"] != true {
		t.Fatalf("unexpected healthy body: %+v", okBody)
	}

	// Closed/unreachable DB -> HTTP 503 with status=degraded and db_ok=false.
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	recBad := httptest.NewRecorder()
	h.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if recBad.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded /api/health status = %d, want 503 (%s)", recBad.Code, recBad.Body.String())
	}
	var badBody map[string]any
	if err := json.Unmarshal(recBad.Body.Bytes(), &badBody); err != nil {
		t.Fatalf("unmarshal degraded body: %v", err)
	}
	if badBody["status"] != "degraded" || badBody["db_ok"] != false {
		t.Fatalf("unexpected degraded body: %+v", badBody)
	}
}
