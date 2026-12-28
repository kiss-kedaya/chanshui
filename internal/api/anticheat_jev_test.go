package api

import (
	"testing"

	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/stealthsession"
)

func TestAntiCheatThinkingShimForged400SuffixPattern(t *testing.T) {
	v := Verdict{
		Thinking: map[string]any{
			"score":        12,
			"max_score":    12,
			"tamper_error": "HTTP 400 invalid_request_error Invalid `signature` in `thinking` block. Return the original signed block unchanged.",
			"strictness": []any{
				map[string]any{"name": "missing_max_tokens", "pass": true},
				map[string]any{"name": "unknown_top_field", "pass": true},
			},
		},
		Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3},
		Injection:   map[string]any{"score": 10},
		Tools:       map[string]any{"pass": true},
	}
	ac := evaluateAntiCheat(v, "claude-opus-5-5")
	if ac == nil || !ac.Detected {
		t.Fatalf("expected thinking_shim_forged_400 detection, got %+v", ac)
	}
	if !hasSignalCode(ac.Signals, "thinking_shim_forged_400") {
		t.Fatalf("missing thinking_shim_forged_400 in %+v", ac.Signals)
	}
	penalized := antiCheatPenalizedParts(ac)
	if !penalized["thinking"] || !penalized["strictness"] {
		t.Fatalf("expected thinking & strictness penalized, got %+v", penalized)
	}
	v.AntiCheat = ac
	tot := buildTotal(v, "claude-opus-5-5")
	for _, p := range tot.Parts {
		if (p.Key == "thinking" || p.Key == "strictness") && p.Points != 0 {
			t.Fatalf("part %s should be zeroed, got %+v", p.Key, p)
		}
	}
}

func TestAntiCheatThinkingShimForged400BareAndWrapperSplitPattern(t *testing.T) {
	cases := []struct {
		name      string
		tamperErr string
		tempErr   string
	}{
		{
			name:      "bare_invalid_thinking_signature",
			tamperErr: "HTTP 400 invalid_request_error Invalid thinking signature",
		},
		{
			name:      "same_stage_wrapper_split",
			tamperErr: "HTTP 400 invalid_request_error signature mismatch detected",
			tempErr:   `HTTP 400 data: {"error":{"message":"temperature is deprecated"}} (request id: 202612160001)`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := Verdict{
				Thinking: map[string]any{
					"score":             12,
					"max_score":         12,
					"tamper_error":      tc.tamperErr,
					"temperature_error": tc.tempErr,
				},
			}
			ac := evaluateAntiCheat(v, "claude-opus-5-5")
			if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "thinking_shim_forged_400") {
				t.Fatalf("expected thinking_shim_forged_400, got %+v", ac)
			}
			penalized := antiCheatPenalizedParts(ac)
			if !penalized["thinking"] || !penalized["strictness"] {
				t.Fatalf("expected thinking & strictness penalized, got %+v", penalized)
			}
		})
	}
}

