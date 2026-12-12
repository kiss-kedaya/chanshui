package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
)

func TestIQVisionOnlyModeSchedulesAndScoresOnlyIQAndVision(t *testing.T) {
	var totalCalls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalCalls.Add(1)
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_ok",
			"type":        "message",
			"role":        "assistant",
			"content":     []any{map[string]string{"type": "text", "text": "最终答案: 21"}},
			"usage":       map[string]int{"input_tokens": 40, "output_tokens": 20},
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
	defer s.Close()

	body := Request{
		BaseURL:      up.URL,
		Key:          "test-api-key-12345",
		Model:        "claude-opus-5-5",
		Timeout:      15,
		Cache:        true,
		Conversation: true,
		ClaudeDeep:   true,
		ForceCache:   true,
		IQVisionOnly: true,
	}
	w := post(t, s, "/api/detect", body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var created struct {
		TaskID   string `json:"task_id"`
		ReportID string `json:"report_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(10 * time.Second)
	var final SavedReportView
	for time.Now().Before(deadline) {
		rr := httptest.NewRequest(http.MethodGet, "/api/reports/"+created.ReportID, nil)
		rw := httptest.NewRecorder()
		s.Handler().ServeHTTP(rw, rr)
		if rw.Code == http.StatusOK {
			_ = json.Unmarshal(rw.Body.Bytes(), &final)
			if final.Status == "done" || final.Status == "partial" {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if final.Status != "done" && final.Status != "partial" {
		t.Fatalf("task did not finish: status=%q", final.Status)
	}
	if len(final.Probes) != 10 {
		t.Fatalf("want exactly 10 probes (vision + Q1..Q9), got %d: %+v", len(final.Probes), final.Probes)
	}
	for _, p := range final.Probes {
		if p.ID != "vision" && !strings.HasPrefix(p.ID, "Q") {
			t.Fatalf("unexpected non-IQ/vision probe scheduled: %+v", p)
		}
	}
	if len(final.Verdict.Sections) != 2 || final.Verdict.Sections[0] != "iq" || final.Verdict.Sections[1] != "vision" {
		t.Fatalf("verdict.sections = %v, want [iq vision]", final.Verdict.Sections)
	}
	if final.Verdict.Fingerprint != nil || final.Verdict.Injection != nil || final.Verdict.Tools != nil || final.Verdict.Web != nil || final.Verdict.Knowledge != nil || final.Verdict.Thinking != nil || final.Verdict.Cache != nil || final.Verdict.ClaudeDeep != nil || final.Verdict.ForceCache != nil {
		t.Fatalf("unselected sections must stay nil, got verdict=%+v", final.Verdict)
	}
	if final.Verdict.IQ == nil || final.Verdict.Vision == nil {
		t.Fatalf("IQ and Vision must be populated: iq=%v vision=%v", final.Verdict.IQ, final.Verdict.Vision)
	}
	totBytes, _ := json.Marshal(final.Verdict.Total)
	var total integrity.Total
	if err := json.Unmarshal(totBytes, &total); err != nil {
		t.Fatal(err)
	}
	var applicable []string
	coeffSum := 0
	for _, p := range total.Parts {
		if p.Applicable {
			applicable = append(applicable, p.Key)
			coeffSum += p.Coefficient
		}
	}
	if strings.Join(applicable, ",") != "iq,vision" || coeffSum != 100 {
		t.Fatalf("applicable=%v coeffSum=%d, want iq,vision summing to 100", applicable, coeffSum)
	}
	if total.Mode != "ability" {
		t.Fatalf("iq_vision_only total.Mode = %q, want ability", total.Mode)
	}
	if final.Verdict.ScoringVersion != "2026-12-13-v11-channel-split" {
		t.Fatalf("scoring_version = %q, want 2026-12-13-v11-channel-split", final.Verdict.ScoringVersion)
	}
	if final.Verdict.Capability == nil {
		t.Fatalf("expected capability summary on iq_vision_only run")
	}
}

type SavedReportView struct {
	Status  string  `json:"status"`
	Probes  []Probe `json:"probes"`
	Verdict Verdict `json:"verdict_json"`
}

func TestIQVisionOnlyRetryPreservesScopedTotal(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_retry",
			"type":        "message",
			"role":        "assistant",
			"content":     []any{map[string]string{"type": "text", "text": "最终答案: 7"}},
			"usage":       map[string]int{"input_tokens": 30, "output_tokens": 10},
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
	defer s.Close()

	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID: "retry-iqv", ReportID: "retry-iqv", Status: "partial", Model: "claude-opus-5-5", BaseURL: up.URL,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		cancel:    cancel,
		questions: []iq.Question{
			{ID: "Q1", Title: "谎言排查", Prompt: "q1", MaxScore: 10, Answer: "7"},
			{ID: "vision", Title: "K线读数", Prompt: "vis", MaxScore: 10, Answer: "100"},
		},
		Probes: []Probe{
			{ID: "vision", Name: "识图能力", Status: "done"},
			{ID: "Q1", Name: "谎言排查", Status: "queued"},
		},
		Verdict: Verdict{
			Sections: []string{"iq", "vision"},
			Timing:   &Timing{StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Runs: 1},
			Vision: map[string]any{
				"score": 100, "max": 100, "recognized": true, "correct": true,
			},
		},
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-opus-5-5", BaseURL: up.URL, Key: "test-api-key-12345", Timeout: 10}, map[string]bool{"Q1": true})

	if task.Verdict.Fingerprint != nil || task.Verdict.Thinking != nil {
		t.Fatalf("retry of iq_vision_only task ran unselected probes: %+v", task.Verdict)
	}
	total, ok := task.Verdict.Total.(integrity.Total)
	if !ok {
		t.Fatalf("total missing: %#v", task.Verdict.Total)
	}
	var applicable []string
	for _, p := range total.Parts {
		if p.Applicable {
			applicable = append(applicable, p.Key)
		}
	}
	if strings.Join(applicable, ",") != "iq,vision" {
		t.Fatalf("retry total applicable=%v, want [iq vision]", applicable)
	}
	if total.Mode != "ability" {
		t.Fatalf("retry total.Mode = %q, want ability", total.Mode)
	}
}

func TestIQVisionOnlyBlockedDomainStaysScoped(t *testing.T) {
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

	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{
		ID: "blk-iqv", ReportID: "blk-iqv", Status: "running", Model: "claude-opus-5-5", BaseURL: "https://jaaak.cc",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		cancel:    cancel,
		Probes:    []Probe{{ID: "vision", Name: "识图能力", Status: "queued"}, {ID: "Q1", Name: "Q1", Status: "queued"}},
		Verdict:   Verdict{Sections: []string{"iq", "vision"}},
		answers:   map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-opus-5-5", BaseURL: "https://jaaak.cc", Key: "test-api-key-12345", Timeout: 10, IQVisionOnly: true}, map[string]bool{"iq": true, "vision": true, "Q1": true})

	if task.Verdict.Fingerprint != nil || task.Verdict.Injection != nil || task.Verdict.Tools != nil || task.Verdict.Thinking != nil {
		t.Fatalf("blocked iq_vision_only task should not populate unselected cards: %+v", task.Verdict)
	}
	total, ok := task.Verdict.Total.(integrity.Total)
	if !ok || total.Score != 0 {
		t.Fatalf("blocked total = %#v, want score 0", task.Verdict.Total)
	}
	var applicable []string
	for _, p := range total.Parts {
		if p.Applicable {
			applicable = append(applicable, p.Key)
		}
	}
	if strings.Join(applicable, ",") != "iq,vision" {
		t.Fatalf("blocked applicable=%v, want [iq vision]", applicable)
	}
	if total.Mode != "ability" {
		t.Fatalf("blocked total.Mode = %q, want ability", total.Mode)
	}
}
