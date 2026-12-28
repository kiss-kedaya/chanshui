package stealthsession

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func writeClaudeJSON(w http.ResponseWriter, id, model, think, sig, text string, inTok, cacheRead, cacheWrite, outTok int) {
	w.Header().Set("Content-Type", "application/json")
	content := []any{}
	if think != "" || sig != "" {
		content = append(content, map[string]any{
			"type":      "thinking",
			"thinking":  think,
			"signature": sig,
		})
	}
	content = append(content, map[string]any{
		"type": "text",
		"text": text,
	})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":          id,
		"type":        "message",
		"role":        "assistant",
		"model":       model,
		"content":     content,
		"stop_reason": "end_turn",
		"usage": map[string]any{
			"input_tokens":                inTok,
			"output_tokens":               outTok,
			"cache_read_input_tokens":     cacheRead,
			"cache_creation_input_tokens": cacheWrite,
		},
	})
}

func TestStealthHonestSticky1PAndCapPoolModel(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			MaxTokens int               `json:"max_tokens"`
			Messages  []json.RawMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch n {
		case 1:
			if len(body.Messages) != 1 {
				t.Errorf("turn 1 expected 1 message, got %d", len(body.Messages))
			}
			writeClaudeJSON(w, "msg_01alpha", "claude-opus-5-5-20260701", "Checking lock ordering.", "sig-turn1-valid", "Found TOCTOU between RUnlock and Lock.", 12, 0, 820, 95)
		case 2:
			if len(body.Messages) != 3 {
				t.Errorf("turn 2 expected 3 messages, got %d", len(body.Messages))
			}
			writeClaudeJSON(w, "msg_01beta", "claude-opus-5-5-20260701", "Checking channel close.", "sig-turn2-valid", "Closing cur.Notify races with non-blocking send.", 140, 800, 120, 110)
		case 3:
			if len(body.Messages) != 5 {
				t.Errorf("turn 3a expected 5 messages, got %d", len(body.Messages))
			}
			writeClaudeJSON(w, "msg_01gamma", "claude-opus-5-5-20260701", "Drafting fix.", "sig-turn3-valid", "Hold mu.Lock across check and update.", 150, 960, 110, 140)
		case 4:
			if body.MaxTokens < 2000000 {
				t.Errorf("turn 3b expected oversized max_tokens >= 2000000, got %d", body.MaxTokens)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 5000000 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5-20260701"}}`))
		default:
			t.Errorf("unexpected extra call #%d", n)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	tr := &gateway.TelemetryTracker{}
	c := gateway.Client{
		BaseURL:    srv.URL,
		Key:        "test-token",
		HTTP:       srv.Client(),
		NoRetry:    true,
		RetryDelay: time.Millisecond,
		Telemetry:  tr,
	}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.Status != "normal" {
		t.Fatalf("status = %q, want normal; verdict=%+v", v.Status, v)
	}
	if !v.StickyEstablished {
		t.Fatalf("expected StickyEstablished=true, got %+v", v)
	}
	if v.NegativeTokenJump || v.StickySigFlip {
		t.Fatalf("unexpected split flags on honest 1P: %+v", v)
	}
	if v.PoolNamedModel != "anthropic/claude-opus-5.5" {
		t.Fatalf("PoolNamedModel = %q, want anthropic/claude-opus-5.5", v.PoolNamedModel)
	}
	if len(v.Turns) != 4 {
		t.Fatalf("turns = %d, want 4", len(v.Turns))
	}
	if v.Turns[0].MsgIDPrefix != "msg_01" || v.Turns[0].RespModel != "claude-opus-5-5-20260701" {
		t.Fatalf("turn 1 metadata mismatch: %+v", v.Turns[0])
	}
	events := tr.Snapshot()
	if len(events) != 4 {
		t.Fatalf("telemetry events = %d, want 4", len(events))
	}
	wantProbes := []string{"stealth:t1", "stealth:t2", "stealth:t3a", "stealth:t3b"}
	for i, want := range wantProbes {
		if events[i].Probe != want {
			t.Fatalf("event[%d].Probe = %q, want %q", i, events[i].Probe, want)
		}
	}
}

func TestStealthHonestNonStickyRandomLBZeroFalsePositive(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			writeClaudeJSON(w, "msg_01a", "claude-sonnet-5-5", "t1", "sig-1", "Answer 1", 780, 0, 0, 80)
		case 2:
			// Random LB hits another backend: CacheRead == 0, monotonic token growth.
			writeClaudeJSON(w, "msg_01b", "claude-sonnet-5-5", "t2", "sig-2", "Answer 2", 950, 0, 0, 90)
		case 3:
			writeClaudeJSON(w, "msg_01c", "claude-sonnet-5-5", "t3", "sig-3", "Answer 3", 1180, 0, 0, 110)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			writeClaudeJSON(w, "msg_01d", "claude-sonnet-5-5", "", "", "OK", 1300, 0, 0, 4)
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-sonnet-5-5", 10)
	if v.Status != "normal" {
		t.Fatalf("honest non-sticky LB must be normal, got %q (%+v)", v.Status, v)
	}
	if v.StickyEstablished || v.NegativeTokenJump || v.StickySigFlip {
		t.Fatalf("unexpected flags for non-sticky LB: %+v", v)
	}
}

func TestStealthDetectsJEVNegativeTokenJump(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			// Turn 1 hits injected pool (~2400 tok).
			writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", "t1", "sig-1", "Answer 1", 20, 0, 2380, 90)
		case 2:
			// Turn 2 stays on injected pool (billed 2620 tok).
			writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "t2", "sig-2", "Answer 2", 240, 2380, 0, 100)
		case 3:
			// Turn 3A drops > 150 tokens (2620 -> 1150) because JEV switched pools / stripped injection!
			writeClaudeJSON(w, "msg_01c", "claude-opus-5-5", "t3", "sig-3", "Answer 3", 1150, 0, 0, 100)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 9000000 > 64000, which is the maximum allowed number of output tokens for claude-haiku-4-5-20251001"}}`))
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.Status != "pool_hop" {
		t.Fatalf("status = %q, want pool_hop (%+v)", v.Status, v)
	}
	if !v.NegativeTokenJump {
		t.Fatalf("expected NegativeTokenJump=true, got %+v", v)
	}
	if v.StickySigFlip {
		t.Fatalf("expected StickySigFlip=false, got %+v", v)
	}
	if v.PoolNamedModel != "anthropic/claude-haiku-4.5" {
		t.Fatalf("PoolNamedModel = %q, want anthropic/claude-haiku-4.5", v.PoolNamedModel)
	}
}

func TestStealthDetectsJEVStickySignatureFlip(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", "t1", "sig-pool-a-1", "Answer 1", 15, 0, 820, 85)
		case 2:
			// Sticky cache hit (810 >= 0.70 * 835) + valid sig continuity on pool A.
			writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "t2", "sig-pool-a-2", "Answer 2", 140, 810, 100, 95)
		case 3:
			// Pool B rejects untouched sig-pool-a-2 with Anthropic 400.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.3.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block"}}`))
		default:
			t.Errorf("turn 3b should not run when turn 3a returned 400")
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.Status != "split_confirmed" {
		t.Fatalf("status = %q, want split_confirmed (%+v)", v.Status, v)
	}
	if !v.StickyEstablished || !v.StickySigFlip {
		t.Fatalf("expected StickyEstablished=true & StickySigFlip=true, got %+v", v)
	}
	if v.NegativeTokenJump {
		t.Fatalf("expected NegativeTokenJump=false, got %+v", v)
	}
}

