package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
)

func newForwardProxyServer(t *testing.T, label string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		outReq, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		for k, vals := range r.Header {
			for _, v := range vals {
				outReq.Header.Add(k, v)
			}
		}
		outReq.Header.Set("X-Proxy-Label", label)
		resp, err := http.DefaultTransport.RoundTrip(outReq)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTransportEmptyProxyPoolUsesDirect(t *testing.T) {
	t.Setenv("CHANSHUI_PROXY_POOL", "")
	var directHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		if got := r.Header.Get("X-Proxy-Label"); got != "" {
			t.Errorf("direct mode unexpectedly carried proxy header %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_01dir","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if len(s.proxyClients) != 0 {
		t.Fatalf("expected 0 proxy clients when env empty, got %d", len(s.proxyClients))
	}
	g, err := s.client(Request{BaseURL: up.URL, Key: "test-token", Model: "claude-opus-5-5", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	m, err := g.CallMessages(context.Background(), gateway.CallRequest{
		Model: "claude-opus-5-5", Prompt: "hi", MaxTokens: 8, TimeoutSeconds: 10,
	})
	if err != nil || m.Status != 200 {
		t.Fatalf("direct call failed: status=%d err=%v m.Err=%q", m.Status, err, m.Err)
	}
	if directHits.Load() != 1 {
		t.Fatalf("directHits = %d, want 1", directHits.Load())
	}
}

func TestTransportProxyPoolPerTaskStickyAndCrossTaskRoundRobin(t *testing.T) {
	var proxyAHits, proxyBHits atomic.Int32
	proxyA := newForwardProxyServer(t, "proxy-a", &proxyAHits)
	proxyB := newForwardProxyServer(t, "proxy-b", &proxyBHits)

	// Mix commas, semicolons, whitespace, and invalid entries to verify tolerant parsing.
	t.Setenv("CHANSHUI_PROXY_POOL", " ; "+proxyA.URL+" , , invalid://bad ; "+proxyB.URL+" ; ")

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		label := r.Header.Get("X-Proxy-Label")
		_, _ = w.Write([]byte(`{"id":"msg_01px","type":"message","role":"assistant","content":[{"type":"text","text":"` + label + `"}],"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":2}}`))
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if len(s.proxyClients) != 2 {
		t.Fatalf("expected 2 valid proxy clients, got %d", len(s.proxyClients))
	}

	req := Request{BaseURL: up.URL, Key: "test-token", Model: "claude-opus-5-5", Timeout: 10}
	callOnce := func(c gateway.Client) string {
		m, err := c.CallMessages(context.Background(), gateway.CallRequest{
			Model: "claude-opus-5-5", Prompt: "hi", MaxTokens: 8, TimeoutSeconds: 10,
		})
		if err != nil || m.Status != 200 {
			t.Fatalf("proxy call failed: status=%d err=%v m.Err=%q", m.Status, err, m.Err)
		}
		return strings.TrimSpace(m.Answer)
	}

	// Task 1: sticky on proxy-a across direct client + cloned sub-probe clients.
	g1, err := s.client(req)
	if err != nil {
		t.Fatal(err)
	}
	g1Clone := cloneClientIdentity(g1)
	if g1Clone.ClientDeviceID != g1.ClientDeviceID || g1Clone.ClientSessionID == g1.ClientSessionID {
		t.Fatalf("cloneClientIdentity must preserve DeviceID and rotate SessionID: orig=(%s,%s) clone=(%s,%s)",
			g1.ClientDeviceID, g1.ClientSessionID, g1Clone.ClientDeviceID, g1Clone.ClientSessionID)
	}
	for i, cli := range []gateway.Client{g1, g1Clone, cloneClientIdentity(g1)} {
		if got := callOnce(cli); got != "proxy-a" {
			t.Fatalf("task 1 call %d routed via %q, want proxy-a", i+1, got)
		}
	}

	// Task 2: rotates to proxy-b and stays sticky for all its calls.
	g2, err := s.client(req)
	if err != nil {
		t.Fatal(err)
	}
	for i, cli := range []gateway.Client{g2, cloneClientIdentity(g2), cloneClientIdentity(g2)} {
		if got := callOnce(cli); got != "proxy-b" {
			t.Fatalf("task 2 call %d routed via %q, want proxy-b", i+1, got)
		}
	}

	// Task 3: wraps around to proxy-a.
	g3, err := s.client(req)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if got := callOnce(g3); got != "proxy-a" {
			t.Fatalf("task 3 call %d routed via %q, want proxy-a", i+1, got)
		}
	}

	if proxyAHits.Load() != 5 || proxyBHits.Load() != 3 {
		t.Fatalf("proxy hits = (A:%d, B:%d), want (5, 3)", proxyAHits.Load(), proxyBHits.Load())
	}
}

func TestTransportProxyPoolBlocksRedirectsAndPrivateTargetsWhenHardened(t *testing.T) {
	var proxyHits atomic.Int32
	proxyA := newForwardProxyServer(t, "proxy-a", &proxyHits)
	t.Setenv("CHANSHUI_PROXY_POOL", proxyA.URL)

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	}))
	defer redir.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// AllowPrivate=true: redirect must still be blocked.
	sPermissive, err := New(db, Options{AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer sPermissive.Close()
	gPerm, err := sPermissive.client(Request{BaseURL: redir.URL, Key: "test-token", Model: "claude-opus-5-5", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gPerm.HTTP.Get(redir.URL); err == nil || !strings.Contains(err.Error(), "redirect blocked") {
		t.Fatalf("expected redirect blocked error, got %v", err)
	}

	// AllowPrivate=false: loopback target URL must still be rejected before hitting proxy.
	sHardened, err := New(db, Options{AllowPrivate: false})
	if err != nil {
		t.Fatal(err)
	}
	defer sHardened.Close()
	before := proxyHits.Load()
	gHard, err := sHardened.client(Request{BaseURL: redir.URL, Key: "test-token", Model: "claude-opus-5-5", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gHard.HTTP.Get(redir.URL); err == nil || !strings.Contains(err.Error(), "不允许访问") {
		t.Fatalf("expected SSRF private address block, got %v", err)
	}
	if proxyHits.Load() != before {
		t.Fatalf("SSRF guard should block before forwarding to proxy: before=%d after=%d", before, proxyHits.Load())
	}
}
