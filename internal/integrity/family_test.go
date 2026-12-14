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
		{"gpt-6-sol", "claude", "claude-opus-4-6", FingerprintFake},
		{"gemini-2.5-pro", "unknown", "", FingerprintMatch},
		{"GPT-5.4", "openai", "gpt-5.4", FingerprintMatch},
		{"[kiro]claude-haiku-5-5-thinking", "claude", "claude-haiku-5-5", FingerprintMatch},
		{"[kiro]claude-haiku-5-5-nothinking", "claude", "claude-haiku-5-5", FingerprintMatch},
		{"[ent-0.1]gemini-4-argon", "gemini", "gemini-4-argon", FingerprintMatch},
		{"deepseek-v4-1-flash-1017", "deepseek", "deepseek-v4.1-flash-1017", FingerprintMatch},
		{"claude-opus-5.5", "claude", "claude-opus-5-5", FingerprintMatch},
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
