package gptcheck

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func sseResponseCompleted(id, object, tier string, inTok, outTok, cachedTok, reasoningTok int, encryptedContent string) string {
	var b strings.Builder
	b.WriteString("event: response.created\n")
	b.WriteString(fmt.Sprintf(`data: {"type":"response.created","response":{"id":%q,"object":%q,"status":"in_progress","service_tier":%q}}`, id, object, tier))
	b.WriteString("\n\n")
	if encryptedContent != "" {
		b.WriteString("event: response.output_item.done\n")
		b.WriteString(fmt.Sprintf(`data: {"type":"response.output_item.done","item":{"id":"rs_01","type":"reasoning","encrypted_content":%q}}`, encryptedContent))
		b.WriteString("\n\n")
	}
	b.WriteString("event: response.output_text.delta\n")
	b.WriteString(`data: {"type":"response.output_text.delta","delta":"OK"}`)
	b.WriteString("\n\n")
	outputJSON := `[{"id":"msg_01","type":"message","content":[{"type":"output_text","text":"OK"}]}]`
	if encryptedContent != "" {
		outputJSON = fmt.Sprintf(`[{"id":"rs_01","type":"reasoning","encrypted_content":%q},{"id":"msg_01","type":"message","content":[{"type":"output_text","text":"OK"}]}]`, encryptedContent)
	}
	b.WriteString("event: response.completed\n")
	b.WriteString(fmt.Sprintf(
		`data: {"type":"response.completed","response":{"id":%q,"object":%q,"status":"completed","service_tier":%q,"output":%s,"usage":{"input_tokens":%d,"input_tokens_details":{"cached_tokens":%d},"output_tokens":%d,"output_tokens_details":{"reasoning_tokens":%d}}}}`,
		id, object, tier, outputJSON, inTok, cachedTok, outTok, reasoningTok,
	))
	b.WriteString("\n\n")
	return b.String()
}

func findCheck(t *testing.T, checks []Check, name string) Check {
	t.Helper()
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q not found in %+v", name, checks)
	return Check{}
}