func TestStealthLocalReplayTamperErrorDoesNotTriggerStickySigFlip(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", "t1", "sig-1", "Answer 1", 15, 0, 820, 85)
		case 2:
			writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "t2", "sig-2", "Answer 2", 140, 810, 100, 95)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Invalid local thinking signature"}}`))
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.StickySigFlip || v.Status == "split_confirmed" {
		t.Fatalf("local replay tamper error must not trigger StickySigFlip, got %+v", v)
	}
	if v.Status != "skipped" {
		t.Fatalf("status = %q, want skipped", v.Status)
	}
}

func TestStealthUpstream429And503SkippedZeroFalsePositive(t *testing.T) {
	for _, code := range []int{http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"upstream busy"}}`))
			}))
			defer srv.Close()

			c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
			v := Run(context.Background(), c, "claude-opus-5-5", 10)
			if v.Status != "skipped" {
				t.Fatalf("HTTP %d must yield skipped, got %q (%+v)", code, v.Status, v)
			}
			if v.NegativeTokenJump || v.StickySigFlip {
				t.Fatalf("HTTP %d must not set split flags: %+v", code, v)
			}
		})
	}
}

func TestStealthOpenAIResponsesKeepsStickyPromptCacheKey(t *testing.T) {
	var seenKeys []string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("expected /responses path, got %s", r.URL.Path)
		}
		var body struct {
			PromptCacheKey string `json:"prompt_cache_key"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenKeys = append(seenKeys, body.PromptCacheKey)
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		inTok := 1250 + int(n-1)*250
		cached := 0
		if n >= 2 {
			cached = 1200
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "resp_01abc",
			"model":  "gpt-6-sol",
			"status": "completed",
			"output": []any{
				map[string]any{
					"type": "message",
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "output_text", "text": "Reviewed."},
					},
				},
			},
			"usage": map[string]any{
				"input_tokens":  inTok,
				"output_tokens": 60,
				"input_tokens_details": map[string]any{
					"cached_tokens": cached,
				},
			},
		})
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "gpt-6-sol", 10)
	if v.Status != "normal" || !v.StickyEstablished {
		t.Fatalf("expected normal sticky OpenAI responses run, got %+v", v)
	}
	if len(v.Turns) != 3 {
		t.Fatalf("OpenAI responses should run 3 turns (skip t3b), got %d", len(v.Turns))
	}
	if len(seenKeys) != 3 || seenKeys[0] == "" || seenKeys[0] != seenKeys[1] || seenKeys[1] != seenKeys[2] {
		t.Fatalf("expected one consistent non-empty prompt_cache_key across all 3 turns, got %v", seenKeys)
	}
}