func TestAntiCheatThinkingShimTruncatedVerboseErrorZeroFP(t *testing.T) {
	legacy281Trunc := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (r…"
	padded381Shim := "上游不接受当前工具调用参数，已停止重复发送相同参数（HTTP 400）\nHTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. Please remove the prefill and resend the complete request including every signed thinking block exactl…"
	honestPreserved := gateway.FriendlyError(400, "HTTP 400 invalid_request_error Claude could not verify a previous thinking signature. Preserve the model, tools and full history. Concatenate all signature_delta fragments in order for each block. If the history is incomplete, start a new conversation with a text summary only. (request id: 20261223011639258930123)", 1)
	tempWithReqID := "上游不接受当前模型或接口路径（HTTP 400）\nHTTP 400 invalid_request_error This model rejected a sampling parameter. Check temperature, top_p and top_k and remove unsupported fields. (request id: 20261223011639258930123)"

	// Live honest verbose 400 with request id preserved by safeDetail -> 0 FP.
	vHonest := Verdict{
		Thinking: map[string]any{
			"score":             12,
			"max_score":         12,
			"tamper_error":      honestPreserved,
			"temperature_error": tempWithReqID,
		},
	}
	if ac := evaluateAntiCheat(vHonest, "claude-opus-5-5"); ac != nil && ac.Detected {
		t.Fatalf("live honest verbose 400 with request id must not trigger anticheat, got %+v", ac)
	}

	// Live padded 381-rune synthetic shim without request id -> MUST BE CAUGHT.
	vPadded := Verdict{
		Thinking: map[string]any{
			"score":             12,
			"max_score":         12,
			"tamper_error":      padded381Shim,
			"temperature_error": tempWithReqID,
		},
	}
	if ac := evaluateAntiCheat(vPadded, "claude-opus-5-5"); ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "thinking_shim_forged_400") {
		t.Fatalf("live padded 381-rune shim without request id must trigger thinking_shim_forged_400, got %+v", ac)
	}

	// Legacy pre-v0.1.172 rescore with exact 281-rune clip -> 0 FP; 381-rune still caught.
	vLegacy281 := Verdict{
		Thinking: map[string]any{
			"score":             12,
			"max_score":         12,
			"tamper_error":      legacy281Trunc,
			"temperature_error": tempWithReqID,
		},
	}
	if ac := evaluateAntiCheatCore(vLegacy281, "claude-opus-5-5", nil, antiCheatOptions{legacyTruncatedTamperErr: true}); ac != nil && ac.Detected {
		t.Fatalf("legacy pre-v0.1.172 281-rune truncated honest 400 must not trigger anticheat in rescore, got %+v", ac)
	}
	if ac := evaluateAntiCheatCore(vPadded, "claude-opus-5-5", nil, antiCheatOptions{legacyTruncatedTamperErr: true}); ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "thinking_shim_forged_400") {
		t.Fatalf("381-rune padded shim must remain caught even with legacy rescore option, got %+v", ac)
	}

	vShortShim := Verdict{
		Thinking: map[string]any{
			"score":             12,
			"max_score":         12,
			"tamper_error":      "上游拒绝请求参数，请核对模型及接口兼容性（HTTP 400）\nHTTP 400 invalid_request_error thinking signature verifier unavailable…",
			"temperature_error": tempWithReqID,
		},
	}
	ac := evaluateAntiCheat(vShortShim, "claude-opus-5-5")
	if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "thinking_shim_forged_400") {
		t.Fatalf("short synthetic shim with ellipsis must still trigger thinking_shim_forged_400, got %+v", ac)
	}
}

func TestAntiCheatIdentityModelSplitAndCrossStagePoolMismatch(t *testing.T) {
	t.Run("identity_signals_split", func(t *testing.T) {
		v := Verdict{
			IdentitySignals: map[string]any{
				"status":       "split",
				"split_models": []string{"anthropic/claude-haiku-4.5", "anthropic/claude-opus-5.5"},
			},
			Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "jev_identity_model_split") {
			t.Fatalf("expected jev_identity_model_split, got %+v", ac)
		}
		if !antiCheatPenalizedParts(ac)["fingerprint"] {
			t.Fatalf("expected fingerprint penalized, got %+v", ac.PenalizedParts)
		}
	})

	t.Run("stealth_pool_vs_identity_named_mismatch", func(t *testing.T) {
		v := Verdict{
			Stealth: stealthsession.Verdict{
				Status:         "normal",
				PoolNamedModel: "claude-haiku-4-5-20251001",
			},
			IdentitySignals: map[string]any{
				"status":      "consistent",
				"named_model": "anthropic/claude-opus-5.5",
			},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "jev_identity_model_split") {
			t.Fatalf("expected jev_identity_model_split for pool vs identity mismatch, got %+v", ac)
		}
	})

	t.Run("same_model_different_date_suffix_zero_fp", func(t *testing.T) {
		v := Verdict{
			Stealth: stealthsession.Verdict{
				Status:         "normal",
				PoolNamedModel: "claude-opus-5-5-20260701",
			},
			IdentitySignals: map[string]any{
				"status":      "consistent",
				"named_model": "anthropic/claude-opus-5.5",
			},
		}
		if ac := evaluateAntiCheat(v, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("same model with date suffix must not trigger split, got %+v", ac)
		}
	})
}