func TestRunOfficial1PReasoningPassAndUsage(t *testing.T) {
	var reqCount atomic.Int32
	var active atomic.Int32
	var maxActive atomic.Int32
	var mu sync.Mutex
	var seenStreams []bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		reqCount.Add(1)
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		defer active.Add(-1)
		time.Sleep(10 * time.Millisecond)

		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		streamVal, _ := body["stream"].(bool)
		mu.Lock()
		seenStreams = append(seenStreams, streamVal)
		mu.Unlock()

		// Check 2: invalid temperature / top_p
		if temp, ok := body["temperature"].(float64); ok && temp > 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Invalid 'temperature': must be between 0 and 2"}}`))
			return
		}

		// Check 3: invalid reasoning.effort
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			if effort, _ := reasoning["effort"].(string); effort == "ultra_invalid_tier" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"Invalid value: 'ultra_invalid_tier'. Supported values are: 'low', 'medium', 'high'."}}`))
				return
			}
		}

		// Check 5: encrypted_reasoning
		if include, ok := body["include"].([]any); ok && len(include) > 0 {
			if store, hasStore := body["store"].(bool); !hasStore || store {
				t.Errorf("expected store=false on encrypted_reasoning probe, got %v", body["store"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte(sseResponseCompleted("resp_enc_001", "response", "default", 30, 28, 10, 18, "gAAAAABnEncryptedReasoningBlob12345")))
			return
		}

		// Check 1: responses_wire
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_wire_001", "response", "default", 20, 4, 5, 0, "")))
	}))
	defer srv.Close()

	usage := &gateway.UsageTracker{}
	c := gateway.Client{
		BaseURL: srv.URL,
		Key:     "test-key",
		HTTP:    srv.Client(),
		Usage:   usage,
	}

	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "official" {
		t.Fatalf("Status = %q, want official (summary=%q, checks=%+v)", v.Status, v.Summary, v.Checks)
	}
	if v.HardPassed != 3 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
	}
	if v.SoftlandDetected {
		t.Fatalf("SoftlandDetected = true, want false")
	}
	if v.ServiceTier != "default" {
		t.Fatalf("ServiceTier = %q, want default", v.ServiceTier)
	}
	if reqCount.Load() != 4 {
		t.Fatalf("request count = %d, want 4 (Check 4 must reuse Check 1)", reqCount.Load())
	}
	if maxActive.Load() > maxConcurrency {
		t.Fatalf("max concurrency = %d, want <= %d", maxActive.Load(), maxConcurrency)
	}
	for i, s := range seenStreams {
		if !s {
			t.Fatalf("request #%d did not set stream=true", i+1)
		}
	}

	for _, name := range []string{"responses_wire", "param_strictness", "reasoning_effort", "service_tier", "encrypted_reasoning"} {
		chk := findCheck(t, v.Checks, name)
		if !chk.Pass || chk.Skipped {
			t.Errorf("check %q = %+v, want pass=true skipped=false", name, chk)
		}
	}
	if !findCheck(t, v.Checks, "service_tier").Soft {
		t.Errorf("service_tier should be Soft=true")
	}
	if !findCheck(t, v.Checks, "encrypted_reasoning").Soft {
		t.Errorf("encrypted_reasoning should be Soft=true")
	}

	// Verify UsageTracker accounted for all 4 HTTP calls without double-counting cached tokens.
	// Check 1: in=20 (cached=5 -> billable 15), out=4
	// Check 5: in=30 (cached=10 -> billable 20), out=28
	// Checks 2 & 3: HTTP 400 -> 0 tokens, +2 requests
	snap := usage.Snapshot()
	if snap.Requests != 4 || snap.InputTokens != 35 || snap.OutputTokens != 32 || snap.CacheReadTokens != 15 {
		t.Fatalf("usage snapshot = %+v, want req=4 in=35 out=32 cacheRead=15", snap)
	}
}

func TestRunOfficial1PIncompleteAndSoftChecksDoNotPenalize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unsupported parameter: temperature"}}`))
			return
		}
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			if reasoning["effort"] == "ultra_invalid_tier" {
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid effort"}}`))
				return
			}
		}
		if _, ok := body["include"]; ok {
			// Org doesn't support encrypted_content -> soft check fails without hurting official verdict
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"encrypted_content not enabled for org"}}`))
			return
		}
		// Official reasoning model hitting max_output_tokens=16 emits response.incomplete & no service_tier
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.created\n" +
			`data: {"type":"response.created","response":{"id":"resp_inc_99","object":"response","status":"in_progress"}}` + "\n\n" +
			"event: response.incomplete\n" +
			`data: {"type":"response.incomplete","response":{"id":"resp_inc_99","object":"response","status":"incomplete","usage":{"input_tokens":14,"output_tokens":16}}}` + "\n\n"))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL + "/v1", Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "o3", 10)
	if v.Status != "official" {
		t.Fatalf("Status = %q, want official (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 3 || v.HardTotal != 3 {
		t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
	}
	if tier := findCheck(t, v.Checks, "service_tier"); !tier.Soft || tier.Pass {
		t.Errorf("service_tier = %+v, want soft=true pass=false", tier)
	}
	if enc := findCheck(t, v.Checks, "encrypted_reasoning"); !enc.Soft || enc.Pass {
		t.Errorf("encrypted_reasoning = %+v, want soft=true pass=false", enc)
	}
}

func TestRunSoftlandParamStrictness200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if reasoning, ok := body["reasoning"].(map[string]any); ok && reasoning["effort"] == "ultra_invalid_tier" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad effort"}}`))
			return
		}
		// Soft-landing relay returns HTTP 200 even for temperature=99, top_p=5!
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_soft_01", "response", "default", 15, 3, 0, 0, "")))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5", 10)
	if !v.SoftlandDetected {
		t.Fatalf("SoftlandDetected = false, want true")
	}
	if v.Status != "unofficial" {
		t.Fatalf("Status = %q, want unofficial", v.Status)
	}
	strict := findCheck(t, v.Checks, "param_strictness")
	if strict.Pass || strict.Skipped || strict.Status != 200 {
		t.Fatalf("param_strictness = %+v, want pass=false skipped=false status=200", strict)
	}
}