func TestStealthHonestProxyBillingPriorThinkingZeroFalsePositive(t *testing.T) {
	longThink := strings.Repeat("Checking mutex acquisition ordering across worker channels. ", 25) // ~300 tok
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		switch n {
		case 1:
			writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", longThink, "sig-1", "Summary 1", 720, 0, 0, 360)
		case 2:
			// Honest proxy bills Turn 1's longThink (~300 tok) in Turn 2 -> 1250 total.
			writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "short", "sig-2", "Summary 2", 1250, 0, 0, 60)
		case 3:
			// Turn 3A omits Turn 1's thinking block, so billed drops by ~240 tok (1250 -> 1010).
			writeClaudeJSON(w, "msg_01c", "claude-opus-5-5", "short", "sig-3", "Summary 3", 1010, 0, 0, 70)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 5000000 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5-20260701"}}`))
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.NegativeTokenJump || v.Status != "normal" {
		t.Fatalf("honest proxy billing prior thinking must not trigger NegativeTokenJump, got %+v", v)
	}
}

func TestStealthAnthropic1PDecryptedPriorSignatureZeroFalsePositive(t *testing.T) {
	// Reproduces real Anthropic 1P claude-opus-5-5 / claude-fable-5-2 behavior:
	// T1 returns a 6.9KB-10.4KB encrypted signature with short summarized thinking;
	// T2 replays T1's signature so 1P decrypts and bills ~2,400-2,778 tokens into
	// cache_write (T2=3762/4022); T3A omits T1's thinking block and replays T2's
	// signature, so T3A bills 2493/3915 while still hitting T1's exact cache_read.
	cases := []struct {
		name                        string
		t1In, t1CW, t1Sig           int
		t2In, t2CR, t2CW, t2Sig     int
		t3aIn, t3aCR, t3aCW, t3aSig int
	}{
		{"opus_5_5_1p", 4, 1354, 6932, 4, 1354, 2404, 6084, 4, 1354, 1135, 9404},
		{"fable_5_2_1p", 4, 1240, 10400, 4, 1240, 2778, 8892, 4, 1240, 2671, 9064},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				switch n {
				case 1:
					writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", "short summary 1", strings.Repeat("A", tc.t1Sig), "Answer 1", tc.t1In, 0, tc.t1CW, 818)
				case 2:
					writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "short summary 2", strings.Repeat("B", tc.t2Sig), "Answer 2", tc.t2In, tc.t2CR, tc.t2CW, 892)
				case 3:
					writeClaudeJSON(w, "msg_01c", "claude-opus-5-5", "short summary 3", strings.Repeat("C", tc.t3aSig), "Answer 3", tc.t3aIn, tc.t3aCR, tc.t3aCW, 1084)
				default:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 14327767 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"}}`))
				}
			}))
			defer srv.Close()

			tr := &gateway.TelemetryTracker{}
			c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true, Telemetry: tr}
			v := Run(context.Background(), c, "claude-opus-5-5", 10)
			if v.NegativeTokenJump || v.Status != "normal" {
				t.Fatalf("honest Anthropic 1P decrypted PriorSignature must be normal (0 FP), got %+v", v)
			}
			// Verify telemetry flags HasPriorSig=true on T2 and T3A (not T1).
			evs := tr.Snapshot()
			if len(evs) < 3 || evs[0].HasPriorSig || !evs[1].HasPriorSig || !evs[2].HasPriorSig {
				t.Fatalf("expected HasPriorSig=[false,true,true], got %+v", evs)
			}
		})
	}
}

