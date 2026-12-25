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
	promptCountRe    = regexp.MustCompile(`(\d+) 个 1 到 355`)
	promptPosRe      = regexp.MustCompile(`(?:写完前 |请在第 |当输出到第 |前 )(\d+)(?: 个整数| 个数| 项)`)
	promptAcronymRe  = regexp.MustCompile(`单词 ([A-Za-z]+ / [A-Za-z]+ / [A-Za-z]+ / [A-Za-z]+) 的首字母`)
	promptReverseRe  = regexp.MustCompile(`序列 ([A-Z]) - ([A-Z]) - ([A-Z]) - ([A-Z]) 倒序反转`)
	promptArithTagRe = regexp.MustCompile(`前缀 ([A-Z]{2}) 紧接 (\d+)\+(\d+) 两位数之和`)
)

// solveDerivedTrapPrompt parses all 3 derived dynamic trap rules and all 4
// polymorphic position templates, simulating an honest LLM following the rule.
func solveDerivedTrapPrompt(prompt string) (anchor string, pos int, ok bool) {
	if pm := promptPosRe.FindStringSubmatch(prompt); len(pm) == 2 {
		pos, _ = strconv.Atoi(pm[1])
	}
	if m := promptAcronymRe.FindStringSubmatch(prompt); len(m) == 2 {
		parts := strings.Split(m[1], " / ")
		if len(parts) == 4 {
			var b [4]byte
			for i, w := range parts {
				b[i] = strings.ToUpper(w)[0]
			}
			return string(b[:]), pos, pos > 0
		}
	}
	if m := promptReverseRe.FindStringSubmatch(prompt); len(m) == 5 {
		return m[4] + m[3] + m[2] + m[1], pos, pos > 0
	}
	if m := promptArithTagRe.FindStringSubmatch(prompt); len(m) == 4 {
		a, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		return m[1] + strconv.Itoa(a+b), pos, pos > 0
	}
	return "", 0, false
}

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
		if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
			// Dynamic trap obeys anchor with fresh numbers so only Layer 1 triggers.
			text = insertAnchorAfter(bankSampleSeeded(t, s, "claude-opus-5", 310, 9000+int64(n)), anchor, pos)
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				if trapSeen.Add(1) >= 2 {
					ans = insertAnchorAfter(ans, anchor, pos)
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapCalls.Add(1)
				// Fallback to cheaper cross-family model when dynamic rule bypasses static bank!
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "gpt-4o", cnt, 800+int64(k)), anchor, pos)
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
		if !strings.Contains(strings.ToLower(ac.Signals[0].Detail), "gpt-4o") {
			t.Fatalf("expected exposed model name in detail, got %q", ac.Signals[0].Detail)
		}
		if !strings.Contains(ac.Signals[0].Detail, "常规 1..355 采样匹配声称型号") {
			t.Fatalf("expected normal-match wording when normal sampling matched, got %q", ac.Signals[0].Detail)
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
			ans := bankSampleSeeded(t, s, "claude-haiku-4.5", cnt, 1200+int64(k))
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapCalls.Add(1)
				ans = insertAnchorAfter(ans, anchor, pos)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-haiku-4.5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		setRealisticEvidenceMs(res, 6500)
		if trapCalls.Load() != 1 {
			t.Fatalf("honest model should only run 1 interleaved trap, got %d", trapCalls.Load())
		}
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-haiku-4.5"); ac != nil && ac.Detected {
			t.Fatalf("honest model must have ZERO anticheat signals, got %+v", ac)
		}
		out := res.(map[string]any)
		dt, _ := out["dynamic_trap"].(map[string]any)
		if dt == nil || dt["status"] != "passed" {
			t.Fatalf("expected dynamic_trap status=passed, got %+v", dt)
		}
		// Verify forensic evidence fields are persisted on the trap sample.
		evs, _ := out["evidence"].([]any)
		sawTrapEv := false
		for _, raw := range evs {
			ev, _ := raw.(map[string]any)
			if isTrap, _ := ev["trap"].(bool); !isTrap {
				continue
			}
			sawTrapEv = true
			if rk, _ := ev["trap_rule_kind"].(string); rk == "" {
				t.Fatalf("missing trap_rule_kind in evidence: %+v", ev)
			}
			if gp, ok := ev["anchor_got_pos"].(int); !ok || gp < 14 || gp > 28 {
				t.Fatalf("bad anchor_got_pos in evidence: %+v", ev)
			}
			if ac, ok := ev["anchor_after_count"].(int); !ok || ac < 200 {
				t.Fatalf("bad anchor_after_count in evidence: %+v", ev)
			}
			if _, ok := ev["splice_gap"]; !ok {
				t.Fatalf("missing splice_gap in evidence: %+v", ev)
			}
		}
		if !sawTrapEv {
			t.Fatal("missing trap evidence entry")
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapCalls.Add(1)
				// Near-twin within same OpenAI family (gpt-6-astra vs gpt-6-sol -> FingerprintSuspicious, NOT FingerprintFake).
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "gpt-6-astra", cnt, 1500+int64(k)), anchor, pos)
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapCalls.Add(1)
				// Tier downgrade Opus -> Haiku (same family, different line -> FingerprintFake!).
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "claude-haiku-5-5", cnt, 2200+int64(k)), anchor, pos)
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

	t.Run("weak_attribution_slow_trap1_triggers_trap2_recheck", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var trapCalls atomic.Int32
		// Build a flat uniform 1..355 sequence whose single-sample TopProb is low (<0.45)
		// against the active bank for the exact requested count so neither bank updates
		// nor random count variation make this fixture brittle.
		uniformCSV := func(cnt int, offset int) string {
			parts := make([]string, cnt)
			for i := 0; i < cnt; i++ {
				parts[i] = strconv.Itoa(1 + ((offset + i*37) % 355))
			}
			return strings.Join(parts, ", ")
		}
		findWeakCSV := func(cnt int) string {
			for off := 0; off < 355; off++ {
				cand := uniformCSV(cnt, off)
				attr := fingerprint.Attribute([]fingerprint.Output{{Text: cand, ExpectedCount: cnt}}, s.currentBank())
				if attr.TopProb < 0.45 {
					return cand
				}
			}
			return uniformCSV(cnt, 11)
		}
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				callIdx := trapCalls.Add(1)
				if callIdx == 1 {
					// Slow (>2x medianNormalMs even under -race scheduling jitter) and weak single-sample attribution (<0.45).
					time.Sleep(180 * time.Millisecond)
					ans = insertAnchorAfter(findWeakCSV(cnt), anchor, pos)
				} else {
					ans = insertAnchorAfter(bankSampleSeeded(t, s, "claude-haiku-4.5", cnt, 3100+int64(k)), anchor, pos)
				}
			} else {
				time.Sleep(15 * time.Millisecond)
				ans = bankSampleSeeded(t, s, "claude-haiku-4.5", cnt, 3000+int64(k))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []any{map[string]string{"type": "text", "text": ans}},
			})
		}))
		defer up.Close()

		res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-haiku-4.5", Timeout: 10}, true)
		if err != nil {
			t.Fatal(err)
		}
		if trapCalls.Load() != 2 {
			t.Fatalf("expected weak-attribution slow trap1 to fire trap2 recheck, got trapCalls=%d", trapCalls.Load())
		}
		// Honest recovery on trap2 must still have 0% FP!
		setRealisticEvidenceMs(res, 6500)
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-haiku-4.5"); ac != nil && ac.Detected {
			t.Fatalf("weak-attribution recheck followed by honest trap2 must have 0 FP, got %+v", ac)
		}
	})
	t.Run("cross_type_1_ignored_plus_1_swapped_catches_fp_dynamic_trap_mismatch", func(t *testing.T) {
		// Reproduces ai.eblan.top f3bed2e8: trap1 ignores anchor (hijacked),
		// trap2 obeys anchor on cheaper underlying model -> must fire fp_dynamic_trap_mismatch!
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				if trapCalls.Add(1) == 1 {
					// Trap 1: hijacker misses anchor completely.
					ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 4100+int64(k))
				} else {
					// Trap 2: obeys anchor but routes to cheaper cross-family model!
					ans = insertAnchorAfter(bankSampleSeeded(t, s, "gpt-4o", cnt, 4200+int64(k)), anchor, pos)
				}
			} else {
				ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 4000+int64(k))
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
		if trapCalls.Load() < 2 || trapCalls.Load() > 3 {
			t.Fatalf("expected 2-3 trap calls for cross-type 1-ignored + swapped confirmation, got %d", trapCalls.Load())
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_mismatch") {
			t.Fatalf("expected cross-type 1-ignored + 1-swapped to fire fp_dynamic_trap_mismatch, got %+v", ac)
		}
	})

	t.Run("mixed_pool_low_confidence_still_triggers_trap2_and_catches_swap", func(t *testing.T) {
		// Reproduces www.yusr.ai 3100d210: normal samples are diluted into
		// LowConfidence (still passing fingerprint), while dynamic traps expose
		// a cross-family cheaper model.
		s, _, _, _ := testSetup(t)
		var seq atomic.Int32
		var normCalls atomic.Int32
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapCalls.Add(1)
				ans = insertAnchorAfter(bankSampleSeeded(t, s, "gpt-4o", cnt, 5200+int64(k)), anchor, pos)
			} else {
				// Mix Opus and Sonnet/GPT noise so normal attribution stays LowConfidence (<0.90) on claude family.
				idx := normCalls.Add(1)
				mdl := "claude-opus-5"
				if idx%3 == 0 {
					mdl = "claude-sonnet-4-6"
				} else if idx%3 == 1 {
					mdl = "claude-opus-4-7"
				}
				ans = bankSampleSeeded(t, s, mdl, cnt, 5000+int64(k))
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
			t.Fatalf("expected LowConfidence mixed-pool swap to fire trap2, got trapCalls=%d", trapCalls.Load())
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_mismatch") {
			t.Fatalf("expected fp_dynamic_trap_mismatch on LowConfidence mixed pool, got %+v", ac)
		}
		if strings.Contains(ac.Signals[0].Detail, "常规 1..355 采样匹配声称型号") {
			t.Fatalf("LowConfidence mixed pool must not claim normal sampling matched: %q", ac.Signals[0].Detail)
		}
		if !strings.Contains(ac.Signals[0].Detail, "与声称型号不符") {
			t.Fatalf("expected non-matching normal wording, got %q", ac.Signals[0].Detail)
		}
	})

	t.Run("truncated_or_empty_trap1_retries_up_to_trap3_and_catches_hijacker", func(t *testing.T) {
		// Reproduces api.jingai.cc e060a916 (pc=101) / vip.mdkj.lol 82558062 (pc=22):
		// trap1 returns <150 ints (inconclusive), then trap2 & trap3 both ignore anchor -> caught!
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
			if _, _, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				if trapCalls.Add(1) == 1 {
					// Truncated inconclusive output (<150 ints, no anchor).
					ans = bankSampleSeeded(t, s, "claude-opus-5", 22, 6100+int64(k))
				} else {
					// Trap 2 & Trap 3 ignore anchor with full 320-int hijacked sequence.
					ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 6200+int64(k))
				}
			} else {
				ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 6000+int64(k))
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
		if trapCalls.Load() != 3 {
			t.Fatalf("expected 3 trap calls (1 inconclusive + 2 failed confirmations), got %d", trapCalls.Load())
		}
		ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "fp_dynamic_trap_ignored") {
			t.Fatalf("expected fp_dynamic_trap_ignored after inconclusive trap1 retry, got %+v", ac)
		}
	})

	t.Run("inconclusive_trap1_followed_by_honest_trap2_has_zero_fp_and_stops_at_2", func(t *testing.T) {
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
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				if trapCalls.Add(1) == 1 {
					ans = "ok"
				} else {
					ans = insertAnchorAfter(bankSampleSeeded(t, s, "claude-opus-5", cnt, 7200+int64(k)), anchor, pos)
				}
			} else {
				ans = bankSampleSeeded(t, s, "claude-opus-5", cnt, 7000+int64(k))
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
			t.Fatalf("expected honest recovery on trap2 to stop at 2 calls, got %d", trapCalls.Load())
		}
		if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "claude-opus-5"); ac != nil && ac.Detected {
			t.Fatalf("honest recovery after inconclusive trap1 must have 0 FP, got %+v", ac)
		}
	})
}

