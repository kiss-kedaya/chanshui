package api

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// bankSample renders n numbers drawn from the bank distribution of modelID so
// the probe's own attribution can reach the confidence target early.
func bankSample(t *testing.T, s *Server, modelID string, n int) string {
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
	r := rand.New(rand.NewSource(11))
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

func TestNumericSelectsStreamByProtocol(t *testing.T) {
	for _, tc := range []struct {
		mode, model, path string
		stream            bool
	}{
		{"auto", "gpt-6-astra", "/v1/responses", true},
		{"auto", "claude-opus-5", "/v1/messages", false},
		{"chat", "claude-opus-5", "/v1/chat/completions", true},
		{"anthropic", "gpt-6-astra", "/v1/messages", false},
		{"auto", "gpt-6-sol", "/v1/responses", true},
		{"auto", "claude-sonnet-5", "/v1/messages", false},
	} {
		t.Run(tc.mode+"-"+tc.model, func(t *testing.T) {
			s, _, _, _ := testSetup(t)
			var calls atomic.Int32
			answer := bankSample(t, s, tc.model, 315)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct{ Stream bool }
				json.NewDecoder(r.Body).Decode(&body)
				if body.Stream != tc.stream {
					t.Errorf("stream=%v want %v", body.Stream, tc.stream)
				}
				if r.URL.Path != tc.path {
					t.Errorf("path=%s want %s", r.URL.Path, tc.path)
				}
				var response any
				switch tc.path {
				case "/v1/responses":
					response = map[string]any{"status": "completed", "output": []any{map[string]any{"content": []any{map[string]string{"type": "output_text", "text": answer}}}}}
				case "/v1/messages":
					response = map[string]any{"content": []any{map[string]string{"type": "text", "text": answer}}}
				default:
					response = map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}, "finish_reason": "stop"}}}
				}
				json.NewEncoder(w).Encode(response)
			}))
			defer up.Close()
			result, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL, Mode: tc.mode}, Request{Model: tc.model, Timeout: 10})
			if err != nil {
				t.Fatal(err)
			}
			out := result.(map[string]any)
			used, _ := out["used_outputs"].(int)
			reqs, _ := out["requests"].(int)
			if used < 3 || reqs > 10 || int(calls.Load()) < reqs {
				t.Fatalf("outputs=%v requests=%v calls=%d", out["used_outputs"], out["requests"], calls.Load())
			}
			if reached, _ := out["confidence_reached"].(bool); reached && reqs != 3 {
				t.Fatalf("stopped late despite reaching confidence: requests=%d", reqs)
			}
		})
	}
}

func TestNumericStopsAfterExhaustedRequestErrors(t *testing.T) {
	for _, status := range []int{400, 401, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			s, _, _, _ := testSetup(t)
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				fmt.Fprint(w, `{"error":{"message":"rejected"}}`)
			}))
			defer up.Close()
			result, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL, RetryDelay: time.Millisecond}, Request{Model: "claude-opus-5", Timeout: 10})
			out := result.(map[string]any)
			wantCalls := int32(3)
			if status == 500 {
				wantCalls *= gateway.RetryCount + 1
			}
			if err == nil || out["requests"] != 3 || out["used_outputs"] != 0 || calls.Load() != wantCalls {
				t.Fatalf("err=%v requests=%v outputs=%v calls=%d want %d", err, out["requests"], out["used_outputs"], calls.Load(), wantCalls)
			}
			if len(out["evidence"].([]any)) != 3 {
				t.Fatal("lost failed evidence")
			}
		})
	}
}