func TestStealthPlainHistoryNegativeTokenJumpStillCaught(t *testing.T) {
	// Non-signature turns (e.g. OpenAI / DeepSeek / plain Claude) still catch T2 -> T3A drops.
	turns := []TurnRecord{
		{Turn: 1, Role: "t1_review", Status: 200, BilledIn: 1200, HasSig: false},
		{Turn: 2, Role: "t2_followup", Status: 200, BilledIn: 2620, HasSig: false},
		{Turn: 3, Role: "t3a_checkmate", Status: 200, BilledIn: 1300, HasSig: false},
	}
	info, ok := HasPhysicalNegativeTokenJump(turns)
	if !ok || info.FromLabel != "T2" || info.ToLabel != "T3A" {
		t.Fatalf("expected plain-history T2->T3A jump caught, got ok=%v info=%+v", ok, info)
	}
}

func TestStealthPreservesTurn1ThinkingBlockInTurn3A(t *testing.T) {
	// Simulate Anthropic 1P strict preserved-thinking conversation-prefix binding:
	// Turn 3A MUST preserve Turn 1's intact thinking+signature block in messages[1]
	// (matching Turn 2's messages[1]); otherwise the API rejects messages.3.content.0
	// with "The block is bound to a different conversation."
	var calls atomic.Int32
	var t2Msg1Raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode call #%d: %v", n, err)
		}
		switch n {
		case 1:
			writeClaudeJSON(w, "msg_01a", "claude-opus-5-5", "T1 reasoning.", "sig-turn1-bound", "T1 answer.", 4, 0, 1386, 120)
		case 2:
			if len(body.Messages) != 3 {
				t.Fatalf("turn 2 expected 3 messages, got %d", len(body.Messages))
			}
			t2Msg1Raw = string(body.Messages[1].Content)
			if !strings.Contains(t2Msg1Raw, `"sig-turn1-bound"`) || !strings.Contains(t2Msg1Raw, `"T1 reasoning."`) {
				t.Fatalf("turn 2 messages[1] missing T1 thinking block: %s", t2Msg1Raw)
			}
			writeClaudeJSON(w, "msg_01b", "claude-opus-5-5", "T2 reasoning.", "sig-turn2-bound", "T2 answer.", 4, 1386, 1500, 140)
		case 3:
			if len(body.Messages) != 5 {
				t.Fatalf("turn 3a expected 5 messages, got %d", len(body.Messages))
			}
			t3Msg1Raw := string(body.Messages[1].Content)
			t3Msg3Raw := string(body.Messages[3].Content)
			if t3Msg1Raw != t2Msg1Raw {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.3.content.0: Invalid ` + "`signature`" + ` in ` + "`thinking`" + ` block. The block is bound to a different conversation."}}`))
				return
			}
			if !strings.Contains(t3Msg3Raw, `"sig-turn2-bound"`) || !strings.Contains(t3Msg3Raw, `"T2 reasoning."`) {
				t.Fatalf("turn 3a messages[3] missing T2 thinking block: %s", t3Msg3Raw)
			}
			writeClaudeJSON(w, "msg_01c", "claude-opus-5-5", "T3 reasoning.", "sig-turn3-bound", "T3 answer.", 4, 2886, 600, 110)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: 5000000 > 128000, which is the maximum allowed number of output tokens for claude-opus-5-5"}}`))
		}
	}))
	defer srv.Close()

	c := gateway.Client{BaseURL: srv.URL, Key: "test-token", HTTP: srv.Client(), NoRetry: true}
	v := Run(context.Background(), c, "claude-opus-5-5", 10)
	if v.Status != "normal" || !v.PrefixPreserved || v.StickySigFlip {
		t.Fatalf("strict preserved-thinking 1P must pass normal with PrefixPreserved=true and StickySigFlip=false, got %+v", v)
	}
}

