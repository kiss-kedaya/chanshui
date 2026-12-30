package integrity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAllNumericBankModelsRecognized(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "fingerprint", "bank.generated.json"))
	if err != nil {
		t.Fatalf("read bank.generated.json: %v", err)
	}
	var bank struct {
		Numeric struct {
			Models []struct {
				ID          string   `json:"id"`
				DisplayName string   `json:"display_name"`
				Family      string   `json:"family"`
				Aliases     []string `json:"aliases"`
			} `json:"models"`
		} `json:"numeric"`
	}
	if err := json.Unmarshal(raw, &bank); err != nil {
		t.Fatalf("unmarshal bank: %v", err)
	}
	if len(bank.Numeric.Models) == 0 {
		t.Fatal("empty numeric bank")
	}
	for _, m := range bank.Numeric.Models {
		want := FingerprintFamily(m.Family)
		if want == "" {
			t.Fatalf("bank model %q has empty family", m.ID)
		}
		if got := ModelFamily(m.ID); got != want {
			t.Errorf("ModelFamily(%q) = %q, want %q", m.ID, got, want)
		}
		for _, alias := range m.Aliases {
			if got := ModelFamily(alias); got != want {
				t.Errorf("ModelFamily(alias %q) = %q, want %q", alias, got, want)
			}
		}
	}
}

