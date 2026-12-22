package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"github.com/kiss-kedaya/chanshui/internal/thinking"
)

func TestBestQuestionSeedPrefersThinkingText(t *testing.T) {
	questions := []iq.Question{{ID: "Q6"}, {ID: "Q8"}}
	answers := map[string]QuestionResult{
		"Q6": {ID: "Q6", Prompt: "p6", Signature: strings.Repeat("s", 40000)},
		"Q8": {ID: "Q8", Prompt: "p8", ThinkingText: "real reasoning", Signature: "sig8"},
	}
	seed, ok := bestQuestionSeed(questions, answers)
	if !ok || seed.ID != "Q8" || seed.Metrics.ThinkingText != "real reasoning" {
		t.Fatalf("seed = %+v", seed)
	}
}

func TestBestQuestionSeedFallsBackToSignature(t *testing.T) {
	questions := []iq.Question{{ID: "Q1"}, {ID: "Q2"}}
	answers := map[string]QuestionResult{
		"Q1": {ID: "Q1", Signature: "short"},
		"Q2": {ID: "Q2", Signature: strings.Repeat("x", 100)},
	}
	seed, ok := bestQuestionSeed(questions, answers)
	if !ok || seed.ID != "Q2" {
		t.Fatalf("seed = %+v", seed)
	}
}

func TestBestQuestionSeedPrefersQ6Q7AndSkipsVision(t *testing.T) {
	questions := []iq.Question{{ID: "Q6", Prompt: "p6"}, {ID: "Q7", Prompt: "p7"}, {ID: "Q8", Prompt: "p8"}, {ID: "vision", Prompt: "pv"}}
	answers := map[string]QuestionResult{
		"Q6":     {ID: "Q6", Prompt: "p6", ThinkingText: "short candy", Signature: "sig6"},
		"Q7":     {ID: "Q7", Prompt: "p7", ThinkingText: "longer sock reasoning", Signature: "sig7"},
		"Q8":     {ID: "Q8", Prompt: "p8", ThinkingText: strings.Repeat("long other ", 30), Signature: "sig8"},
		"vision": {ID: "vision", Prompt: "pv", ThinkingText: strings.Repeat("vision ", 50), Signature: "sigv"},
	}
	seed, ok := bestQuestionSeed(questions, answers)
	if !ok || seed.ID != "Q7" {
		t.Fatalf("want Q7 (preferred tier over Q8 and vision), got ok=%v seed=%+v", ok, seed)
	}
}

func TestBestQuestionSeedCleanZeroThinkingFallbackAndAllError(t *testing.T) {
	questions := []iq.Question{{ID: "Q1", Prompt: "p1"}, {ID: "Q6", Prompt: "p6"}, {ID: "Q8", Prompt: "p8"}}
	answers := map[string]QuestionResult{
		"Q1": {ID: "Q1", Error: "timeout"},
		"Q6": {ID: "Q6", Prompt: "p6", Answer: "21"},
		"Q8": {ID: "Q8", Prompt: "p8", Answer: "42"},
	}
	seed, ok := bestQuestionSeed(questions, answers)
	if !ok || seed.ID != "Q6" {
		t.Fatalf("want clean Q6 fallback when all thinking stripped, got ok=%v seed=%+v", ok, seed)
	}

	allErr := map[string]QuestionResult{
		"Q1": {ID: "Q1", Error: "timeout"},
		"Q6": {ID: "Q6", Error: "502"},
		"Q8": {ID: "Q8", Skipped: true},
	}
	if seed, ok := bestQuestionSeed(questions, allErr); ok {
		t.Fatalf("expected ok=false when every IQ question errored/skipped, got %+v", seed)
	}
}

