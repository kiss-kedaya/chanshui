package tokeninflation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	mathrand "math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
)

func TestEstimateTokensDeepSeekHeuristic(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	// 100 ASCII chars * 0.3 = 30
	if got := EstimateTokens(strings.Repeat("a", 100)); got != 30 {
		t.Fatalf("100 en = %d, want 30", got)
	}
	// 100 Chinese chars * 0.6 = 60
	if got := EstimateTokens(strings.Repeat("中", 100)); got != 60 {
		t.Fatalf("100 zh = %d, want 60", got)
	}
	// Mixed: 50 ASCII (15) + 50 Chinese (30) = 45
	if got := EstimateTokens(strings.Repeat("a", 50) + strings.Repeat("中", 50)); got != 45 {
		t.Fatalf("mixed = %d, want 45", got)
	}
}

func mockMessagesServer(t *testing.T, inMult, outMult float64, fixedInject int, tier3OutMult float64) (*httptest.Server, *int, *[]int) {
	t.Helper()
	var calls int
	var msgCounts []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode: %v", err)
			w.WriteHeader(400)
			return
		}
		msgCounts = append(msgCounts, len(body.Messages))
		estIn := 0
		for _, m := range body.Messages {
			if s, ok := m.Content.(string); ok {
				estIn += EstimateTokens(s)
			}
		}
		// Return plausible prose matching each tier's output range
		outSentences := 2
		if calls == 2 {
			outSentences = 12
		} else if calls == 3 {
			outSentences = 46
		}
		var out strings.Builder
		for i := 0; i < outSentences; i++ {
			if i > 0 {
				out.WriteByte(' ')
			}
			out.WriteString(englishCorpus[i%len(englishCorpus)])
		}
		ans := out.String()
		estOut := EstimateTokens(ans)
		curOutMult := outMult
		if calls == 3 && tier3OutMult > 0 {
			curOutMult = tier3OutMult
		}
		repIn := int(math.Round(float64(estIn)*inMult)) + fixedInject
		repOut := int(math.Round(float64(estOut) * curOutMult))

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          fmt.Sprintf("msg_%d", calls),
			"type":        "message",
			"role":        "assistant",
			"stop_reason": "end_turn",
			"content":     []map[string]any{{"type": "text", "text": ans}},
			"usage": map[string]any{
				"input_tokens":  repIn,
				"output_tokens": repOut,
			},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &msgCounts
}

func TestRunThreeTurnContinuousNormal(t *testing.T) {
	srv, calls, msgCounts := mockMessagesServer(t, 1.05, 1.08, 8, 0)
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}

	res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(42)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if *calls != 3 {
		t.Fatalf("want 3 requests, got %d", *calls)
	}
	// Continuous multi-turn: 1 message, then 3 messages, then 5 messages.
	wantCounts := []int{1, 3, 5}
	for i, want := range wantCounts {
		if (*msgCounts)[i] != want {
			t.Fatalf("turn %d message count = %d, want %d (counts=%v)", i+1, (*msgCounts)[i], want, *msgCounts)
		}
	}
	if len(res.Rounds) != 3 {
		t.Fatalf("rounds len = %d, want 3", len(res.Rounds))
	}
	wantRanges := []string{"10-100", "100-1000", "1000-10000"}
	for i, r := range res.Rounds {
		if r.Range != wantRanges[i] {
			t.Fatalf("round %d range = %q, want %q", i+1, r.Range, wantRanges[i])
		}
		if r.EstimatedInput < defaultTiers[i].RangeMin || r.EstimatedInput > defaultTiers[i].RangeMax {
			t.Fatalf("round %d estIn=%d outside [%d,%d]", i+1, r.EstimatedInput, defaultTiers[i].RangeMin, defaultTiers[i].RangeMax)
		}
		if r.InputInflationPct == nil || r.OutputInflationPct == nil {
			t.Fatalf("round %d missing inflation pct: %+v", i+1, r)
		}
	}
	if res.Status != "normal" {
		t.Fatalf("status = %q, want normal (reason=%s, inPct=%v, outPct=%v)", res.Status, res.Reason, res.InputInflationPct, res.OutputInflationPct)
	}
}