func TestIsLegacyUnpreservedBindingMismatch(t *testing.T) {
	legacyBinding := Verdict{
		Status:            "split_confirmed",
		StickyEstablished: true,
		StickySigFlip:     true,
		PrefixPreserved:   false,
		Turns: []TurnRecord{
			{Turn: 1, Role: "t1_review", Status: 200, HasSig: true},
			{Turn: 2, Role: "t2_followup", Status: 200, HasSig: true},
			{Turn: 3, Role: "t3a_checkmate", Status: 400, Err: "HTTP 400 invalid_request_error messages.3.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation."},
		},
	}
	if !IsLegacyUnpreservedBindingMismatch(legacyBinding) {
		t.Fatal("expected legacy unpreserved conversation-binding mismatch to be detected")
	}

	// Modern v0.1.192+ run where T1 thinking WAS preserved: must NOT be exempted.
	modernBinding := legacyBinding
	modernBinding.PrefixPreserved = true
	if IsLegacyUnpreservedBindingMismatch(modernBinding) {
		t.Fatal("PrefixPreserved=true run must NOT be exempted as legacy mismatch")
	}

	// Genuine cross-pool signature switch (plain Invalid signature without conversation-binding wording).
	realPoolSwitch := legacyBinding
	realPoolSwitch.Turns = []TurnRecord{
		{Turn: 1, Role: "t1_review", Status: 200, HasSig: true},
		{Turn: 2, Role: "t2_followup", Status: 200, HasSig: true},
		{Turn: 3, Role: "t3a_checkmate", Status: 400, Err: "HTTP 400 <nil> messages.3.content.0: Invalid `signature` in `thinking` block (request id: 2026122722344099)"},
	}
	if IsLegacyUnpreservedBindingMismatch(realPoolSwitch) {
		t.Fatal("genuine cross-pool Invalid signature 400 must NOT be exempted")
	}
}