func testValidV4Sig() string {
	varint := func(v uint64) []byte {
		var out []byte
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if v != 0 {
				b |= 0x80
			}
			out = append(out, b)
			if v == 0 {
				break
			}
		}
		return out
	}
	pbInt := func(num int, v uint64) []byte {
		return append(varint(uint64(num<<3)), varint(v)...)
	}
	pbBytes := func(num int, data []byte) []byte {
		out := append(varint(uint64(num<<3|2)), varint(uint64(len(data)))...)
		return append(out, data...)
	}
	hdr := append(pbInt(1, 20), pbInt(3, 2)...)
	hdr = append(hdr, pbInt(7, 1)...)
	hdr = append(hdr, pbBytes(8, []byte("thinking"))...)
	cipher := make([]byte, 240)
	for i := range cipher {
		cipher[i] = byte(0x80 + (i*17)%113)
	}
	mid := pbBytes(1, hdr)
	mid = append(mid, pbBytes(2, make([]byte, 12))...)
	mid = append(mid, pbBytes(3, make([]byte, 12))...)
	mid = append(mid, pbBytes(4, make([]byte, 48))...)
	mid = append(mid, pbBytes(5, cipher)...)
	outer := append(pbInt(1, 4), pbBytes(2, mid)...)
	outer = append(outer, pbInt(3, 1)...)
	return base64.StdEncoding.EncodeToString(outer)
}

func TestRunReusesQ6Q7WithoutExtraThinkingPrompt(t *testing.T) {
	sig := testValidV4Sig()
	wantThink := "candy step 1: 7*3=21"
	var mu sync.Mutex
	probePromptHits := 0
	replayHits := 0
	originalThinking := ""
	var replayBlocks []string

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		var payload struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &payload)

		w.Header().Set("content-type", "application/json")
		if len(payload.Messages) == 1 && strings.Contains(bodyStr, "最小正整数") {
			mu.Lock()
			probePromptHits++
			mu.Unlock()
		}
		// Replay request carries an assistant thinking block with signature.
		if len(payload.Messages) >= 3 && payload.Messages[1].Role == "assistant" {
			var blocks []struct {
				Type      string `json:"type"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
			}
			_ = json.Unmarshal(payload.Messages[1].Content, &blocks)
			if len(blocks) > 0 && blocks[0].Type == "thinking" {
				// Ignore strictness randomThinkingSig probes (which use polygen.RandomInvalidSig
				// and a "Reply OK" user turn rather than the reused Q6/Q7 thinking replay).
				if strings.HasPrefix(blocks[0].Signature, "inv_sig_") || strings.Contains(string(payload.Messages[2].Content), "Reply OK") {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`))
					return
				}
				mu.Lock()
				replayHits++
				replayBlocks = append(replayBlocks, string(payload.Messages[1].Content))
				if blocks[0].Signature == sig {
					originalThinking = blocks[0].Thinking
				}
				mu.Unlock()
				if blocks[0].Signature == sig && blocks[0].Thinking == wantThink {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": "msg_ok", "type": "message", "role": "assistant",
						"content":     []any{map[string]string{"type": "text", "text": "I'm Claude, an AI assistant made by Anthropic."}},
						"stop_reason": "end_turn",
					})
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`))
				return
			}
		}
		// Protocol strictness probes use bogus params or empty messages; reject cleanly.
		if len(payload.Messages) == 0 || strings.Contains(bodyStr, "foo_unknown_field") || strings.Contains(bodyStr, "max_tokens\":0") || strings.Contains(bodyStr, "max_tokens\":-1") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid request"}}`))
			return
		}
		// IQ Q6 / Q7 answer with real thinking + signature.
		if strings.Contains(bodyStr, "经典糖果题面") || strings.Contains(bodyStr, "袜子配对题面") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_q", "type": "message", "role": "assistant",
				"content": []any{
					map[string]string{"type": "thinking", "thinking": wantThink, "signature": sig},
					map[string]string{"type": "text", "text": "最终答案: 21"},
				},
				"usage":       map[string]int{"input_tokens": 50, "output_tokens": 40},
				"stop_reason": "end_turn",
			})
			return
		}
		// Self-grading or any other call.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_other", "type": "message", "role": "assistant",
			"content":     []any{map[string]string{"type": "text", "text": `{"score":10,"reason":"ok"}`}},
			"stop_reason": "end_turn",
		})
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{AllowPrivate: true, HTTP: up.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID: "reuse-q6", ReportID: "reuse-q6", Status: "running", Model: "claude-fable-5-2",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		cancel:    cancel,
		questions: []iq.Question{
			{ID: "Q6", Title: "经典糖果", Prompt: "经典糖果题面", MaxScore: 10, Answer: "21"},
			{ID: "Q7", Title: "袜子配对", Prompt: "袜子配对题面", MaxScore: 10, Answer: "21"},
		},
		Probes: []Probe{
			{ID: "thinking", Name: "思维链回传", Status: "queued"},
			{ID: "Q6", Name: "Q6", Status: "queued"},
			{ID: "Q7", Name: "Q7", Status: "queued"},
		},
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-fable-5-2", BaseURL: up.URL, Key: "test-api-key-12345", Timeout: 10}, map[string]bool{
		"Q6": true, "Q7": true, "thinking": true,
	})

	mu.Lock()
	gotProbeHits := probePromptHits
	gotReplayHits := replayHits
	gotOrigThink := originalThinking
	mu.Unlock()
	if gotProbeHits != 0 {
		t.Fatalf("expected 0 standalone thinking prompt requests when Q6/Q7 ran, got %d", gotProbeHits)
	}
	if gotReplayHits != 2 {
		t.Fatalf("expected exactly 2 replay calls (1 original + 1 tampered, no duplicate audit), got %d", gotReplayHits)
	}
	if gotOrigThink != wantThink {
		t.Fatalf("original replay thinking = %q, want %q; blocks=%v", gotOrigThink, wantThink, replayBlocks)
	}
	tm, ok := task.Verdict.Thinking.(map[string]any)
	if !ok {
		t.Fatalf("Verdict.Thinking missing: %#v", task.Verdict.Thinking)
	}
	src, _ := tm["source"].(string)
	if src != "Q6" && src != "Q7" {
		t.Fatalf("expected reused source Q6/Q7, got %q (%#v)", src, tm)
	}
	if tm["pass"] != true || tm["original_replay"] != true || tm["tamper_rejected"] != true {
		t.Fatalf("expected full thinking pass via reused Q6/Q7 seed, got %#v", tm)
	}
	if score, _ := tm["score"].(float64); score != 10 {
		t.Fatalf("score = %v, want 10 (%#v)", tm["score"], tm)
	}
}