func TestRunDetectsFiftyPercentInflation(t *testing.T) {
	srv, calls, _ := mockMessagesServer(t, 1.50, 1.50, 0, 0)
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}

	res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(7)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if *calls != 3 {
		t.Fatalf("calls = %d, want 3", *calls)
	}
	if res.Status != "inflated" {
		t.Fatalf("status = %q, want inflated (reason=%s)", res.Status, res.Reason)
	}
	if res.InputInflationPct == nil || *res.InputInflationPct < 45 || *res.InputInflationPct > 55 {
		t.Fatalf("input inflation pct = %v, want ~50%%", res.InputInflationPct)
	}
	if res.OutputInflationPct == nil || *res.OutputInflationPct < 45 || *res.OutputInflationPct > 55 {
		t.Fatalf("output inflation pct = %v, want ~50%%", res.OutputInflationPct)
	}
	if res.DeltaInputInflationPct == nil || *res.DeltaInputInflationPct < 45 || *res.DeltaInputInflationPct > 55 {
		t.Fatalf("delta input inflation pct = %v, want ~50%%", res.DeltaInputInflationPct)
	}
}

func TestRunDetectsHighTierOnlyOutputInflation(t *testing.T) {
	// Mimics relays that stay ~0.85x on small turns but inflate +50% on 1000-10000 output.
	srv, _, _ := mockMessagesServer(t, 1.0, 0.85, 0, 1.50)
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}

	res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(99)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if res.Status != "inflated" {
		t.Fatalf("status = %q, want inflated for high-tier +50%% output", res.Status)
	}
	if res.MaxOutputInflationPct == nil || *res.MaxOutputInflationPct < 45 {
		t.Fatalf("max output pct = %v, want >= 45", res.MaxOutputInflationPct)
	}
}

func TestRunStopsEarlyOnPermanentAuthError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"invalid key"}}`))
	}))
	defer srv.Close()

	gw := gateway.Client{BaseURL: srv.URL, Key: "bad", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "claude-opus-4-8", 10, mathrand.New(mathrand.NewSource(1)))
	if err == nil {
		t.Fatal("expected error on 401")
	}
	if calls != 1 {
		t.Fatalf("permanent 401 should stop after 1 call, got %d", calls)
	}
	if res.Status != "unknown" {
		t.Fatalf("status = %q, want unknown", res.Status)
	}
}

func TestRunFixedPromptOverheadDoesNotTriggerFalseInflation(t *testing.T) {
	// Fixed +600 prompt overhead with 1.0x slope: Round 2 absolute InputInflationPct is >+100%,
	// but multi-round delta_input_inflation_pct is ~0%, so status must stay normal.
	srv, _, _ := mockMessagesServer(t, 1.0, 1.0, 600, 0)
	gw := gateway.Client{BaseURL: srv.URL, Key: "test-key", HTTP: srv.Client(), NoRetry: true}
	res, err := RunWithRand(context.Background(), gw, "claude-opus-5-5", 10, mathrand.New(mathrand.NewSource(42)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if res.Status != "normal" {
		t.Fatalf("fixed overhead with 0%% slope falsely flagged as %q (reason=%s, din=%v)", res.Status, res.Reason, res.DeltaInputInflationPct)
	}

	// Compressed tokenizer (0.65x input, 0.72x output) + fixed +400 overhead (GPT-6 / Gemini-4 live pattern):
	// Round 2 absolute ratio exceeds +35%, but delta_input_inflation_pct is ~-35% -> must stay normal.
	srv2, _, _ := mockMessagesServer(t, 0.65, 0.72, 400, 0)
	gw2 := gateway.Client{BaseURL: srv2.URL, Key: "test-key", Mode: "anthropic", HTTP: srv2.Client(), NoRetry: true}
	res2, err := RunWithRand(context.Background(), gw2, "gpt-6-sol", 10, mathrand.New(mathrand.NewSource(42)))
	if err != nil {
		t.Fatalf("RunWithRand error: %v", err)
	}
	if res2.Status != "normal" {
		t.Fatalf("negative slope with fixed overhead falsely flagged as %q (reason=%s, din=%v)", res2.Status, res2.Reason, res2.DeltaInputInflationPct)
	}
}
