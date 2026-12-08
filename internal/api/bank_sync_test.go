package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestIsAllowedSyncHost(t *testing.T) {
	allowed := []string{
		"api.github.com",
		"API.GITHUB.COM",
		"raw.githubusercontent.com",
		"github.com",
		" raw.githubusercontent.com ",
	}
	for _, host := range allowed {
		if !isAllowedSyncHost(host) {
			t.Fatalf("expected %q to be allowed", host)
		}
	}
	blocked := []string{
		"",
		"127.0.0.1",
		"localhost",
		"api.github.com.evil.example",
		"evil.example.com",
		"objects.githubusercontent.com",
	}
	for _, host := range blocked {
		if isAllowedSyncHost(host) {
			t.Fatalf("expected %q to be blocked", host)
		}
	}
}

func TestCheckSyncRedirect(t *testing.T) {
	makeReq := func(rawURL string) *http.Request {
		u, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	if err := checkSyncRedirect(makeReq("https://raw.githubusercontent.com/Ikaleio/lm-detector/abc/data/unified_bank.json"), make([]*http.Request, 1)); err != nil {
		t.Fatalf("expected HTTPS GitHub redirect allowed, got %v", err)
	}
	if err := checkSyncRedirect(makeReq("http://raw.githubusercontent.com/Ikaleio/lm-detector/abc/data/unified_bank.json"), make([]*http.Request, 1)); err == nil {
		t.Fatal("expected HTTP downgrade redirect to be blocked")
	}
	if err := checkSyncRedirect(makeReq("https://evil.example.com/bank.json"), make([]*http.Request, 1)); err == nil {
		t.Fatal("expected non-GitHub host redirect to be blocked")
	}
	if err := checkSyncRedirect(makeReq("https://api.github.com/repos/x/y"), make([]*http.Request, 5)); err == nil {
		t.Fatal("expected >=5 redirects to be blocked")
	}
}

func TestFetchSyncJSONHandlesOver16MiBPayload(t *testing.T) {
	const padLen = (17 << 20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "application/json" {
			t.Errorf("unexpected Accept header: %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"built_at":"2026-12-08T16:48:54Z","pad":"`))
		chunk := []byte(strings.Repeat("a", 64*1024))
		for rem := padLen; rem > 0; {
			n := len(chunk)
			if rem < n {
				n = rem
			}
			_, _ = w.Write(chunk[:n])
			rem -= n
		}
		_, _ = w.Write([]byte(`"}`))
	}))
	defer srv.Close()

	var out struct {
		BuiltAt string `json:"built_at"`
	}
	if err := fetchSyncJSON(context.Background(), srv.Client(), srv.URL, &out); err != nil {
		t.Fatalf("expected >16 MiB payload to succeed, got: %v", err)
	}
	if out.BuiltAt != "2026-12-08T16:48:54Z" {
		t.Fatalf("unexpected built_at: %q", out.BuiltAt)
	}
}

func TestFetchSyncJSONRejectsOversizePayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":"` + strings.Repeat("x", 2048) + `"}`))
	}))
	defer srv.Close()

	var out map[string]any
	err := fetchSyncJSONWithLimit(context.Background(), srv.Client(), srv.URL, 1024, &out)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected explicit oversize error, got: %v", err)
	}
}

func TestFetchSyncJSONRejectsNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	var out map[string]any
	err := fetchSyncJSON(context.Background(), srv.Client(), srv.URL, &out)
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("expected HTTP 502 error, got: %v", err)
	}
}