func TestRunThinkingOnlyFallsBackToStandalonePrompt(t *testing.T) {
	sig := testValidV4Sig()
	var mu sync.Mutex
	probePromptHits := 0

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		var payload struct {
			Messages []json.RawMessage `json:"messages"`
		}
		_ = json.Unmarshal(raw, &payload)
		w.Header().Set("content-type", "application/json")
		if len(payload.Messages) == 1 && strings.Contains(bodyStr, thinking.ProbePrompt()) {
			mu.Lock()
			probePromptHits++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_p", "type": "message", "role": "assistant",
				"content": []any{
					map[string]string{"type": "thinking", "thinking": "n=221", "signature": sig},
					map[string]string{"type": "text", "text": "221"},
				},
				"stop_reason": "end_turn",
			})
			return
		}
		if strings.Contains(bodyStr, sig) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_r", "type": "message", "role": "assistant",
				"content":     []any{map[string]string{"type": "text", "text": "I'm Claude."}},
				"stop_reason": "end_turn",
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"Invalid signature"}}`))
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{AllowPrivate: true, HTTP: up.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID: "think-only", ReportID: "think-only", Status: "running", Model: "claude-fable-5-2",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		cancel:    cancel,
		questions: []iq.Question{{ID: "Q6", Title: "经典糖果", Prompt: "经典糖果题面", MaxScore: 10}},
		Probes:    []Probe{{ID: "thinking", Name: "思维链回传", Status: "queued"}},
		answers:   map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-fable-5-2", BaseURL: up.URL, Key: "test-api-key-12345", Timeout: 10}, map[string]bool{
		"thinking": true,
	})

	mu.Lock()
	gotProbeHits := probePromptHits
	mu.Unlock()
	if gotProbeHits != 1 {
		t.Fatalf("thinking-only run must fall back to standalone prompt once, got %d", gotProbeHits)
	}
	tm, ok := task.Verdict.Thinking.(map[string]any)
	if !ok || tm["pass"] != true {
		t.Fatalf("expected thinking-only pass, got %#v", task.Verdict.Thinking)
	}
}

func TestRunPrefixBoundClaude56SeedReplayPreservesTurn1System(t *testing.T) {
	sig := testValidV4Sig()
	wantThink := "prefix-bound reasoning"
	var mu sync.Mutex
	turn1System := ""

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		var payload struct {
			System []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"system"`
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.Unmarshal(raw, &payload)
		sysText := ""
		if len(payload.System) > 0 {
			sysText = payload.System[0].Text
		}

		w.Header().Set("content-type", "application/json")
		if len(payload.Messages) >= 3 && payload.Messages[1].Role == "assistant" {
			var blocks []struct {
				Type      string `json:"type"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
			}
			_ = json.Unmarshal(payload.Messages[1].Content, &blocks)
			if len(blocks) > 0 && blocks[0].Type == "thinking" {
				mu.Lock()
				wantSys := turn1System
				mu.Unlock()
				// Simulate Claude 5.6 default prefix-bound signature validation:
				// reject with HTTP 400 if signature OR system prefix differs from Turn 1!
				if blocks[0].Signature == sig && blocks[0].Thinking == wantThink && wantSys != "" && sysText == wantSys {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": "msg_ok", "type": "message", "role": "assistant",
						"content":     []any{map[string]string{"type": "text", "text": "I'm Claude, an AI assistant made by Anthropic."}},
						"stop_reason": "end_turn",
					})
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"messages.1.content.0: Invalid signature in thinking block"}}`))
				return
			}
		}
		if strings.Contains(bodyStr, "经典糖果题面") {
			mu.Lock()
			turn1System = sysText
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "msg_q6", "type": "message", "role": "assistant",
				"content": []any{
					map[string]string{"type": "thinking", "thinking": wantThink, "signature": sig},
					map[string]string{"type": "text", "text": "最终答案: 21"},
				},
				"usage":       map[string]int{"input_tokens": 50, "output_tokens": 40},
				"stop_reason": "end_turn",
			})
			return
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"invalid request"}}`))
	}))
	defer up.Close()

	db, err := history.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s, err := New(db, Options{AllowPrivate: true, HTTP: up.Client()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID: "prefix-56", ReportID: "prefix-56", Status: "running", Model: "claude-opus-5-6",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		cancel:    cancel,
		questions: []iq.Question{{ID: "Q6", Title: "经典糖果", Prompt: "经典糖果题面", MaxScore: 10, Answer: "21"}},
		Probes: []Probe{
			{ID: "thinking", Name: "思维链回传", Status: "queued"},
			{ID: "Q6", Name: "Q6", Status: "queued"},
		},
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-opus-5-6", BaseURL: up.URL, Key: "test-api-key-12345", Timeout: 10}, map[string]bool{
		"Q6": true, "thinking": true,
	})

	tm, ok := task.Verdict.Thinking.(map[string]any)
	if !ok {
		t.Fatalf("Verdict.Thinking missing: %#v", task.Verdict.Thinking)
	}
	if tm["pass"] != true || tm["original_replay"] != true || tm["tamper_rejected"] != true {
		t.Fatalf("prefix-bound Claude 5.6 seed replay must pass 10/10, got %#v", tm)
	}
	if score, _ := tm["score"].(float64); score != 10 {
		t.Fatalf("score = %v, want 10 (%#v)", tm["score"], tm)
	}
}