func TestRunSoftlandReasoningEffort200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid temperature"}}`))
			return
		}
		// Silently ignores invalid reasoning.effort and returns HTTP 200!
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("resp_effort_soft", "response", "flex", 15, 5, 0, 0, "")))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-6-pro", 10)
	if !v.SoftlandDetected {
		t.Fatalf("SoftlandDetected = false, want true")
	}
	if v.Status != "unofficial" {
		t.Fatalf("Status = %q, want unofficial", v.Status)
	}
	eff := findCheck(t, v.Checks, "reasoning_effort")
	if eff.Pass || eff.Skipped || eff.Status != 200 {
		t.Fatalf("reasoning_effort = %+v, want pass=false skipped=false status=200", eff)
	}
}

func TestRunChatOnly404And405SkipVsOpenAIModeFail(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		t.Run(fmt.Sprintf("auto_mode_HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "auto", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unknown" {
				t.Fatalf("Status = %q, want unknown", v.Status)
			}
			if v.HardTotal != 0 || v.HardPassed != 0 {
				t.Fatalf("Hard = %d/%d, want 0/0", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 1 {
				t.Fatalf("hits = %d, want 1 (dependent checks should short-circuit)", hits.Load())
			}
			wire := findCheck(t, v.Checks, "responses_wire")
			if !wire.Skipped || !strings.Contains(wire.Detail, "上游未开放 /v1/responses 端点") {
				t.Fatalf("responses_wire = %+v, want skipped with clear detail", wire)
			}
		})

		t.Run(fmt.Sprintf("openai_mode_HTTP_%d", status), func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "openai", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unofficial" {
				t.Fatalf("Status = %q, want unofficial", v.Status)
			}
			if v.HardTotal != 1 || v.HardPassed != 0 {
				t.Fatalf("Hard = %d/%d, want 0/1", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 1 {
				t.Fatalf("hits = %d, want 1", hits.Load())
			}
			wire := findCheck(t, v.Checks, "responses_wire")
			if wire.Skipped || wire.Pass {
				t.Fatalf("responses_wire = %+v, want pass=false skipped=false in openai mode", wire)
			}
		})
	}
}

func TestRunChatModeSkipsWithoutNetwork(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", Mode: "chat", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "unknown" {
		t.Fatalf("Status = %q, want unknown", v.Status)
	}
	if v.HardTotal != 0 || hits.Load() != 0 {
		t.Fatalf("HardTotal=%d hits=%d, want 0/0", v.HardTotal, hits.Load())
	}
	if len(v.Checks) != 5 {
		t.Fatalf("len(Checks) = %d, want 5", len(v.Checks))
	}
	for _, chk := range v.Checks {
		if !chk.Skipped {
			t.Errorf("check %q not skipped in chat mode: %+v", chk.Name, chk)
		}
	}
}

