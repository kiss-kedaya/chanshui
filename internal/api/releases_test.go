package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/history"
)

func TestReleasesEndpointFetchesLiveAndSupportsETag(t *testing.T) {
	hits := 0
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{
				"tag_name": "v0.1.103",
				"name": "掺水？ v0.1.103",
				"published_at": "2026-12-08T14:30:00Z",
				"html_url": "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.103",
				"body": "# v0.1.103\n\n- **Claude 深度体检升级**：新增思维链正文篡改绑定与假流式切片检测\n  - 内部实现细节不应展示\n- **首页体验升级**：新增实时更新日志时间轴\n"
			},
			{
				"tag_name": "v0.1.102-draft",
				"draft": true,
				"body": "- draft"
			}
		]`))
	}))
	defer gh.Close()

	store, err := history.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv, err := New(store, Options{AllowPrivate: true, ReleasesURL: gh.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	h := srv.Handler()
	req1 := httptest.NewRequest(http.MethodGet, "/api/releases", nil)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec1.Code, rec1.Body.String())
	}
	var payload ReleasesPayload
	if err := json.Unmarshal(rec1.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Source != "github" || len(payload.Releases) != 1 {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	rel := payload.Releases[0]
	if rel.Tag != "v0.1.103" || rel.Date != "2026-12-08" || len(rel.Items) != 2 {
		t.Fatalf("unexpected release item: %+v", rel)
	}
	if strings.Contains(strings.Join(rel.Items, " "), "内部实现细节") {
		t.Fatalf("nested sub-bullet leaked into compact items: %+v", rel.Items)
	}

	// Second request hits cache and honors If-None-Match -> 304 without calling GitHub again.
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("missing ETag header")
	}
	req2 := httptest.NewRequest(http.MethodGet, "/api/releases", nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d", rec2.Code)
	}
	if hits != 1 {
		t.Fatalf("expected 1 GitHub API fetch due to cache, got %d", hits)
	}
}

func TestReleasesEndpointFallsBackToBundledWhenGitHubUnavailable(t *testing.T) {
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer gh.Close()

	store, err := history.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	srv, err := New(store, Options{AllowPrivate: true, ReleasesURL: gh.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/releases", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 fallback, got %d", rec.Code)
	}
	var payload ReleasesPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Source != "bundled" || len(payload.Releases) < 10 {
		t.Fatalf("expected bundled fallback releases, got %+v", payload)
	}
}
