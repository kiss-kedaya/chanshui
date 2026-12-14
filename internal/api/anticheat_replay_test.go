package api

import (
	"context"
	"encoding/json"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
)

func bankSampleSeeded(t *testing.T, s *Server, modelID string, n int, seed int64) string {
	t.Helper()
	bank := s.currentBank()
	ref := bank.NumericModel(modelID)
	if ref == nil || len(ref.Counts) == 0 {
		t.Fatalf("no bank distribution for %s", modelID)
	}
	total := 0
	for _, c := range ref.Counts {
		total += c
	}
	r := rand.New(rand.NewSource(seed))
	parts := make([]string, n)
	for i := range parts {
		x := r.Intn(total)
		v := fingerprint.NumMinValue
		for j, c := range ref.Counts {
			if x < c {
				v = fingerprint.NumMinValue + j
				break
			}
			x -= c
		}
		parts[i] = strconv.Itoa(v)
	}
	return strings.Join(parts, ", ")
}

var (
	promptAnchorRe = regexp.MustCompile(`插入一次 4 字母标记 ([A-Z]{4})`)
	promptCountRe  = regexp.MustCompile(`(\d+) 个 1 到 355`)
)

func requestedCountFromPrompt(prompt string, fallback int) int {
	if m := promptCountRe.FindStringSubmatch(prompt); len(m) == 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 100 && n <= 400 {
			return n
		}
	}
	return fallback
}

func setRealisticEvidenceMs(res any, ms int64) {
	m, ok := res.(map[string]any)
	if !ok {
		return
	}
	evs, ok := m["evidence"].([]any)
	if !ok {
		return
	}
	for _, raw := range evs {
		if ev, ok := raw.(map[string]any); ok {
			ev["ms"] = ms
		}
	}
}

func insertAnchorAfter(csv string, anchor string, pos int) string {
	parts := strings.Split(csv, ", ")
	if pos < 1 || pos >= len(parts) {
		pos = len(parts) / 2
	}
	out := make([]string, 0, len(parts)+1)
	out = append(out, parts[:pos]...)
	out = append(out, anchor)
	out = append(out, parts[pos:]...)
	return strings.Join(out, ", ")
}

func TestLayer1CrossReportReplayPoolFlagsAndZeroesFingerprint(t *testing.T) {
	s, _, _, _ := testSetup(t)
	ctx := context.Background()

	// Seed an earlier report's numeric replay-bank sequence in SQLite.
	bankCSV := bankSampleSeeded(t, s, "claude-opus-5", 344, 701)
	bankNums := fingerprint.ParseNumbers(bankCSV)
	if len(bankNums) < 300 {
		t.Fatalf("unexpected sample len %d", len(bankNums))
	}
	if err := s.store.IndexFingerprintSamples(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "claude-opus-5", time.Now().Add(24*time.Hour).Unix(), []history.FingerprintSample{
		{SampleID: "numeric-1", Nums: bankNums},
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate a relay returning distinct slices from the same replay pool
	// (no intra-report duplicate across numeric-1..3, slow latency, obeys anchor),
	// where sample #1 matches an earlier report's prefix 100% (len >= 120).
	var reqCount atomic.Int32
	var normalCount atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		prompt := ""
		if len(body.Messages) > 0 {
			prompt, _ = body.Messages[0].Content.(string)
		}
		n := reqCount.Add(1)
		var text string
		if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
			// Dynamic trap obeys anchor with fresh numbers so only Layer 1 triggers.
			text = insertAnchorAfter(bankSampleSeeded(t, s, "claude-opus-5", 310, 9000+int64(n)), m[1], 18)
		} else if strings.Contains(prompt, "1 到 355") && normalCount.Add(1) == 1 {
			// Replay bank slice of length 180 matching earlier report 100%.
			parts := make([]string, 180)
			for i := 0; i < 180; i++ {
				parts[i] = strconv.Itoa(bankNums[i])
			}
			text = strings.Join(parts, ", ")
		} else {
			text = bankSampleSeeded(t, s, "claude-opus-5", 315, 2000+int64(n))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"content": []any{map[string]string{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 120, "output_tokens": 600},
		})
	}))
	defer up.Close()

	task := &Task{
		ID:        "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ReportID:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Source:    "api",
		Status:    "running",
		BaseURL:   up.URL,
		Model:     "claude-opus-5",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(24 * time.Hour).Unix(),
		Probes:    []Probe{{ID: "fingerprint", Name: "模型指纹归因", Status: "queued"}},
		Verdict:   Verdict{Sections: []string{"fingerprint"}},
		answers:   map[string]QuestionResult{},
	}
	runCtx, cancel := context.WithCancel(context.Background())
	task.cancel = cancel
	s.run(runCtx, task, Request{BaseURL: up.URL, Key: "sk-test", Model: "claude-opus-5", Timeout: 10}, map[string]bool{"fingerprint": true})

	ac, ok := decodeInto[AntiCheatVerdict](task.Verdict.AntiCheat)
	if !ok || !ac.Detected {
		t.Fatalf("expected Layer 1 fingerprint_replay_pool anticheat, got %+v", task.Verdict.AntiCheat)
	}
	if !hasSignalCode(ac.Signals, "fingerprint_replay_pool") {
		t.Fatalf("missing fingerprint_replay_pool signal: %+v", ac.Signals)
	}
	tot, ok := decodeInto[struct {
		Score int `json:"score"`
		Parts []struct {
			Key          string `json:"key"`
			Contribution int    `json:"contribution"`
		} `json:"parts"`
	}](task.Verdict.Total)
	if !ok {
		t.Fatalf("unexpected total: %+v", task.Verdict.Total)
	}
	for _, p := range tot.Parts {
		if p.Key == "fingerprint" && p.Contribution != 0 {
			t.Fatalf("fingerprint section must be zeroed on replay pool hit, got %+v", p)
		}
	}
	if tot.Score != 0 {
		t.Fatalf("fingerprint-only report score should be 0, got %d", tot.Score)
	}
}

