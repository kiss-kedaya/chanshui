package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
)

func TestPreflightAbortsOnAuthError(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(403)
		fmt.Fprint(w, "IP not allowed")
	}))
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{Source: "api", Status: "running", Verdict: Verdict{}, Probes: []Probe{{ID: "fingerprint", Status: "queued"}, {ID: "Q1", Status: "queued"}}, cancel: cancel}
	s.run(ctx, task, Request{Model: "claude-opus-5", BaseURL: up.URL, Timeout: 10}, nil)
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	if task.Status != "partial" {
		t.Fatalf("status = %s", task.Status)
	}
	for _, probe := range task.Probes {
		if probe.Status != "error" || !strings.Contains(probe.Error, "整单失败") {
			t.Fatalf("probe = %+v", probe)
		}
		if strings.Count(probe.Error, "已尝试") != 1 || strings.Count(probe.Error, "上游拒绝鉴权") != 1 {
			t.Fatalf("preflight auth error must not double-wrap FriendlyError: %q", probe.Error)
		}
	}
}

func TestPreflightAbortsOnPaymentRequired(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusPaymentRequired)
		fmt.Fprint(w, `{"error":{"type":"billing_error","message":"Insufficient balance. Please top up and retry."}}`)
	}))
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &Task{Source: "api", Status: "running", Verdict: Verdict{}, Probes: []Probe{{ID: "fingerprint", Status: "queued"}, {ID: "Q1", Status: "queued"}}, cancel: cancel}
	s.run(ctx, task, Request{Model: "claude-opus-5-5", BaseURL: up.URL, Timeout: 10}, nil)
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
	if task.Status != "partial" {
		t.Fatalf("status = %s", task.Status)
	}
	for _, probe := range task.Probes {
		if probe.Status != "error" || !strings.Contains(probe.Error, "整单失败") {
			t.Fatalf("probe = %+v", probe)
		}
		if strings.Count(probe.Error, "已尝试") != 1 || strings.Count(probe.Error, "上游余额不足或账户计费不可用") != 1 {
			t.Fatalf("preflight 402 error must not double-wrap FriendlyError: %q", probe.Error)
		}
	}
}

func TestPreflightAbortsOnUnknownModel(t *testing.T) {
	s, _, _, _ := testSetup(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		fmt.Fprint(w, "{\"type\":\"error\",\"error\":{\"type\":\"not_found_error\",\"message\":\"model not found\"}}")
	}))
	defer up.Close()
	ctx, cancel := context.WithCancel(context.Background())
	task := &Task{Source: "api", Status: "running", Verdict: Verdict{}, Probes: []Probe{{ID: "fingerprint", Status: "queued"}}, cancel: cancel}
	s.run(ctx, task, Request{Model: "claude-opus-5.5", BaseURL: up.URL, Timeout: 10}, nil)
	if task.Status != "partial" || !strings.Contains(task.Probes[0].Error, "整单失败") {
		t.Fatalf("task = %+v", task.Probes)
	}
	if !strings.Contains(task.Verdict.AbortError, "整单失败") {
		t.Fatalf("expected Verdict.AbortError populated, got %q", task.Verdict.AbortError)
	}
	if task.Verdict.Timing == nil || task.Verdict.Timing.FinishedAt == "" {
		t.Fatalf("expected Timing.FinishedAt populated, got %+v", task.Verdict.Timing)
	}
	if strings.Count(task.Probes[0].Error, "已尝试") != 1 {
		t.Fatalf("preflight 404 model error must not double-wrap FriendlyError: %q", task.Probes[0].Error)
	}
}

