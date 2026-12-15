package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTokenizerAndIdentitySignalsRunCleanlyInFastAuditWithoutPartialOnSkip(t *testing.T) {
	s, _, _, _ := testSetup(t)

	// Simulate an upstream that answers Messages for Claude probes cleanly,
	// omits usage on tokenizer probes (must skip without failing task to partial),
	// and returns a clean Claude Opus 5.5 named 400 on between_tools/forced_tool.
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if _, hasThinking := body["thinking"]; hasThinking {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support between_tools"},
			})
			return
		}
		if tc, ok := body["tool_choice"].(map[string]any); ok && tc["type"] == "any" {
			w.WriteHeader(400)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "claude-opus-5-5 does not support forced tool_choice"},
			})
			return
		}
		// Standard Messages response without usage -> tokenizer skips cleanly,
		// output_cap accepts 10000000 as 5.x.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":          "msg_test_1",
			"stop_reason": "end_turn",
			"content":     []any{map[string]any{"type": "text", "text": "OK"}},
		})
	}))
	defer up.Close()

	q := Request{
		BaseURL: up.URL,
		Key:     "test-key",
		Model:   "claude-opus-5-5",
		Timeout: 15,
	}
	task := &Task{
		ID:        "tok_id_e2e_test",
		Status:    "running",
		BaseURL:   q.BaseURL,
		Model:     q.Model,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		ExpiresAt: time.Now().Add(time.Hour).Unix(),
		Probes: []Probe{
			{ID: "tokenizer", Name: "分词器探测", Status: "queued"},
			{ID: "identity_signals", Name: "API 物理身份", Status: "queued"},
		},
		answers: map[string]QuestionResult{},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	task.cancel = cancel
	defer cancel()

	selected := map[string]bool{"tokenizer": true, "identity_signals": true}
	s.run(ctx, task, q, selected)

	if task.Status != "done" {
		t.Fatalf("expected task status=done even when tokenizer skips due to missing usage, got %q (probes=%+v)", task.Status, task.Probes)
	}
	raw, err := json.Marshal(task.Verdict)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Tokenizer struct {
			Status string `json:"status"`
		} `json:"tokenizer"`
		IdentitySignals struct {
			Family     string `json:"family"`
			Status     string `json:"status"`
			NamedModel string `json:"named_model"`
		} `json:"identity_signals"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Tokenizer.Status != "skipped" {
		t.Fatalf("expected tokenizer status=skipped, got %+v (raw=%s)", parsed.Tokenizer, string(raw))
	}
	if parsed.IdentitySignals.Family != "claude" || parsed.IdentitySignals.Status != "consistent" || !strings.Contains(parsed.IdentitySignals.NamedModel, "claude-opus-5.5") {
		t.Fatalf("expected consistent claude identity_signals, got %+v", parsed.IdentitySignals)
	}
}