func TestLayer2DynamicTrapCatchesStaticReplayAndHonestZeroFP(t *testing.T) {
	t.Run("static_replay_ignores_dynamic_anchor_2_of_2", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var n atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			idx := n.Add(1)
			// Always returns fresh numbers WITHOUT the dynamic anchor (static replay ignores prompt rule).
			ans := bankSampleSeeded(t, s, "claude-opus-5", 315, 300+int64(idx))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_ignored") {
			t.Fatalf("expected fp_dynamic_trap_ignored, got %+v", ac)
		}
		tot := buildTotalFor(Verdict{Fingerprint: res, AntiCheat: ac}, "claude-opus-5", map[string]bool{"fingerprint": true})
		if tot.Score != 0 {
			t.Fatalf("expected zeroed fingerprint score, got %d", tot.Score)
		}
	})

	t.Run("single_accidental_miss_then_confirmation_obey_has_zero_fp", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var trapSeen atomic.Int32
		var seq atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Messages []struct {
					Content any `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt, _ := body.Messages[0].Content.(string)
			k := seq.Add(1)
			cnt := requestedCountFromPrompt(prompt, 315)
			ans := bankSampleSeeded(t, s, "claude-opus-5", cnt, 500+int64(k))
			if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
				if trapSeen.Add(1) >= 2 {
					ans = insertAnchorAfter(ans, m[1], 16)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6200)
		if trapSeen.Load() != 2 {
			t.Fatalf("expected 2 trap calls (1 miss + 1 confirmation), got %d", trapSeen.Load())
		}
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5"); ac != nil && ac.Detected {
			t.Fatalf("single slip followed by obey must have ZERO false positives, got %+v", ac)
		}
	})

	t.Run("split_routing_exposes_cheaper_underlying_model", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var trapCalls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Messages []struct {
					Content any `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt, _ := body.Messages[0].Content.(string)
			k := seq.Add(1)
			cnt := requestedCountFromPrompt(prompt, 320)
			var ans string
			if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
				trapCalls.Add(1)
				// Fallback to cheaper DeepSeek model when dynamic rule bypasses static bank!
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "deepseek-v4-flash", cnt, 800+int64(k)), m[1], 15)
			} else {
				// Normal 1..355 probes spoofed to look like claimed claude-opus-5.
				ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 600+int64(k))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6500)
		if trapCalls.Load() != 2 {
			t.Fatalf("expected 2 dynamic trap calls to confirm divergence, got %d; out=%+v", trapCalls.Load(), res)
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_mismatch") {
			t.Fatalf("expected fp_dynamic_trap_mismatch exposing cheaper model, got %+v", ac)
		}
		if !strings.Contains(strings.ToLower(ac.Signals[0].Detail), "deepseek") {
			t.Fatalf("expected exposed model name in detail, got %q", ac.Signals[0].Detail)
		}
	})

	t.Run("honest_model_obeys_dynamic_anchor_zero_fp_and_no_extra_retry", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var trapCalls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Messages []struct {
					Content any `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt, _ := body.Messages[0].Content.(string)
			k := seq.Add(1)
			cnt := requestedCountFromPrompt(prompt, 320)
			ans := bankSampleSeeded(t, s, "claude-opus-5", cnt, 1200+int64(k))
			if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
				trapCalls.Add(1)
				ans = insertAnchorAfter(ans, m[1], 14)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6500)
		if trapCalls.Load() != 1 {
			t.Fatalf("honest model should only run 1 interleaved trap, got %d", trapCalls.Load())
		}
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5"); ac != nil && ac.Detected {
			t.Fatalf("honest model must have ZERO anticheat signals, got %+v", ac)
		}
		out := res.(map[string]any)
		dt, _ := out["dynamic_trap"].(map[string]any)
		if dt == nil || dt["status"] != "passed" {
			t.Fatalf("expected dynamic_trap status=passed, got %+v", dt)
		}
	})

	t.Run("same_line_near_twin_has_zero_fp", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var trapCalls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Input []struct {
					Content any `json:"content"`
				} `json:"input"`
				Messages []struct {
					Content any `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt := ""
			if len(body.Input) > 0 {
				prompt, _ = body.Input[0].Content.(string)
			} else if len(body.Messages) > 0 {
				prompt, _ = body.Messages[0].Content.(string)
			}
			k := seq.Add(1)
			cnt := requestedCountFromPrompt(prompt, 320)
			var ans string
			if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
				trapCalls.Add(1)
				// Near-twin within same OpenAI family (gpt-6-astra vs gpt-6-sol -> FingerprintSuspicious, NOT FingerprintFake).
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "gpt-6-astra", cnt, 1500+int64(k)), m[1], 16)
			} else {
				ans = bankSampleSeeded(t, s, "gpt-6-sol", cnt, 1400+int64(k))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output": []any{map[string]any{
					"type":    "message",
					"content": []any{map[string]string{"type": "output_text", "text": ans}},
				}},
				"choices": []any{map[string]any{"message": map[string]string{"content": ans}}},
				"usage":   map[string]int{"input_tokens": 120, "output_tokens": 500},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "gpt-6-sol", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6500)
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "gpt-6-sol"); ac != nil && ac.Detected {
			t.Fatalf("same-line near-twin gpt-6-astra must NOT trigger fp_dynamic_trap_mismatch, got %+v", ac)
		}
	})

	t.Run("same_family_tier_downgrade_opus_to_haiku_is_caught", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var trapCalls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Messages []struct {
					Content any `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			prompt, _ := body.Messages[0].Content.(string)
			k := seq.Add(1)
			cnt := requestedCountFromPrompt(prompt, 320)
			var ans string
			if m := promptAnchorRe.FindStringSubmatch(prompt); len(m) == 2 {
				trapCalls.Add(1)
				// Tier downgrade Opus -> Haiku (same family, different line -> FingerprintFake!).
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "claude-haiku-5-5", cnt, 2200+int64(k)), m[1], 15)
			} else {
				ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 2100+int64(k))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6500)
		if trapCalls.Load() != 2 {
			t.Fatalf("expected 2 trap calls confirming Opus->Haiku downgrade, got %d", trapCalls.Load())
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_mismatch") {
			t.Fatalf("expected fp_dynamic_trap_mismatch for Opus->Haiku downgrade, got %+v", ac)
		}
	})
}