func TestRetryAfterPreflightAbortRerunsPreflightFast(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"type":"new_api_error","message":"Model deepseek-v4.1-flash-1214 is not configured"}}`)
	}))
	defer up.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &Task{
		Source:  "web",
		Status:  "running",
		Verdict: Verdict{AbortError: "整单失败：HTTP 404", Timing: &Timing{Runs: 1}},
		Probes: []Probe{
			{ID: "fingerprint", Status: "queued"},
			{ID: "injection", Status: "queued"},
			{ID: "tools", Status: "queued"},
		},
		cancel:  cancel,
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "deepseek-v4.1-flash-1214", BaseURL: up.URL, Timeout: 10}, map[string]bool{
		"fingerprint": true, "injection": true, "tools": true,
	})
	if calls.Load() != 1 {
		t.Fatalf("retry of preflight-aborted task should fail fast in 1 preflight call, got %d", calls.Load())
	}
	if task.Status != "partial" || !strings.Contains(task.Verdict.AbortError, "404") {
		t.Fatalf("expected AbortError with 404, got status=%q abort=%q", task.Status, task.Verdict.AbortError)
	}
}

func TestPreflightAbortsOnDeadHostTransportError(t *testing.T) {
	if !isHardDeadHostError("do request: dial tcp 127.0.0.1:1: connectex: connection refused") {
		t.Fatal("expected connection refused to be classified as hard dead host")
	}
	if !isHardDeadHostError("read tcp: connection reset by peer") {
		t.Fatal("expected connection reset to be classified as hard dead host")
	}
	if isHardDeadHostError("context deadline exceeded") {
		t.Fatal("slow timeout must not abort via hard dead-host guard")
	}
}

func TestPreflightAbortsOnUnreachablePortEndToEnd(t *testing.T) {
	s, _, _, _ := testSetup(t)
	// Start and immediately close a local server so dialing its URL deterministically
	// hits a hard dead-host transport error ("connection refused") returned inside m.Err
	// with m.Status == 0 (err == nil from gateway.CallMessages).
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := up.URL
	up.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &Task{
		Source:  "web",
		Status:  "running",
		Verdict: Verdict{},
		Probes: []Probe{
			{ID: "fingerprint", Status: "queued"},
			{ID: "injection", Status: "queued"},
			{ID: "Q1", Status: "queued"},
		},
		cancel:  cancel,
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-opus-5-5", BaseURL: deadURL, Timeout: 5}, nil)
	if task.Status != "partial" {
		t.Fatalf("status = %q, want partial", task.Status)
	}
	if task.Verdict.Total != nil {
		t.Fatalf("expected Verdict.Total == nil on preflight dead-host abort, got %+v", task.Verdict.Total)
	}
	if !strings.Contains(task.Verdict.AbortError, "整单失败") {
		t.Fatalf("expected Verdict.AbortError populated with 整单失败, got %q", task.Verdict.AbortError)
	}
	if strings.Count(task.Verdict.AbortError, "已尝试") != 1 {
		t.Fatalf("dead-host AbortError must not double-wrap FriendlyError: %q", task.Verdict.AbortError)
	}
	for _, probe := range task.Probes {
		if probe.Status != "error" || !strings.Contains(probe.Error, "整单失败") {
			t.Fatalf("expected every queued probe aborted with 整单失败, got %+v", probe)
		}
	}
}

func isValidClaudeCodeMimicReq(r *http.Request, body map[string]any) bool {
	if r.Header.Get("X-App") != "cli" || r.Header.Get("anthropic-beta") == "" || r.Header.Get("x-stainless-lang") == "" {
		return false
	}
	sys, ok := body["system"].([]any)
	if !ok || len(sys) < 2 {
		return false
	}
	meta, _ := body["metadata"].(map[string]any)
	uid, _ := meta["user_id"].(string)
	return strings.HasPrefix(uid, "user_") && strings.Contains(uid, "_session_")
}

func TestPreflightAdaptiveClaudeCodeMimicOnHTTP200And400Gates(t *testing.T) {
	for _, mode := range []string{"http200_zero_token", "http400_bilingual"} {
		t.Run(mode, func(t *testing.T) {
			s, _, _, _ := testSetup(t)
			var calls atomic.Int32
			var mimicCalls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.Header().Set("Content-Type", "application/json")
				if !isValidClaudeCodeMimicReq(r, body) {
					if mode == "http200_zero_token" {
						w.WriteHeader(http.StatusOK)
						fmt.Fprint(w, `{"id":"msg_gate","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"Please use the official Claude Code client to access this service."}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}`)
						return
					}
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"type":"error","error":{"type":"invalid_request_error","message":"该分组只允许 Claude Code 客户端，请使用官方 Claude Code / This group only allows Claude Code clients. Use the official Claude Code CLI."}}`)
					return
				}
				mimicCalls.Add(1)
				w.WriteHeader(http.StatusOK)
				fmt.Fprint(w, `{"id":"msg_ok","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":52,"output_tokens":2}}`)
			}))
			defer up.Close()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			reportID, err := history.NewReportID()
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC().Format(time.RFC3339)
			if _, err := s.store.CreateJob(ctx, history.Record{
				ReportID: reportID, CreatedAt: now, BaseURL: up.URL, Model: "claude-opus-4-8",
				Verdict: json.RawMessage(`{}`), Questions: json.RawMessage(`[]`),
			}, json.RawMessage(`[]`), "ctrl", "vis"); err != nil {
				t.Fatal(err)
			}
			task := &Task{
				ID: reportID, ReportID: reportID, Source: "web", Status: "running",
				Model: "claude-opus-4-8", BaseURL: up.URL, CreatedAt: now,
				Verdict: Verdict{Sections: []string{"iq"}},
				Probes:  []Probe{{ID: "Q1", Status: "queued"}},
				cancel:  cancel,
				answers: map[string]QuestionResult{},
			}
			s.run(ctx, task, Request{Model: "claude-opus-4-8", BaseURL: up.URL, Timeout: 10}, map[string]bool{"iq": true})
			if task.Verdict.ClientMimic != "claude_code" {
				t.Fatalf("ClientMimic = %q, want claude_code", task.Verdict.ClientMimic)
			}
			if !strings.Contains(task.Warning, "Claude Code") || task.Verdict.ClientMimicNote == "" {
				t.Fatalf("expected warning & mimic note, got warning=%q note=%q", task.Warning, task.Verdict.ClientMimicNote)
			}
			if calls.Load() != 2 || mimicCalls.Load() != 1 {
				t.Fatalf("expected 1 gated + 1 mimic preflight call, got calls=%d mimic=%d", calls.Load(), mimicCalls.Load())
			}
			rec, err := s.store.GetByReportID(reportID)
			if err != nil || !strings.Contains(string(rec.Verdict), `"client_mimic":"claude_code"`) {
				t.Fatalf("persisted verdict missing client_mimic: err=%v verdict=%s", err, string(rec.Verdict))
			}
		})
	}
}

func TestPreflightAbortsCleanlyWhenMimicStillRejected(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"id":"msg_gate","type":"message","role":"assistant","content":[{"type":"text","text":"Please use the official Claude Code client to access this service."}],"stop_reason":"end_turn","usage":{"input_tokens":0,"output_tokens":0}}`)
	}))
	defer up.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &Task{
		Source: "api", Status: "running", Verdict: Verdict{},
		Probes: []Probe{{ID: "fingerprint", Status: "queued"}, {ID: "Q1", Status: "queued"}},
		cancel: cancel,
	}
	s.run(ctx, task, Request{Model: "claude-opus-4-8", BaseURL: up.URL, Timeout: 10}, nil)
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (1 bare + 1 mimic retry)", calls.Load())
	}
	if task.Status != "partial" {
		t.Fatalf("status = %q, want partial", task.Status)
	}
	for _, probe := range task.Probes {
		if probe.Status != "error" || !strings.Contains(probe.Error, "整单失败") || !strings.Contains(probe.Error, "Claude Code") {
			t.Fatalf("probe = %+v", probe)
		}
	}
}