func TestRunTransient429And503AndRateLimit400Skip(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "429_rate_limit", status: http.StatusTooManyRequests, body: `{"error":{"message":"rate limit exceeded"}}`},
		{name: "503_outage", status: http.StatusServiceUnavailable, body: `service unavailable`},
		{name: "408_timeout", status: http.StatusRequestTimeout, body: `request timeout`},
		{name: "401_unauthorized", status: http.StatusUnauthorized, body: `{"error":{"message":"invalid api key"}}`},
		{name: "400_rate_limit_text", status: http.StatusBadRequest, body: `{"error":{"message":"Too many concurrent requests, please slow down"}}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
			v := Run(context.Background(), c, "gpt-5.4", 10)
			if v.Status != "unknown" {
				t.Fatalf("Status = %q, want unknown (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardTotal != 0 || v.SoftlandDetected {
				t.Fatalf("HardTotal=%d Softland=%v, want 0/false", v.HardTotal, v.SoftlandDetected)
			}
			for _, chk := range v.Checks {
				if !chk.Skipped {
					t.Errorf("check %q was not skipped: %+v", chk.Name, chk)
				}
			}
		})
	}
}

func TestRunCodexAndGPT6ReasoningAndMimicHeaders(t *testing.T) {
	const fixedSession = "11111111-2222-4333-8444-555555555555"

	for _, model := range []string{"codex-mini-latest", "gpt-6", "openai/gpt-5-codex", "o4-mini"} {
		t.Run(model, func(t *testing.T) {
			var checkedHeaders atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("User-Agent"); got != gateway.DefaultCodexUA {
					t.Errorf("User-Agent = %q, want %q", got, gateway.DefaultCodexUA)
				}
				if got := r.Header.Get("originator"); got != gateway.DefaultCodexOriginator {
					t.Errorf("originator = %q, want %q", got, gateway.DefaultCodexOriginator)
				}
				if got := r.Header.Get("version"); got != gateway.DefaultCodexCLIVersion {
					t.Errorf("version = %q, want %q", got, gateway.DefaultCodexCLIVersion)
				}
				if got := r.Header.Get("OpenAI-Beta"); got != "responses=experimental" {
					t.Errorf("OpenAI-Beta = %q, want responses=experimental", got)
				}
				if got := r.Header.Get("X-Codex-Window-ID"); got != fixedSession {
					t.Errorf("X-Codex-Window-ID = %q, want %q", got, fixedSession)
				}
				if got := r.Header.Get("session_id"); got != fixedSession {
					t.Errorf("session_id = %q, want %q", got, fixedSession)
				}
				checkedHeaders.Add(1)

				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if _, ok := body["temperature"]; ok {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"temperature not supported"}}`))
					return
				}
				if reasoning, ok := body["reasoning"].(map[string]any); ok && reasoning["effort"] == "ultra_invalid_tier" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"invalid reasoning.effort"}}`))
					return
				}
				if _, ok := body["include"]; ok {
					// Pass via reasoning_tokens > 0 even without encrypted_content
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_enc", "response", "priority", 25, 32, 0, 24, "")))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_codex_wire", "response", "priority", 18, 6, 0, 0, "")))
			}))
			defer srv.Close()

			c := gateway.Client{
				BaseURL:         srv.URL,
				Key:             "test-key",
				HTTP:            srv.Client(),
				CodexCLIMimic:   true,
				ClientSessionID: fixedSession,
			}
			v := Run(context.Background(), c, model, 10)
			if v.Status != "official" {
				t.Fatalf("Status = %q, want official (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardPassed != 3 || v.HardTotal != 3 {
				t.Fatalf("Hard = %d/%d, want 3/3", v.HardPassed, v.HardTotal)
			}
			if v.ServiceTier != "priority" {
				t.Fatalf("ServiceTier = %q, want priority", v.ServiceTier)
			}
			if checkedHeaders.Load() != 4 {
				t.Fatalf("checkedHeaders = %d, want 4", checkedHeaders.Load())
			}
			if eff := findCheck(t, v.Checks, "reasoning_effort"); eff.Skipped || !eff.Pass {
				t.Errorf("reasoning_effort = %+v, want pass=true skipped=false", eff)
			}
			if enc := findCheck(t, v.Checks, "encrypted_reasoning"); enc.Skipped || !enc.Pass {
				t.Errorf("encrypted_reasoning = %+v, want pass=true skipped=false", enc)
			}
		})
	}
}

func TestRunNonReasoningGPT4ModelsSkipReasoningChecks(t *testing.T) {
	for _, model := range []string{"gpt-4o", "gpt-4.1", "gpt-4.5-preview"} {
		t.Run(model, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				if _, ok := body["reasoning"]; ok {
					t.Errorf("reasoning probe should not be sent for non-reasoning model %s", model)
				}
				if _, ok := body["temperature"]; ok {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"message":"temperature out of range"}}`))
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = w.Write([]byte(sseResponseCompleted("resp_4o_001", "response", "scale", 12, 3, 0, 0, "")))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
			v := Run(context.Background(), c, model, 10)
			if v.Status != "official" {
				t.Fatalf("Status = %q, want official (checks=%+v)", v.Status, v.Checks)
			}
			if v.HardPassed != 2 || v.HardTotal != 2 {
				t.Fatalf("Hard = %d/%d, want 2/2", v.HardPassed, v.HardTotal)
			}
			if hits.Load() != 2 {
				t.Fatalf("hits = %d, want 2 (only Check 1 + Check 2)", hits.Load())
			}
			if v.ServiceTier != "scale" {
				t.Fatalf("ServiceTier = %q, want scale", v.ServiceTier)
			}
			if eff := findCheck(t, v.Checks, "reasoning_effort"); !eff.Skipped {
				t.Errorf("reasoning_effort should be skipped for %s: %+v", model, eff)
			}
			if enc := findCheck(t, v.Checks, "encrypted_reasoning"); !enc.Skipped || !enc.Soft {
				t.Errorf("encrypted_reasoning should be skipped+soft for %s: %+v", model, enc)
			}
		})
	}
}

