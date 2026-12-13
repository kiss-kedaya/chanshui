package gptcheck

import (
	"net/http"
	"strings"
	"testing"
)

func TestReconcileLegacyUserScreenshotCodexOAuth(t *testing.T) {
	v := Verdict{
		Model:            "gpt-5.4",
		Status:           "unofficial",
		ServiceTier:      "default",
		SoftlandDetected: true,
		HardPassed:       1,
		HardTotal:        3,
		Summary:          "检测到非法参数返回 HTTP 200 软着陆/静默忽略，核心协议校验通过 1/3，判定为非官方渠道。",
		Checks: []Check{
			{
				Name:   "responses_wire",
				Title:  "Responses 原生协议",
				Pass:   true,
				Status: http.StatusOK,
				Detail: "SSE 协议完整（response.completed，id=resp_02afa16a760737b6016...，in=5071，out=40）",
			},
			{
				Name:   "param_strictness",
				Title:  "参数边界校验",
				Pass:   false,
				Status: http.StatusOK,
				Detail: "越界参数（temperature=99, top_p=5）返回 HTTP 200 静默放行，疑似软着陆伪装",
			},
			{
				Name:   "reasoning_effort",
				Title:  "推理参数支持",
				Pass:   false,
				Status: http.StatusOK,
				Detail: "非法 reasoning.effort=ultra_invalid_tier 返回 HTTP 200，疑似静默忽略或剥离推理参数",
			},
			{
				Name:   "service_tier",
				Title:  "服务档位回显",
				Pass:   true,
				Soft:   true,
				Status: http.StatusOK,
				Detail: "service_tier=default",
			},
			{
				Name:   "encrypted_reasoning",
				Title:  "加密推理块支持",
				Pass:   false,
				Soft:   true,
				Status: http.StatusOK,
				Detail: "未返回 reasoning.encrypted_content 且 reasoning_tokens=0（佐证项，不影响主判定）",
			},
		},
	}

	if !ReconcileLegacy(&v) {
		t.Fatalf("expected ReconcileLegacy to report changed=true")
	}
	if v.Status != "official" {
		t.Fatalf("Status = %q, want official", v.Status)
	}
	if v.ChannelMode != "official_codex" {
		t.Fatalf("ChannelMode = %q, want official_codex", v.ChannelMode)
	}
	if v.SoftlandDetected {
		t.Fatalf("SoftlandDetected = true, want false")
	}
	if v.HardPassed != 1 || v.HardTotal != 1 {
		t.Fatalf("Hard = %d/%d, want 1/1", v.HardPassed, v.HardTotal)
	}
	ps := findCheck(t, v.Checks, "param_strictness")
	if !ps.Soft || ps.Pass || !strings.Contains(ps.Detail, "不扣分") {
		t.Fatalf("param_strictness = %+v, want soft=true pass=false updated detail", ps)
	}
	re := findCheck(t, v.Checks, "reasoning_effort")
	if !re.Soft || re.Pass || !strings.Contains(re.Detail, "不扣分") {
		t.Fatalf("reasoning_effort = %+v, want soft=true pass=false updated detail", re)
	}
	if !strings.Contains(v.Summary, "1/1") || !strings.Contains(v.Summary, "Codex OAuth") {
		t.Fatalf("Summary = %q, want 1/1 + Codex OAuth tag", v.Summary)
	}

	// Must be strictly idempotent on second run.
	if ReconcileLegacy(&v) {
		t.Fatalf("second ReconcileLegacy call must return changed=false")
	}
}

func TestReconcileLegacyDirect1PAPIPreserves400Pass(t *testing.T) {
	v := Verdict{
		Model:       "gpt-5.4",
		Status:      "official",
		ServiceTier: "fast",
		HardPassed:  3,
		HardTotal:   3,
		Checks: []Check{
			{Name: "responses_wire", Title: "Responses 原生协议", Pass: true, Status: 200, Detail: "SSE 协议完整（response.completed，id=resp_1p_123，in=24，out=6）"},
			{Name: "param_strictness", Title: "参数边界校验", Pass: true, Status: 400, Detail: "HTTP 400 严格拒绝越界参数"},
			{Name: "reasoning_effort", Title: "推理参数支持", Pass: true, Status: 400, Detail: "HTTP 400 严格拒绝非法 reasoning.effort"},
			{Name: "service_tier", Title: "服务档位回显", Pass: false, Soft: true, Status: 200, Detail: "service_tier=fast（非标准档位值，佐证项）"},
			{Name: "encrypted_reasoning", Title: "加密推理块支持", Pass: true, Soft: true, Status: 200, Detail: "返回 reasoning.encrypted_content（120 字符）"},
		},
	}

	if !ReconcileLegacy(&v) {
		t.Fatalf("expected changed=true")
	}
	if v.Status != "official" || v.ChannelMode != "official_api" {
		t.Fatalf("Status=%q ChannelMode=%q, want official/official_api", v.Status, v.ChannelMode)
	}
	if v.HardPassed != 1 || v.HardTotal != 1 {
		t.Fatalf("Hard = %d/%d, want 1/1", v.HardPassed, v.HardTotal)
	}
	ps := findCheck(t, v.Checks, "param_strictness")
	if !ps.Soft || !ps.Pass {
		t.Fatalf("param_strictness must keep Pass=true with Soft=true: %+v", ps)
	}
	st := findCheck(t, v.Checks, "service_tier")
	if !st.Pass || st.Detail != "service_tier=fast" {
		t.Fatalf("service_tier(fast) must flip to pass=true: %+v", st)
	}
	if ReconcileLegacy(&v) {
		t.Fatalf("second ReconcileLegacy call must be a no-op")
	}
}