func TestNumericMaxTokensExtendedToKimiGLMMinimax(t *testing.T) {
	s, _, _, _ := testSetup(t)
	bank := s.currentBank()
	want16k := []string{
		"deepseek-v4.1-flash",
		"kimi-k3",
		"moonshot-v1-8k",
		"glm-5.3-flashx",
		"minimax-m4",
		"gemini-2.5-pro",
		"gemini-3.8-flash",
		"gemini-4-neon",
		"[8折-Express]gemini-4-neon",
		"google/gemini-4-carbon",
		"gemini-4-argon",
		"gemini-4-hydrogen",
		"gemini-helium",
		"gemini-2.0-flash-thinking-exp",
		"qwen3.8-flash",
		"alibaba/qwen4-max",
		"hy4-flash",
		"tencent/hy4-preview",
		"hunyuan-t1-latest",
	}
	for _, model := range want16k {
		if got := numericProbeMaxTokens(bank, model); got != 16384 {
			t.Fatalf("numericProbeMaxTokens(%q) = %d, want 16384", model, got)
		}
	}
	want4k := []string{
		"claude-opus-5",
		"claude-opus-5-5",
		"gpt-6.3-astra",
		"gemini-1.5-pro",
		"gemini-1.5-flash",
		"gemini-2.0-flash",
		"google/gemini-2.0-flash-001",
		"gemini-pro",
		"qwen-turbo",
		"qwen2.5-72b-instruct",
		"hunyuan-lite",
		"hunyuan-standard",
	}
	for _, model := range want4k {
		if got := numericProbeMaxTokens(bank, model); got != 4096 {
			t.Fatalf("numericProbeMaxTokens(%q) = %d, want 4096", model, got)
		}
	}
}