func TestRunSuspiciousWhenWireMalformedButStrictPasses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid temperature from https://secret-relay.example.com/v1"}}`))
			return
		}
		// Fake relay returns chat-completion style ID & missing object="response"
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseResponseCompleted("chatcmpl-fake-123", "chat.completion", "", 10, 2, 0, 0, "")))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-4o", 10)
	if v.Status != "suspicious" {
		t.Fatalf("Status = %q, want suspicious (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 1 || v.HardTotal != 2 {
		t.Fatalf("Hard = %d/%d, want 1/2", v.HardPassed, v.HardTotal)
	}
	if wire := findCheck(t, v.Checks, "responses_wire"); wire.Pass || wire.Skipped {
		t.Fatalf("responses_wire = %+v, want fail", wire)
	}
	// Verify upstream host redaction in error details.
	strict := findCheck(t, v.Checks, "param_strictness")
	if strings.Contains(strict.Detail, "secret-relay.example.com") {
		t.Fatalf("upstream host leaked in detail: %q", strict.Detail)
	}
}

func TestRunUnofficialWhenAllHardFailWithoutSoftland(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			_, _ = w.Write([]byte(`bad media`))
			return
		}
		// Non-SSE plain JSON returned despite stream:true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"fake_1","object":"text_completion"}`))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-4o", 10)
	if v.Status != "unofficial" {
		t.Fatalf("Status = %q, want unofficial (checks=%+v)", v.Status, v.Checks)
	}
	if v.HardPassed != 0 || v.HardTotal != 2 {
		t.Fatalf("Hard = %d/%d, want 0/2", v.HardPassed, v.HardTotal)
	}
}

func TestRunEncryptedReasoningSkippedWhenWireFails(t *testing.T) {
	var sawInclude atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["include"]; ok {
			sawInclude.Store(true)
		}
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if reasoning, ok := body["reasoning"].(map[string]any); ok && reasoning["effort"] == "ultra_invalid_tier" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"bad","object":"wrong"}`))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if sawInclude.Load() {
		t.Fatalf("encrypted_reasoning probe should not run when responses_wire failed")
	}
	if enc := findCheck(t, v.Checks, "encrypted_reasoning"); !enc.Skipped || !enc.Soft {
		t.Fatalf("encrypted_reasoning = %+v, want skipped+soft", enc)
	}
	if v.Status != "suspicious" || v.HardPassed != 2 || v.HardTotal != 3 {
		t.Fatalf("Status=%q Hard=%d/%d, want suspicious 2/3", v.Status, v.HardPassed, v.HardTotal)
	}
}

func TestRunInlineSSETransientErrorSkipsCleanly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.failed\n" +
			`data: {"type":"response.failed","response":{"id":"resp_fail_1","object":"response","error":{"code":"rate_limit_exceeded","message":"Rate limit reached"}}}` + "\n\n"))
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client()}
	v := Run(context.Background(), c, "gpt-5.4", 10)
	if v.Status != "unknown" || v.SoftlandDetected || v.HardTotal != 0 {
		t.Fatalf("Status=%q Softland=%v HardTotal=%d, want unknown/false/0 (checks=%+v)", v.Status, v.SoftlandDetected, v.HardTotal, v.Checks)
	}
}

func TestIsReasoningModel(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		{"gpt-5", true},
		{"gpt-5.4", true},
		{"gpt-5-codex", true},
		{"gpt-6", true},
		{"gpt-6-mini", true},
		{"o1", true},
		{"o1-pro", true},
		{"o3", true},
		{"o3-mini", true},
		{"o4-mini", true},
		{"codex-mini-latest", true},
		{"openai/gpt-5.4", true},
		{"Pro/openai/o3-mini", true},
		{"gpt-4o", false},
		{"gpt-4o-mini", false},
		{"gpt-4.1", false},
		{"gpt-4.1-mini", false},
		{"gpt-4.5", false},
		{"gpt-4.5-preview", false},
	}
	for _, tc := range cases {
		if got := isReasoningModel(tc.model); got != tc.want {
			t.Errorf("isReasoningModel(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}