func TestPreflightCodexOfficialClientGateMimicAndAbort(t *testing.T) {
	t.Run("adaptive_codex_headers_succeed", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if !strings.HasPrefix(r.Header.Get("User-Agent"), "codex-tui/") || r.Header.Get("X-Codex-Window-ID") == "" {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":{"type":"forbidden","message":"This account only allows Codex official clients"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"id":"resp_ok","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2}}`)
		}))
		defer up.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		task := &Task{
			Source: "web", Status: "running",
			Verdict: Verdict{Sections: []string{"iq"}},
			Probes:  []Probe{{ID: "Q1", Status: "queued"}},
			cancel:  cancel,
			answers: map[string]QuestionResult{},
		}
		s.run(ctx, task, Request{Model: "gpt-6.1-sol", BaseURL: up.URL, Timeout: 10}, map[string]bool{"iq": true})
		if task.Verdict.ClientMimic != "codex_cli" || calls.Load() != 2 {
			t.Fatalf("ClientMimic=%q calls=%d", task.Verdict.ClientMimic, calls.Load())
		}
	})

	t.Run("adaptive_codex_headers_succeed_on_cn_coding_client_gate", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			ua := r.Header.Get("User-Agent")
			ver := r.Header.Get("version")
			if !strings.HasPrefix(ua, "codex-tui/0.178.") || ver != gateway.DefaultCodexCLIVersion || r.Header.Get("originator") != gateway.DefaultCodexOriginator || r.Header.Get("X-Codex-Window-ID") == "" {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `{"error":{"type":"permission_error","message":"本站 OpenAI 模型仅支持最新官方交互式编程客户端使用，请升级客户端至最新版本后重试"}}`)
				return
			}
			w.WriteHeader(http.StatusOK)
			fmt.Fprint(w, `{"id":"resp_ok","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"OK"}]}],"usage":{"input_tokens":10,"output_tokens":2}}`)
		}))
		defer up.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		task := &Task{
			Source: "web", Status: "running",
			Verdict: Verdict{Sections: []string{"iq"}},
			Probes:  []Probe{{ID: "Q1", Status: "queued"}},
			cancel:  cancel,
			answers: map[string]QuestionResult{},
		}
		s.run(ctx, task, Request{Model: "gpt-6.3-astra", BaseURL: up.URL, Timeout: 10}, map[string]bool{"iq": true})
		if task.Verdict.ClientMimic != "codex_cli" || calls.Load() != 2 {
			t.Fatalf("ClientMimic=%q calls=%d", task.Verdict.ClientMimic, calls.Load())
		}
	})

	t.Run("codex_version_gate_still_rejected_aborts", func(t *testing.T) {
		s, _, _, _ := testSetup(t)
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"type":"forbidden","message":"Your Codex version (0.178.0) is below the minimum required version (0.200.0). Please update Codex."}}`)
		}))
		defer up.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		task := &Task{
			Source: "api", Status: "running", Verdict: Verdict{},
			Probes: []Probe{{ID: "fingerprint", Status: "queued"}},
			cancel: cancel,
		}
		s.run(ctx, task, Request{Model: "gpt-6.1-sol", BaseURL: up.URL, Timeout: 10}, nil)
		if calls.Load() != 2 || task.Status != "partial" || !strings.Contains(task.Probes[0].Error, "Codex") {
			t.Fatalf("calls=%d status=%q err=%q", calls.Load(), task.Status, task.Probes[0].Error)
		}
	})
}

func TestRetryPreservesPersistedClientMimicWithoutPreflight(t *testing.T) {
	s, _, _, _ := testSetup(t)
	var sawMimic atomic.Bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if isValidClaudeCodeMimicReq(r, body) {
			sawMimic.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `{"id":"msg_ok","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":52,"output_tokens":2}}`)
	}))
	defer up.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	task := &Task{
		Source:  "web",
		Status:  "running",
		Verdict: Verdict{ClientMimic: "claude_code", Timing: &Timing{Runs: 1}},
		Probes:  []Probe{{ID: "tools", Status: "queued"}},
		cancel:  cancel,
		answers: map[string]QuestionResult{},
	}
	s.run(ctx, task, Request{Model: "claude-opus-4-8", BaseURL: up.URL, Timeout: 10}, map[string]bool{"tools": true})
	if !sawMimic.Load() {
		t.Fatal("retry run lost persisted Verdict.ClientMimic=claude_code")
	}
}

type staticRoundTripper func(*http.Request) (*http.Response, error)

func (f staticRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPreflightAbortsOnBlockedOutboundSSRFAndRedirect(t *testing.T) {
	if !isHardDeadHostError("目标地址不可用于公网检测；已尝试 1 次\ndo request: Post \"http://*****.***/v1/messages\": 不允许访问本地、内网或保留地址") {
		t.Fatal("expected SSRF block message to trigger hard dead-host preflight abort")
	}
	if !isHardDeadHostError(`do request: Post "http://*****.***/v1/messages": redirect blocked`) {
		t.Fatal("expected redirect blocked to trigger hard dead-host preflight abort")
	}
	if isHardDeadHostError("上游拒绝鉴权：不允许访问该模型") {
		t.Fatal("unrelated model-permission text must not be classified as hard dead-host")
	}

	for _, tc := range []struct {
		name      string
		errText   string
		wantSub   string
	}{
		{
			name:    "ssrf dns-resolved private ip",
			errText: "不允许访问本地、内网或保留地址",
			wantSub: "整单失败：目标地址不可用于公网检测；已尝试 1 次",
		},
		{
			name:    "redirect blocked",
			errText: "redirect blocked",
			wantSub: "整单失败：",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			s, _, _, _ := testSetup(t)
			s.httpClient = &http.Client{
				Transport: staticRoundTripper(func(*http.Request) (*http.Response, error) {
					calls.Add(1)
					return nil, fmt.Errorf("%s", tc.errText)
				}),
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			task := &Task{
				Source:  "web",
				Status:  "running",
				Verdict: Verdict{},
				Probes: []Probe{
					{ID: "fingerprint", Status: "queued"},
					{ID: "injection", Status: "queued"},
					{ID: "tools", Status: "queued"},
				},
				cancel:  cancel,
				answers: map[string]QuestionResult{},
			}
			s.run(ctx, task, Request{Model: "test-model", BaseURL: "http://public.example/v1", Timeout: 5}, nil)
			if calls.Load() != 1 {
				t.Fatalf("expected exactly 1 preflight attempt without retries or downstream probes, got %d", calls.Load())
			}
			if task.Status != "partial" {
				t.Fatalf("status = %q, want partial", task.Status)
			}
			if task.Verdict.Total != nil {
				t.Fatalf("expected Verdict.Total == nil on SSRF/redirect preflight abort, got %+v", task.Verdict.Total)
			}
			if !strings.Contains(task.Verdict.AbortError, tc.wantSub) {
				t.Fatalf("AbortError = %q, want substring %q", task.Verdict.AbortError, tc.wantSub)
			}
			if strings.Count(task.Verdict.AbortError, "已尝试") != 1 {
				t.Fatalf("AbortError must not double-wrap FriendlyError: %q", task.Verdict.AbortError)
			}
			for _, probe := range task.Probes {
				if probe.Status != "error" || !strings.Contains(probe.Error, "整单失败") {
					t.Fatalf("expected probe aborted with 整单失败, got %+v", probe)
				}
			}
		})
	}
}