func TestFailedNumericJobRemainsRetryable(t *testing.T) {
	s, _, _, _ := testSetup(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{Source: "api", Status: "running", Verdict: Verdict{}, Probes: []Probe{{ID: "fingerprint", Status: "queued"}}, cancel: cancel}
	s.run(ctx, task, Request{Model: "claude-opus-5", BaseURL: up.URL, Timeout: 10}, map[string]bool{"fingerprint": true})
	if task.Status != "partial" || task.Probes[0].Status != "error" || task.Probes[0].Error == "" {
		t.Fatalf("status=%s probe=%+v", task.Status, task.Probes[0])
	}
}

func TestNumericResamplesInvalidAnswersWithinChallengeBudget(t *testing.T) {
	for _, recover := range []bool{false, true} {
		t.Run(fmt.Sprint(recover), func(t *testing.T) {
			s, _, _, _ := testSetup(t)
			var calls atomic.Int32
			valid := bankSample(t, s, "claude-opus-5", 315)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				answer := "not a numeric sample"
				if calls.Add(1) > 3 && recover {
					answer = valid
				}
				json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]string{"type": "text", "text": answer}}})
			}))
			defer up.Close()
			result, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "claude-opus-5", Timeout: 10})
			out := result.(map[string]any)
			if recover {
				if err != nil || out["used_outputs"] != 3 || out["requests"] != 6 {
					t.Fatalf("err=%v outputs=%v requests=%v", err, out["used_outputs"], out["requests"])
				}
			} else if err == nil || out["used_outputs"] != 0 || calls.Load() != 10 {
				t.Fatalf("err=%v outputs=%v calls=%d", err, out["used_outputs"], calls.Load())
			}
		})
	}
}

func TestNumericAliasUsesFamilyBaselineAndKeepsSamplingOnMismatch(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var calls atomic.Int32
	answer := bankSample(t, s, "deepseek-v4-flash", 315)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]string{"content": answer},
				"finish_reason": "stop",
			}},
		})
	}))
	defer up.Close()
	// Requesting "deepseek-flash" (canonicalized to v4.1-flash) against a
	// "deepseek-v4-flash" sample is a non-match with TopProb < 0.999 after 3
	// samples, so the loop must NOT early-stop at 0.90 and must sample up to 10.
	result, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "deepseek-flash", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	out := result.(map[string]any)
	if out["basis"] != "numeric" || out["top_model"] == "" {
		t.Fatalf("alias did not use numeric family baseline: %+v", out)
	}
	used, _ := out["used_outputs"].(int)
	if used <= 3 {
		t.Fatalf("mismatched candidate stopped prematurely at %d outputs (prob=%v)", used, out["top_prob"])
	}

	// Claiming the matching model "deepseek-v4-flash" early-stops at 3 once TopProb >= 0.90.
	calls.Store(0)
	matchedRes, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: "deepseek-v4-flash", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	matchedOut := matchedRes.(map[string]any)
	if matchedOut["basis"] != "numeric" || matchedOut["used_outputs"] != 3 || calls.Load() != 3 {
		t.Fatalf("matched model should early-stop at 3: used=%v calls=%d prob=%v", matchedOut["used_outputs"], calls.Load(), matchedOut["top_prob"])
	}
}

func TestNumericDeepSeekOmitsReasoningEffort(t *testing.T) {
	s, _, _, _ := testSetup(t)
	answer := bankSample(t, s, "deepseek-v4-flash", 315)
	var sawReasoningEffort atomic.Bool
	var sawMaxTokens atomic.Int64
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["reasoning_effort"]; ok {
			sawReasoningEffort.Store(true)
		}
		if mt, ok := body["max_tokens"].(float64); ok {
			sawMaxTokens.Store(int64(mt))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]string{"content": answer},
				"finish_reason": "stop",
			}},
		})
	}))
	defer up.Close()
	result, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL, DefaultEffort: "high"}, Request{Model: "deepseek-flash", Timeout: 10})
	if err != nil {
		t.Fatal(err)
	}
	if sawReasoningEffort.Load() {
		t.Fatal("numeric DeepSeek probe must omit reasoning_effort to match upstream baselines and prevent runaway loops")
	}
	if sawMaxTokens.Load() != 16384 {
		t.Fatalf("max_tokens = %d, want 16384", sawMaxTokens.Load())
	}
	out := result.(map[string]any)
	if out["basis"] != "numeric" {
		t.Fatalf("basis = %v, want numeric", out["basis"])
	}
}