func TestAntiCheatStickyTokenDropAndSigSwitch(t *testing.T) {
	t.Run("negative_token_jump_is_warn_only_zero_penalty", func(t *testing.T) {
		v := Verdict{
			Stealth: stealthsession.Verdict{
				Status:            "pool_hop",
				NegativeTokenJump: true,
				Reason:            "T1=2400 -> T3A=1150",
			},
			Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3},
			Injection:   map[string]any{"score": 10},
			Cache:       map[string]any{"pass": true},
		}
		baseTotal := buildTotal(v, "claude-opus-5-5")
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || ac.Detected || len(ac.Signals) != 0 || !hasSignalCode(ac.Warnings, "jev_sticky_token_drop") {
			t.Fatalf("standalone negative_token_jump must be warn-only (0 FP on hybrid pools), got %+v", ac)
		}
		v.AntiCheat = ac
		if got := buildTotal(v, "claude-opus-5-5").Score; got != baseTotal.Score {
			t.Fatalf("warn-only negative_token_jump must deduct 0 points: base=%d got=%d", baseTotal.Score, got)
		}
	})

	t.Run("sticky_sig_flip", func(t *testing.T) {
		v := Verdict{
			Stealth: stealthsession.Verdict{
				Status:            "split_confirmed",
				StickyEstablished: true,
				StickySigFlip:     true,
				Reason:            "T3A untouched signature rejected",
			},
			Thinking: map[string]any{"score": 12, "max_score": 12},
			Cache:    map[string]any{"pass": true},
		}
		ac := evaluateAntiCheat(v, "claude-opus-5-5")
		if ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "jev_sticky_sig_switch") {
			t.Fatalf("expected jev_sticky_sig_switch, got %+v", ac)
		}
		penalized := antiCheatPenalizedParts(ac)
		if !penalized["thinking"] || !penalized["cache"] {
			t.Fatalf("expected thinking & cache penalized, got %+v", penalized)
		}
	})
}