func TestExpandedModelAndFingerprintFamilies(t *testing.T) {
	modelCases := []struct{ model, want string }{
		{"claude-opus-5-5", "claude"},
		{"gpt-6.2-sol", "gpt"},
		{"codex-mini-latest", "gpt"},
		{"openai/codex-auto-review", "gpt"},
		{"o1-preview", "gpt"},
		{"o3-mini", "gpt"},
		{"o4-mini", "gpt"},
		{"gemini-4-neon", "gemini"},
		{"deepseek-v4.1-flash", "deepseek"},
		{"grok-4.7", "grok"},
		{"kimi-k3.1-pro", "kimi"},
		{"moonshot-v1-8k", "kimi"},
		{"moonshot.v1", "kimi"},
		{"glm-5.3-flashx", "glm"},
		{"chatglm-4", "glm"},
		{"zhipu-glm-5", "glm"},
		{"qwen3.8-max-0902", "qwen"},
		{"minimax-m3.1-flash", "minimax"},
		{"mimo-v2.6-pro", "mimo"},
		{"hy4", "hunyuan"},
		{"hy4-flash", "hunyuan"},
		{"hy-2.0-pro", "hunyuan"},
		{"hunyuan-turbos", "hunyuan"},
		{"muse-spark-1.3", "muse"},
		{"seed-2.1-turbo", "seed"},
		{"doubao-seed-2.0", "seed"},
		{"openpangu-2.0-pro", "openpangu"},
		{"pangu-2.0-flash", "openpangu"},
		{"step-5-preview", "step"},
		{"step2-16k", "step"},
		{"swe-1.5", "swe"},
		{"ergo-1", "ergo"},
		{"amazon-ergo-pro", "ergo"},
		{"amazon/ergo-pro", "ergo"},
		{"[ent-0.1]gemini-4-argon", "gemini"},
		{"[kiro]claude-haiku-5-5-thinking", "claude"},
		{"[vt-0.2]openai/gpt-6.2-sol", "gpt"},
		{"[proxy][sub]deepseek-v4-1-flash-1017", "deepseek"},
		{"claude-opus-5.5", "claude"},
	}
	for _, tc := range modelCases {
		if got := ModelFamily(tc.model); got != tc.want {
			t.Errorf("ModelFamily(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}

	famCases := []struct{ in, want string }{
		{"openai", "gpt"},
		{"ChatGPT", "gpt"},
		{"codex", "gpt"},
		{"anthropic", "claude"},
		{"xai", "grok"},
		{"x-ai", "grok"},
		{"zhipu", "glm"},
		{"z-ai", "glm"},
		{"chatglm", "glm"},
		{"google", "gemini"},
		{"moonshot", "kimi"},
		{"moonshotai", "kimi"},
		{"amazon ergo", "ergo"},
		{"amazon-ergo", "ergo"},
		{"doubao", "seed"},
		{"pangu", "openpangu"},
		{"hy4", "hunyuan"},
	}
	for _, tc := range famCases {
		if got := FingerprintFamily(tc.in); got != tc.want {
			t.Errorf("FingerprintFamily(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Cross-family substitution across newly supported families must be flagged Fake.
	if got := FingerprintState("qwen3.8-max-0902", "deepseek", "deepseek-v4-pro"); got != FingerprintFake {
		t.Fatalf("qwen->deepseek = %s, want fake", got)
	}
	if got := FingerprintState("codex-mini", "claude", "claude-opus-5"); got != FingerprintFake {
		t.Fatalf("codex->claude = %s, want fake", got)
	}
	if got := FingerprintState("hy4-flash", "hunyuan", "hy4-flash"); got != FingerprintMatch {
		t.Fatalf("hy4-flash->hunyuan = %s, want match", got)
	}
}

func TestFingerprintState(t *testing.T) {
	for _, tc := range []struct{ requested, family, top, want string }{
		{"deepseek-v4.1-flash-1214", "deepseek", "deepseek-flash", FingerprintMatch},
		{"deepseek-flash", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-1017", "deepseek", "deepseek-flash", FingerprintSuspicious},
		{"deepseek-flash", "deepseek", "deepseek-v4.1-flash-1017", FingerprintSuspicious},
		{"deepseek-v4.1-flash", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash", "deepseek", "deepseek-v4.1-flash-0910", FingerprintMatch},
		{"deepseek-v4.1-flash-0910", "deepseek", "deepseek-flash", FingerprintSuspicious},
		{"deepseek-flash", "deepseek", "deepseek-v4.1-flash-0910", FingerprintSuspicious},
		{"deepseek-v4-flash", "deepseek", "deepseek-flash", FingerprintSuspicious},
		{"deepseek-flash", "deepseek", "deepseek-v4-pro", FingerprintSuspicious},
		{"claude-opus-4-6", "claude", "claude-opus-4-6", FingerprintMatch},
		{"claude-opus-5-5", "claude", "claude-opus-5.5", FingerprintMatch},
		{"claude-fable-5-2", "claude", "claude-fable-5.2", FingerprintMatch},
		{"claude-haiku-4-5-20251001", "claude", "claude-haiku-4.5", FingerprintMatch},
		{"claude-opus-4-6", "claude", "claude-opus-4-5", FingerprintSuspicious},
		{"claude-opus-4-6", "claude", "claude-sonnet-4-5", FingerprintFake},
		{"claude-fable-5-2", "claude", "claude-opus-5-5", FingerprintSuspicious},
		{"gpt-6-astra", "gpt", "gpt-5.6-luna", FingerprintSuspicious},
		{"gpt-6.1-sol", "gpt", "gpt-6-astra", FingerprintMatch},
		{"gpt-6-1-sol", "gpt", "gpt-6-astra", FingerprintMatch},
		{"openai/gpt-6.1-sol", "gpt", "gpt-6-astra", FingerprintMatch},
		{"[ent-0.1]gpt-6.1-sol", "gpt", "gpt-6-astra", FingerprintMatch},
		{"gpt-6.1-sol", "gpt", "gpt-6-sol", FingerprintSuspicious},
		{"gpt-6.1-sol", "gpt", "gpt-5.6-luna", FingerprintSuspicious},
		{"gpt-6.2-sol", "gpt", "gpt-6-astra", FingerprintSuspicious},
		{"gpt-6.3-astra", "gpt", "gpt-6-astra", FingerprintSuspicious},
		{"gpt-6.1-sol", "claude", "claude-opus-5.5", FingerprintFake},
		{"gpt-6-sol", "claude", "claude-opus-4-6", FingerprintFake},
		{"gemini-2.5-pro", "unknown", "", FingerprintMatch},
		{"GPT-5.4", "openai", "gpt-5.4", FingerprintMatch},
		{"[kiro]claude-haiku-5-5-thinking", "claude", "claude-haiku-5-5", FingerprintMatch},
		{"[kiro]claude-haiku-5-5-nothinking", "claude", "claude-haiku-5-5", FingerprintMatch},
		{"[kiro]claude-opus-5-5-non-thinking", "claude", "claude-opus-5.5", FingerprintMatch},
		{"[kiro]claude-opus-5-5-no-thinking", "claude", "claude-opus-5.5", FingerprintMatch},
		{"deepseek/deepseek-v4.1-flash-1214-free", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek/deepseek-v4.1-flash-1214:free", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-free", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek/deepseek-v4.1-flash-1214-free", "deepseek", "deepseek-v4.1-flash-1017", FingerprintSuspicious},
		{"deepseek/deepseek-v4.1-flash-1214-free", "qwen", "qwen4-max", FingerprintFake},
		{"deepseek-v4.1-flash-abliterated", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-1214-unc", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-1214-uncensored", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-uncensored", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-1017-uncensored", "deepseek", "deepseek-v4.1-flash-1017", FingerprintMatch},
		{"deepseek/deepseek-v4.1-flash-1214-abliterated:free", "deepseek", "deepseek-v4.1-flash-1214", FingerprintMatch},
		{"deepseek-v4.1-flash-1214-unc", "deepseek", "deepseek-v4.1-flash-1017", FingerprintSuspicious},
		{"deepseek-v4.1-flash-1214-uncensored", "deepseek", "deepseek-v4.1-flash-0910", FingerprintSuspicious},
		{"deepseek-v4.1-flash-abliterated", "deepseek", "deepseek-v4-pro", FingerprintSuspicious},
		{"deepseek-v4.1-flash-abliterated", "qwen", "qwen4-max", FingerprintFake},
		{"claude-opus-5-5-abliterated", "claude", "claude-sonnet-5.5", FingerprintFake},
		{"claude-opus-5-5-unc", "claude", "claude-opus-4-6", FingerprintSuspicious},
		{"anthropic/claude-opus-5-6-discount", "claude", "claude-opus-5.6", FingerprintMatch},
		{"claude-opus-5-6:discount", "claude", "claude-opus-5.6", FingerprintMatch},
		{"anthropic/claude-opus-5-6-thinking-discount[1m]", "claude", "claude-opus-5.6", FingerprintMatch},
		{"claude-opus-5-5[1m]", "claude", "claude-opus-5.5", FingerprintMatch},
		{"[codex] gpt-6.3-astra  [不补]", "gpt", "gpt-6.3-astra", FingerprintMatch},
		{"[薄][次]gemini-4-neon[0.1]", "gemini", "gemini-4-neon", FingerprintMatch},
		{"anthropic/claude-opus-5-6-discount", "claude", "claude-opus-5.5", FingerprintSuspicious},
		{"anthropic/claude-opus-5-6-discount", "claude", "claude-sonnet-5.6", FingerprintFake},
		{"anthropic/claude-opus-5-6-discount", "gpt", "gpt-6.3-astra", FingerprintFake},
		{"claude-opus-5-5[1m]", "claude", "claude-sonnet-5", FingerprintFake},
		{"[codex] gpt-6.3-astra  [不补]", "gpt", "gpt-5.6-luna", FingerprintSuspicious},
		{"claude-opus-5-5-high", "claude", "claude-opus-5.5", FingerprintMatch},
		{"claude-opus-5-5-thinking:free", "claude", "claude-opus-5.5", FingerprintMatch},
		{"claude-opus-5-5-high", "claude", "claude-sonnet-5.5", FingerprintFake},
		{"claude-opus-5-5:free", "claude", "claude-opus-5", FingerprintSuspicious},
		{"openai/gpt-6.3-astra:nitro", "gpt", "gpt-6.3-astra", FingerprintMatch},
		{"openai/gpt-6.3-astra:online", "gpt", "gpt-6.3-astra", FingerprintMatch},
		{"[官逆]gemini-4-argon-high", "gemini", "gemini-4-argon", FingerprintMatch},
		{"gemini-4-hydrogen-xhigh", "gemini", "gemini-4-hydrogen", FingerprintMatch},
		{"deepseek-v4-pro", "deepseek", "deepseek-v4-flash", FingerprintSuspicious},
		{"[ent-0.1]gemini-4-argon", "gemini", "gemini-4-argon", FingerprintMatch},
		{"deepseek-v4-1-flash-1017", "deepseek", "deepseek-v4.1-flash-1017", FingerprintMatch},
		{"claude-opus-5.5", "claude", "claude-opus-5-5", FingerprintMatch},
		// Kimi K3 (thinking ON) <-> SWE-2.1 (pure RL on Kimi K3 base, sampled reasoning max):
		{"kimi-k3", "swe", "swe-2.1", FingerprintMatch},
		{"moonshotai/kimi-k3", "swe", "swe-2.1", FingerprintMatch},
		{"[vip]kimi-k3-thinking", "swe", "swe-2.1", FingerprintMatch},
		{"kimi-k3-20260715", "swe", "swe-2.1", FingerprintMatch},
		{"kimi-k3", "kimi", "kimi-k3", FingerprintMatch},
		// Negative controls: other Kimi versions, other vendors, reverse direction, and real swaps stay Fake.
		{"kimi-k3.1-pro", "swe", "swe-2.1", FingerprintFake},
		{"kimi-k3.2-flash", "swe", "swe-2.1", FingerprintFake},
		{"kimi-k2.8-preview", "swe", "swe-2.1", FingerprintFake},
		{"claude-opus-5-5", "swe", "swe-2.1", FingerprintFake},
		{"gpt-6.3-astra", "swe", "swe-2.1", FingerprintFake},
		{"swe-2.1", "kimi", "kimi-k3", FingerprintFake},
		{"kimi-k3", "glm", "glm-5.3-flashx", FingerprintFake},
		{"kimi-k3", "deepseek", "deepseek-v4.1-flash-1214", FingerprintFake},
	} {
		if got := FingerprintState(tc.requested, tc.family, tc.top); got != tc.want {
			t.Errorf("%s -> %s (%s) = %s, want %s", tc.requested, tc.family, tc.top, got, tc.want)
		}
	}
}

func TestPresentedScore(t *testing.T) {
	if got := PresentedScore(85, 32, 32, FingerprintFake); got != 53 {
		t.Fatalf("fake total %d", got)
	}
	if got := PresentedScore(85, 32, 32, FingerprintSuspicious); got != 85 {
		t.Fatalf("suspicious total %d", got)
	}
	if got := PresentedScore(85, 32, 32, FingerprintMatch); got != 85 {
		t.Fatalf("matching total %d", got)
	}
	// An unconfirmed share is not scored at all, so a stored partial credit is
	// restored to the whole section.
	if got := PresentedScore(87, 8, 21, FingerprintSuspicious); got != 100 {
		t.Fatalf("unconfirmed total %d", got)
	}
	if got := PresentedScore(20, 32, 32, FingerprintFake); got != 0 {
		t.Fatalf("floor %d", got)
	}
}

func TestRequiresVisionAccuracy(t *testing.T) {
	cases := []struct {
		model string
		want  bool
	}{
		// Claude 5+ (must score full K-line vision accuracy, weight 15)
		{"claude-opus-5", true},
		{"claude-opus-5-5", true},
		{"claude-opus-5.5", true},
		{"claude-opus-5-5-20260901", true},
		{"claude-sonnet-5", true},
		{"claude-sonnet-5-5", true},
		{"claude-haiku-5", true},
		{"claude-haiku-5-5", true},
		{"claude-fable-5", true},
		{"claude-fable-5-1", true},
		{"claude-fable-5-2", true},
		{"claude-fable-5.2", true},
		{"claude-mythos-5", true},
		{"claude-5-opus", true},
		{"claude-6-opus", true},
		{"[kiro]claude-opus-5-5-thinking", true},
		{"anthropic/claude-fable-5-2", true},
		{"anthropic/claude-opus-5-6-discount", true},
		{"claude-opus-5-5[1m]", true},
		// GPT 6+ (must score full K-line vision accuracy, weight 15)
		{"gpt-6", true},
		{"gpt-6-sol", true},
		{"gpt-6-astra", true},
		{"gpt-6.1-sol", true},
		{"gpt-6.2-astra", true},
		{"gpt-6.3-astra", true},
		{"gpt-6-3-astra", true},
		{"gpt-7", true},
		{"chatgpt-6", true},
		{"codex-6", true},
		{"openai/gpt-6.3-astra", true},
		{"[ent-0.1]gpt-6.1-sol", true},
		// Legacy Claude 3/4, GPT 4/5/o-series, and other families stay connectivity-only
		{"claude-opus-4-8", false},
		{"claude-opus-4-7", false},
		{"claude-opus-4-6", false},
		{"claude-opus-4-5-20251101", false},
		{"claude-sonnet-4-6", false},
		{"claude-haiku-4-5-20251001", false},
		{"claude-3-7-sonnet", false},
		{"claude-3-5-sonnet", false},
		{"claude-mythos-preview", false},
		{"claude-mythos-20260101", false},
		{"gpt-5.6-terra", false},
		{"gpt-5.6-sol", false},
		{"gpt-5.5", false},
		{"gpt-5.4", false},
		{"gpt-5", false},
		{"gpt-4.5", false},
		{"gpt-4o", false},
		{"o1-preview", false},
		{"o3-mini", false},
		{"o4-mini", false},
		{"codex-mini", false},
		{"codex-5.3", false},
		{"gemini-4-neon", false},
		{"deepseek-v4.1-flash-1214", false},
		{"kimi-k3", false},
		{"qwen4-max", false},
	}
	for _, tc := range cases {
		if got := RequiresVisionAccuracy(tc.model); got != tc.want {
			t.Errorf("RequiresVisionAccuracy(%q) = %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestStripRoutingVariantSuffixBoundaries(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"claude-opus-5-6-discount", "claude-opus-5-6"},
		{"claude-opus-5-6:discount", "claude-opus-5-6"},
		{"claude-opus-5-5[1m]", "claude-opus-5-5"},
		{"gpt-6.3-astra  [不补]", "gpt-6.3-astra"},
		{"claude-opus-5-5[1m][不补]", "claude-opus-5-5"},
		{"claude-opus-5-6[1m]-discount", "claude-opus-5-6"},
		{"[1m]", "[1m]"},
		{"-discount", "-discount"},
		{"claude-opus-5-5[broken", "claude-opus-5-5[broken"},
		{"claude-opus-5-5]", "claude-opus-5-5]"},
		{"claude-opus-5-5[a[b]", "claude-opus-5-5[a"},
	} {
		if got := StripRoutingVariantSuffix(tc.in); got != tc.want {
			t.Errorf("StripRoutingVariantSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