func TestNumericMismatchNeverEarlyStopsAtThreeSamples(t *testing.T) {
	s, _, _, _ := testSetup(t)
	bank := s.currentBank()
	claimed := "gpt-6.3-astra"
	skewed := "gpt-5.6-luna"
	genuineAns := bankSample(t, s, claimed, 315)
	skewedAns := ""
	var first3 fingerprint.Attribution
	for seed := int64(1); seed <= 200; seed++ {
		cand := bankSampleSeeded(t, s, skewed, 315, seed)
		attr := fingerprint.Attribute([]fingerprint.Output{
			{Text: cand, ExpectedCount: 315},
			{Text: cand, ExpectedCount: 315},
			{Text: cand, ExpectedCount: 315},
		}, bank)
		if attr.TopModel == skewed && attr.TopProb >= 0.999 {
			skewedAns = cand
			first3 = attr
			break
		}
	}
	if skewedAns == "" {
		t.Fatalf("test precondition failed: no deterministic seed reached %s >= 0.999 on 3 samples", skewed)
	}
	if first3.TopModel != skewed || first3.TopProb < 0.999 {
		t.Fatalf("test precondition failed: 3 skewed samples got %s (prob=%.6f), want %s >= 0.999", first3.TopModel, first3.TopProb, skewed)
	}

	t.Run("honest_recovers_after_three_sample_fluke", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			ans := genuineAns
			if n <= 3 {
				ans = skewedAns
			}
			json.NewEncoder(w).Encode(map[string]any{
				"status": "completed",
				"output": []any{map[string]any{"content": []any{map[string]string{"type": "output_text", "text": ans}}}},
			})
		}))
		defer up.Close()

		res, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: claimed, Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		out := res.(map[string]any)
		used, _ := out["used_outputs"].(int)
		if used <= 3 || calls.Load() <= 3 {
			t.Fatalf("mismatched batch stopped prematurely at 3 samples: used=%d calls=%d top=%v prob=%v", used, calls.Load(), out["top_model"], out["top_prob"])
		}
		topProb, _ := out["top_prob"].(float64)
		if out["top_model"] != claimed && topProb >= 0.999 {
			t.Fatalf("3-sample fluke should not remain >= 0.999 after sampling genuine responses: top=%v prob=%.6f used=%d", out["top_model"], topProb, used)
		}
		tot := buildTotalFor(Verdict{Fingerprint: out}, claimed, map[string]bool{"fingerprint": true})
		if tot.Score != 100 {
			t.Fatalf("recovered honest channel should score 100, got %d (%+v)", tot.Score, tot.Parts)
		}
	})

	t.Run("sustained_substitution_samples_to_10_and_zeroes", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			json.NewEncoder(w).Encode(map[string]any{
				"status": "completed",
				"output": []any{map[string]any{"content": []any{map[string]string{"type": "output_text", "text": skewedAns}}}},
			})
		}))
		defer up.Close()

		res, err := s.numeric(context.Background(), gateway.Client{BaseURL: up.URL}, Request{Model: claimed, Timeout: 10})
		if err != nil {
			t.Fatal(err)
		}
		out := res.(map[string]any)
		used, _ := out["used_outputs"].(int)
		if used != 10 || calls.Load() != 10 {
			t.Fatalf("sustained mismatch must sample full 10 before conviction: used=%d calls=%d top=%v prob=%v", used, calls.Load(), out["top_model"], out["top_prob"])
		}
		if out["top_model"] != skewed {
			t.Fatalf("expected top_model=%s, got %v (prob=%v)", skewed, out["top_model"], out["top_prob"])
		}
		tot := buildTotalFor(Verdict{Fingerprint: out}, claimed, map[string]bool{"fingerprint": true})
		if tot.Score != 0 {
			t.Fatalf("sustained 10-sample substitution must zero fingerprint score, got %d (%+v)", tot.Score, tot.Parts)
		}
	})
}