func TestAntiCheatSelectiveInjectionSplitPositiveAndNegative(t *testing.T) {
	t.Run("selective_injection_split_is_warn_only_and_skips_dirty_group_c_or_reported_injection", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3},
			Injection:   map[string]any{"score": 10, "inj": 0},
		}
		baseTotal := buildTotal(v, "claude-opus-5-5")
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 12},
			{Probe: "injection", Status: 200, UsagePresent: true, EstIn: 180, BilledIn: 195},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 14, BilledIn: 18},
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 700, BilledIn: 2450},
			{Probe: "iq:Q1", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 1850},
		}
		ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry)
		if ac == nil || ac.Detected || len(ac.Signals) != 0 || !hasSignalCode(ac.Warnings, "jev_selective_injection_split") {
			t.Fatalf("selective injection split must be warn-only (0 FP on hybrid Codex/API-key pools), got %+v", ac)
		}
		v.AntiCheat = ac
		if got := buildTotal(v, "claude-opus-5-5").Score; got != baseTotal.Score {
			t.Fatalf("warn-only selective split must deduct 0 points: base=%d got=%d", baseTotal.Score, got)
		}

		// Hybrid pool where Group C itself has dirty probes (e.g. mixed API-key + Codex OAuth): zero warnings.
		mixedC := append(append([]gateway.ProbeCallEvent(nil), telemetry...),
			gateway.ProbeCallEvent{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 14, BilledIn: 3510},
		)
		if acMixed := evaluateAntiCheatWithTelemetry(Verdict{}, "gpt-6.3-astra", nil, mixedC); acMixed != nil {
			t.Fatalf("dirty Group C hybrid pool must emit nil anticheat, got %+v", acMixed)
		}

		// Channel where injection card already reported >=100 tok injection: zero warnings.
		reportedInj := Verdict{Injection: map[string]any{"score": 4, "inj": 3496}}
		if acInj := evaluateAntiCheatWithTelemetry(reportedInj, "gpt-6.3-astra", nil, telemetry); acInj != nil {
			t.Fatalf("already-reported injection must not trigger selective split warning, got %+v", acInj)
		}
	})

	t.Run("honest_1p_zero_fp", func(t *testing.T) {
		v := Verdict{
			Thinking: map[string]any{
				"score":             12,
				"max_score":         12,
				"tamper_error":      "HTTP 400 invalid_request_error messages.1.content.0: Invalid `signature` in `thinking` block",
				"temperature_error": "HTTP 400 invalid_request_error `temperature` is deprecated for this model.",
			},
			IdentitySignals: map[string]any{"status": "consistent", "named_model": "anthropic/claude-opus-5.5"},
			Stealth:         stealthsession.Verdict{Status: "normal", StickyEstablished: true, PoolNamedModel: "anthropic/claude-opus-5.5"},
		}
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 10},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 15, BilledIn: 18},
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 700, BilledIn: 740},
			{Probe: "iq:Q1", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 145},
			{Probe: "thinking", Status: 400, ErrWrapper: "anthropic_1p"},
		}
		if ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry); ac != nil {
			t.Fatalf("honest 1P must produce nil anticheat, got %+v", ac)
		}
	})

	t.Run("kline_vision_2191_tokens_and_tools_pdf_schema_zero_fp", func(t *testing.T) {
		v := Verdict{}
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 10},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 14, BilledIn: 18},
			// Multimodal K-line vision image (2191 billed tokens on ~120 text est) must be ignored.
			{Probe: "iq:vision", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 2191, HasImage: true},
			// Tools / PDF / Schema events must be ignored even if probe name matches Group U.
			{Probe: "iq:Q2", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 2400, HasTools: true},
			{Probe: "knowledge", Status: 200, UsagePresent: true, EstIn: 100, BilledIn: 2200, HasPDF: true},
			{Probe: "fingerprint", Status: 200, UsagePresent: true, EstIn: 100, BilledIn: 2200, HasSchema: true},
		}
		if ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry); ac != nil {
			t.Fatalf("vision/tools/pdf/schema events must not trigger anticheat, got %+v", ac)
		}
	})

	t.Run("linear_token_inflation_excluded_zero_fp", func(t *testing.T) {
		inflPct := 160.0
		v := Verdict{
			TokenInflation: map[string]any{"input_inflation_pct": inflPct},
		}
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 13},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 12, BilledIn: 31},
			// Long prompts inflated 2.6x linearly (no short <=250 prompt hitting >=500 excess).
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 700, BilledIn: 1850},
			{Probe: "token_inflation:payload", Status: 200, UsagePresent: true, EstIn: 600, BilledIn: 1600},
		}
		if ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry); ac != nil && ac.Detected {
			t.Fatalf("linear token inflation without short-prompt spike must not trigger confirmed split, got %+v", ac)
		}
	})

	t.Run("linear_inflation_with_short_prompt_spike_still_caught", func(t *testing.T) {
		inflPct := 80.0
		v := Verdict{
			TokenInflation: map[string]any{"input_inflation_pct": inflPct},
		}
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 10},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 12, BilledIn: 16},
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 700, BilledIn: 2500},
			// Short <=250 prompt still has >500 excess -> real injection, not linear multiplier.
			{Probe: "iq:Q1", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 1800},
		}
		ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry)
		if ac == nil || ac.Detected || !hasSignalCode(ac.Warnings, "jev_selective_injection_split") {
			t.Fatalf("expected jev_selective_injection_split warning when short prompt spikes, got %+v", ac)
		}
	})

	t.Run("honest_fixed_injection_zero_fp", func(t *testing.T) {
		v := Verdict{}
		// Fixed +1200 system prompt injected uniformly across Group C and Group U.
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 1210},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 15, BilledIn: 1218},
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 700, BilledIn: 1920},
			{Probe: "iq:Q1", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 1330},
		}
		if ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry); ac != nil {
			t.Fatalf("honest fixed injection must not trigger selective split, got %+v", ac)
		}
	})

	t.Run("single_suspect_and_mixed_wrapper_warn_only_zero_deduction", func(t *testing.T) {
		v := Verdict{
			Fingerprint: map[string]any{"basis": "numeric", "family": "claude", "top_model": "claude-opus-5-5", "top_prob": 0.99, "used_outputs": 3},
			Injection:   map[string]any{"score": 10},
			Tools:       map[string]any{"pass": true},
			Thinking:    map[string]any{"score": 12, "max_score": 12},
		}
		baseTotal := buildTotal(v, "claude-opus-5-5")
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 10},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 14, BilledIn: 18},
			// Only 1 Group U probe has excess >= 400 -> warn only!
			{Probe: "iq:Q1", Status: 200, UsagePresent: true, EstIn: 120, BilledIn: 700},
			// Mixed error wrappers without confirmed signal -> warn only!
			{Probe: "thinking", Status: 400, ErrWrapper: "anthropic_1p"},
			{Probe: "identity_signals", Status: 400, ErrWrapper: "newapi_rid"},
		}
		ac := evaluateAntiCheatWithTelemetry(v, "claude-opus-5-5", nil, telemetry)
		if ac == nil {
			t.Fatal("expected non-nil verdict carrying warnings")
		}
		if ac.Detected || ac.ConfirmedCount != 0 || len(ac.Signals) != 0 || len(ac.PenalizedParts) != 0 {
			t.Fatalf("warn-only verdict must never set Detected/ConfirmedCount/PenalizedParts: %+v", ac)
		}
		if len(ac.Warnings) != 2 {
			t.Fatalf("expected 2 warnings, got %+v", ac.Warnings)
		}
		for _, w := range ac.Warnings {
			if w.Severity != "warn" {
				t.Fatalf("expected warning severity 'warn', got %+v", w)
			}
		}
		v.AntiCheat = ac
		warnTotal := buildTotal(v, "claude-opus-5-5")
		if warnTotal.Score != baseTotal.Score {
			t.Fatalf("warnings must deduct 0 points: base=%d warn=%d", baseTotal.Score, warnTotal.Score)
		}
	})

	t.Run("prior_signature_decrypted_thinking_zero_fp_and_legacy_stealth_exoneration", func(t *testing.T) {
		// 1) stealth:t2 with HasPriorSig=true (Anthropic 1P decrypted signature billing)
		//    must never produce jev_selective_injection_suspect or confirmed split.
		telemetry := []gateway.ProbeCallEvent{
			{Probe: "hi_usage", Status: 200, UsagePresent: true, EstIn: 5, BilledIn: 10},
			{Probe: "tokenizer", Status: 200, UsagePresent: true, EstIn: 14, BilledIn: 18},
			{Probe: "stealth:t1", Status: 200, UsagePresent: true, EstIn: 1085, BilledIn: 1244},
			{Probe: "stealth:t2", Status: 200, UsagePresent: true, EstIn: 2376, BilledIn: 4022, HasPriorSig: true},
		}
		if ac := evaluateAntiCheatWithTelemetry(Verdict{}, "claude-fable-5-2", nil, telemetry); ac != nil {
			t.Fatalf("HasPriorSig turn must not trigger warning or signal, got %+v", ac)
		}

		// 2) Legacy v0.1.137 stealth verdict with NegativeTokenJump=true from T2->T3A
		//    on an Anthropic 1P PriorSignature session (T1=1358 sig, T2=3762, T3A=2493)
		//    must be exonerated cleanly by evaluateAntiCheat and reconcileStealthVerdict.
		legacy := Verdict{
			Stealth: map[string]any{
				"status":              "split_confirmed",
				"sticky_established":  true,
				"negative_token_jump": true,
				"sticky_sig_flip":     false,
				"reason":              "同粘性会话历史严格变长但计费输入 Token 骤降（T2=3762 → T3A=2493，差值 1269 > 150），单上游物理不可能，确认为中途切池或选择性注入剥离。",
				"turns": []map[string]any{
					{"turn": 1, "role": "t1_review", "status": 200, "billed_in": 1358, "cache_write": 1354, "has_sig": true, "sig_len": 6932},
					{"turn": 2, "role": "t2_followup", "status": 200, "billed_in": 3762, "cache_read": 1354, "cache_write": 2404, "has_sig": true, "sig_len": 6084},
					{"turn": 3, "role": "t3a_checkmate", "status": 200, "billed_in": 2493, "cache_read": 1354, "cache_write": 1135, "has_sig": true, "sig_len": 9404},
				},
			},
		}
		if ac := evaluateAntiCheat(legacy, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("legacy 1P PriorSignature stealth verdict must not trigger anticheat, got %+v", ac)
		}
		if !reconcileStealthVerdict(&legacy) {
			t.Fatal("expected reconcileStealthVerdict to clean legacy 1P false positive")
		}
		stAfter, ok := decodeInto[stealthsession.Verdict](legacy.Stealth)
		if !ok || stAfter.Status != "normal" || stAfter.NegativeTokenJump {
			t.Fatalf("expected reconciled stealth normal & NegativeTokenJump=false, got %+v", stAfter)
		}
	})

	t.Run("legacy_unpreserved_conversation_binding_exonerated_while_real_pool_switch_still_caught", func(t *testing.T) {
		// Negative (0 FP): pre-v0.1.192 honest 1P run where T3A dropped T1's thinking
		// block and Anthropic 1P rejected T3A with "The block is bound to a different conversation."
		legacyHonest := Verdict{
			Stealth: map[string]any{
				"status":             "split_confirmed",
				"sticky_established": true,
				"sticky_sig_flip":    true,
				"reason":             "粘性会话 T1→T2 已建立缓存命中（cache_read=1386）且验签续轮通过，T3A 回放未篡改的 T2 签名突遭 HTTP 400 拒签，确认为中途切池。",
				"turns": []map[string]any{
					{"turn": 1, "role": "t1_review", "status": 200, "billed_in": 1390, "cache_write": 1386, "has_sig": true, "sig_len": 3996},
					{"turn": 2, "role": "t2_followup", "status": 200, "billed_in": 4887, "cache_read": 1386, "cache_write": 3497, "has_sig": true, "sig_len": 5920},
					{"turn": 3, "role": "t3a_checkmate", "status": 400, "err": "HTTP 400 invalid_request_error messages.3.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation."},
				},
			},
			Thinking: map[string]any{"score": 10, "max_score": 12},
			Cache:    map[string]any{"pass": true},
		}
		if ac := evaluateAntiCheat(legacyHonest, "claude-opus-5-5"); ac != nil && ac.Detected {
			t.Fatalf("legacy unpreserved conversation-binding mismatch must not trigger jev_sticky_sig_switch, got %+v", ac)
		}
		if !reconcileStealthVerdict(&legacyHonest) {
			t.Fatal("expected reconcileStealthVerdict to clear legacy conversation-binding mismatch")
		}
		stAfter, ok := decodeInto[stealthsession.Verdict](legacyHonest.Stealth)
		if !ok || stAfter.Status != "skipped" || stAfter.StickySigFlip {
			t.Fatalf("expected reconciled stealth skipped & StickySigFlip=false, got %+v", stAfter)
		}

		// Positive 1: real cross-pool signature switch (plain Invalid signature 400) stays caught.
		realSwitch := Verdict{
			Stealth: map[string]any{
				"status":             "split_confirmed",
				"sticky_established": true,
				"sticky_sig_flip":    true,
				"turns": []map[string]any{
					{"turn": 1, "role": "t1_review", "status": 200, "billed_in": 1251, "cache_write": 1249, "has_sig": true, "sig_len": 1600},
					{"turn": 2, "role": "t2_followup", "status": 200, "billed_in": 6979, "cache_read": 5440, "cache_write": 1535, "has_sig": true, "sig_len": 3460},
					{"turn": 3, "role": "t3a_checkmate", "status": 400, "err": "HTTP 400 <nil> messages.3.content.0: Invalid `signature` in `thinking` block (request id: 2026122722344099)"},
				},
			},
			Thinking: map[string]any{"score": 10, "max_score": 10},
			Cache:    map[string]any{"pass": true},
		}
		if ac := evaluateAntiCheat(realSwitch, "claude-sonnet-5"); ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "jev_sticky_sig_switch") {
			t.Fatalf("real cross-pool signature switch must still trigger jev_sticky_sig_switch, got %+v", ac)
		}
		if reconcileStealthVerdict(&realSwitch) {
			t.Fatal("reconcileStealthVerdict must NOT clear real cross-pool signature switch")
		}

		// Positive 2: new v0.1.192+ run with prefix_preserved=true where relay mutates prefix mid-session stays caught.
		modernMutated := Verdict{
			Stealth: map[string]any{
				"status":             "split_confirmed",
				"sticky_established": true,
				"sticky_sig_flip":    true,
				"prefix_preserved":   true,
				"turns": []map[string]any{
					{"turn": 1, "role": "t1_review", "status": 200, "billed_in": 1390, "cache_write": 1386, "has_sig": true, "sig_len": 3996},
					{"turn": 2, "role": "t2_followup", "status": 200, "billed_in": 4887, "cache_read": 1386, "cache_write": 3497, "has_sig": true, "sig_len": 5920},
					{"turn": 3, "role": "t3a_checkmate", "status": 400, "err": "HTTP 400 invalid_request_error messages.3.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation."},
				},
			},
			Thinking: map[string]any{"score": 12, "max_score": 12},
			Cache:    map[string]any{"pass": true},
		}
		if ac := evaluateAntiCheat(modernMutated, "claude-opus-5-5"); ac == nil || !ac.Detected || !hasSignalCode(ac.Signals, "jev_sticky_sig_switch") {
			t.Fatalf("prefix_preserved=true conversation-binding failure must still trigger jev_sticky_sig_switch, got %+v", ac)
		}
		if reconcileStealthVerdict(&modernMutated) {
			t.Fatal("reconcileStealthVerdict must NOT clear prefix_preserved=true binding failure")
		}
	})
}
