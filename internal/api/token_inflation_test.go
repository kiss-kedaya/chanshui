package api

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kiss-kedaya/chanshui/internal/tokeninflation"
)

func TestPublicAuditTokenInflationSectionNonScoring(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		// Tokenize using claude_new calibrated rate (~0.331 tok/char) and inflate 1.50x.
		trueIn := 0
		for _, m := range body.Messages {
			if s, ok := m.Content.(string); ok {
				if s == "Hi" || s == "OK" {
					trueIn += 1
				} else {
					trueIn += int(math.Round(float64(utf8.RuneCountInString(s)) * 0.331))
				}
			}
		}
		trueIn += (len(body.Messages) / 2) * 7

		replyText := "OK"
		if n == 1 {
			replyText = "Hello!"
		} else if n == 2 {
			replyText = strings.Repeat("Clear harbor winds moved across the stone pier at dawn. ", 24)
		}
		trueOut := 1
		if replyText != "OK" {
			trueOut = int(math.Round(float64(utf8.RuneCountInString(replyText)) * 0.331))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_ti",
			"type":        "message",
			"role":        "assistant",
			"stop_reason": "end_turn",
			"content":     []map[string]any{{"type": "text", "text": replyText}},
			"usage": map[string]any{
				"input_tokens":  int(math.Round(float64(trueIn)*1.50)) + 10,
				"output_tokens": int(math.Round(float64(trueOut) * 1.50)),
				"output_tokens_details": map[string]any{
					"thinking_tokens": 0,
				},
			},
		})
	}))
	defer up.Close()

	s, _, _, _ := testSetup(t)
	s.opts.HTTP = up.Client()
	s.httpClient = up.Client()

	body := `{"base_url":"` + up.URL + `","api_key":"test-key","model":"claude-opus-4-8","timeout":10,"sections":["token_inflation"]}`
	res := postPublic(s, body, "198.51.100.7:1234")
	if res.Code != 202 {
		t.Fatalf("create %d %s", res.Code, res.Body.String())
	}
	var created struct {
		ID       string   `json:"id"`
		Sections []string `json:"sections"`
		PollURL  string   `json:"poll_url"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Sections) != 1 || created.Sections[0] != "token_inflation" {
		t.Fatalf("sections = %+v", created.Sections)
	}

	deadline := time.Now().Add(5 * time.Second)
	var final struct {
		Status  string  `json:"status"`
		Probes  []Probe `json:"probes"`
		Verdict struct {
			TokenInflation *tokeninflation.Result `json:"token_inflation"`
			Total          *struct {
				Parts []struct {
					Key        string `json:"key"`
					Applicable bool   `json:"applicable"`
				} `json:"parts"`
			} `json:"total"`
		} `json:"verdict"`
	}
	for time.Now().Before(deadline) {
		r := httptest.NewRequest(http.MethodGet, created.PollURL, nil)
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, r)
		_ = json.Unmarshal(w.Body.Bytes(), &final)
		if final.Status == "done" || final.Status == "partial" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if final.Status != "done" {
		t.Fatalf("final status = %q, probes = %+v", final.Status, final.Probes)
	}
	// 4 standard turns + conditional T5 confirm triggered by 1.50x payload inflation.
	if calls.Load() != 5 {
		t.Fatalf("expected 5 upstream requests for 1.5x inflated token_inflation, got %d", calls.Load())
	}
	if final.Verdict.TokenInflation == nil {
		t.Fatal("missing verdict.token_inflation")
	}
	if final.Verdict.TokenInflation.Method != tokeninflation.MethodName {
		t.Fatalf("method = %q, want %q", final.Verdict.TokenInflation.Method, tokeninflation.MethodName)
	}
	if final.Verdict.TokenInflation.Status != "inflated" {
		t.Fatalf("status = %q, want inflated (reason=%s)", final.Verdict.TokenInflation.Status, final.Verdict.TokenInflation.Reason)
	}
	if !final.Verdict.TokenInflation.ConfirmTurnUsed {
		t.Fatal("expected confirm_turn_used = true on 1.5x inflation")
	}
	if len(final.Verdict.TokenInflation.Rounds) != 5 {
		t.Fatalf("rounds = %d, want 5", len(final.Verdict.TokenInflation.Rounds))
	}
	if final.Verdict.Total != nil {
		for _, p := range final.Verdict.Total.Parts {
			if p.Key == "token_inflation" || p.Applicable {
				t.Fatalf("token_inflation must stay non-scoring; got total parts: %+v", final.Verdict.Total.Parts)
			}
		}
	}
}