func TestReconcileLegacyGuardsAndNewFormatNoOp(t *testing.T) {
	t.Run("new_format_untouched", func(t *testing.T) {
		v := Verdict{
			Model:            "gpt-5.4",
			Status:           "unofficial",
			SoftlandDetected: true,
			HardPassed:       1,
			HardTotal:        3,
			Checks: []Check{
				{Name: "responses_wire", Pass: true, Status: 200},
				{Name: "input_strictness", Pass: false, Status: 200},
				{Name: "protocol_strictness", Pass: false, Status: 200},
				{Name: "param_passthrough", Pass: false, Soft: true, Status: 200},
				{Name: "service_tier", Pass: true, Soft: true, Status: 200, Detail: "service_tier=default"},
			},
		}
		if ReconcileLegacy(&v) {
			t.Fatalf("new-format verdict with structural checks must not be touched")
		}
		if !v.SoftlandDetected || v.Status != "unofficial" {
			t.Fatalf("new-format verdict mutated unexpectedly: %+v", v)
		}
	})

	t.Run("new_format_ultrafast_tier_only_upgraded", func(t *testing.T) {
		v := Verdict{
			Model:       "gpt-5.4",
			Status:      "official",
			ServiceTier: "ultrafast",
			HardPassed:  3,
			HardTotal:   3,
			Checks: []Check{
				{Name: "responses_wire", Pass: true, Status: 200},
				{Name: "input_strictness", Pass: true, Status: 400},
				{Name: "protocol_strictness", Pass: true, Status: 400},
				{Name: "service_tier", Pass: false, Soft: true, Status: 200, Detail: "service_tier=ultrafast（非标准档位值，佐证项）"},
			},
		}
		if !ReconcileLegacy(&v) {
			t.Fatalf("expected ultrafast service_tier failure to upgrade")
		}
		if st := findCheck(t, v.Checks, "service_tier"); !st.Pass || st.Detail != "service_tier=ultrafast" {
			t.Fatalf("service_tier = %+v, want pass=true", st)
		}
		if ReconcileLegacy(&v) {
			t.Fatalf("second call must be a no-op")
		}
	})

	t.Run("all_skipped_chat_mode_untouched", func(t *testing.T) {
		v := Verdict{
			Model:  "gpt-5.4",
			Status: "unknown",
			Checks: []Check{
				{Name: "responses_wire", Skipped: true},
				{Name: "param_strictness", Skipped: true},
				{Name: "reasoning_effort", Skipped: true},
				{Name: "service_tier", Soft: true, Skipped: true},
				{Name: "encrypted_reasoning", Soft: true, Skipped: true},
			},
		}
		if ReconcileLegacy(&v) {
			t.Fatalf("all-skipped chat mode report should not be modified")
		}
	})

	t.Run("blacklist_empty_checks_untouched", func(t *testing.T) {
		v := Verdict{Model: "gpt-5.4", Status: "unofficial", Checks: []Check{}}
		if ReconcileLegacy(&v) {
			t.Fatalf("empty checks blacklist report should not be modified")
		}
	})

	t.Run("failed_wire_remains_unofficial", func(t *testing.T) {
		v := Verdict{
			Model:      "gpt-5.4",
			Status:     "suspicious",
			HardPassed: 2,
			HardTotal:  3,
			Checks: []Check{
				{Name: "responses_wire", Pass: false, Status: 200, Detail: "响应 ID 非 resp_ 前缀"},
				{Name: "param_strictness", Pass: true, Status: 400},
				{Name: "reasoning_effort", Pass: true, Status: 400},
			},
		}
		if !ReconcileLegacy(&v) {
			t.Fatalf("expected changed=true")
		}
		if v.Status != "unofficial" || v.HardPassed != 0 || v.HardTotal != 1 || v.ChannelMode != "unknown" {
			t.Fatalf("failed wire must remain unofficial 0/1 unknown, got %+v", v)
		}
	})
}