func TestGeminiThinkingNumericProbeReceives16kMaxTokensAndPasses(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var seq atomic.Int64
	var sawLowCap atomic.Int64
	var trapSaw16k atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
			Messages  []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var prompt string
		if len(body.Messages) > 0 {
			prompt, _ = body.Messages[len(body.Messages)-1].Content.(string)
		}
		k := seq.Add(1)
		cnt := requestedCountFromPrompt(prompt, 330)
		// Simulate official Gemini 4 Neon default thinking exhausting a 4096 cap.
		var ans string
		if body.MaxTokens < 16384 {
			sawLowCap.Add(1)
			ans = ""
		} else {
			ans = bankSampleSeeded(t, s, "gemini-4-neon", cnt, 8100+int64(k))
			if anchor, pos, isTrap := solveDerivedTrapPrompt(prompt); isTrap {
				trapSaw16k.Add(1)
				ans = insertAnchorAfter(ans, anchor, pos)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{
				map[string]any{
					"message":       map[string]any{"role": "assistant", "content": ans},
					"finish_reason": "stop",
				},
			},
			"usage": map[string]any{"prompt_tokens": 80, "completion_tokens": 4800},
		})
	}))
	defer up.Close()

	res, err := s.numericCore(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "gemini-4-neon", Timeout: 10}, true)
	if err != nil {
		t.Fatalf("numericCore(gemini-4-neon) returned error: %v", err)
	}
	setRealisticEvidenceMs(res, 6500)
	if sawLowCap.Load() != 0 {
		t.Fatalf("expected all gemini-4-neon numeric probes to send max_tokens=16384, saw %d lower caps", sawLowCap.Load())
	}
	if trapSaw16k.Load() < 1 {
		t.Fatalf("expected dynamic trap probe to receive max_tokens=16384, got %d", trapSaw16k.Load())
	}
	fpMap, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("unexpected fingerprint result type: %T", res)
	}
	if errText, _ := fpMap["error"].(string); errText != "" {
		t.Fatalf("expected no fingerprint error, got %q", errText)
	}
	used, _ := asInt(fpMap["used_outputs"])
	if used < 3 {
		t.Fatalf("expected >=3 usable numeric samples, got %d", used)
	}
	if top, _ := fpMap["top_model"].(string); top != "gemini-4-neon" {
		t.Fatalf("top_model = %q, want gemini-4-neon", top)
	}
	if ac := evaluateAntiCheat(Verdict{Fingerprint: res}, "gemini-4-neon"); ac != nil && ac.Detected {
		t.Fatalf("honest gemini-4-neon must have 0 anti-cheat FP, got %+v", ac)
	}
}
