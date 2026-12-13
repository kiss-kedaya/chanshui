package gateway

import "testing"

func TestProviderQualifiedProtocol(t *testing.T) {
	for model, want := range map[string]string{
		"anthropic/claude-fable-5":             "messages",
		"openai/gpt-6.1-sol":                   "responses",
		"codex-mini-latest":                    "responses",
		"openai/codex-auto-review":             "responses",
		"codex":                                "responses",
		"moonshotai/kimi-k3":                   "chat",
		"Pro/moonshotai/Kimi-K2.5":             "chat",
		"moonshot-v1-128k":                     "chat",
		"deepseek-ai/DeepSeek-V4.1-Flash-1017": "chat",
		"kimi-k3":                              "chat",
		"[kiro]claude-haiku-5-5-thinking":      "messages",
		"[ent-0.1]openai/gpt-6.2-sol":          "responses",
		"[proxy]Pro/moonshotai/Kimi-K2":        "chat",
	} {
		if got := Protocol(model); got != want {
			t.Errorf("%s: got %s want %s", model, got, want)
		}
	}
	for model, want := range map[string]bool{
		"kimi-k3":                           true,
		"kimi-k3.1-pro":                     true,
		"moonshotai/kimi-k2.5":              true,
		"Pro/moonshotai/Kimi-K2-Thinking":   true,
		"moonshot-v1-32k":                   true,
		"bedrock/moonshot.kimi-k2-thinking": true,
		"[proxy]Pro/moonshotai/Kimi-K2":     true,
		"deepseek-v4-pro":                   false,
		"claude-opus-5":                     false,
		"gpt-6":                             false,
	} {
		if got := IsKimi(model); got != want {
			t.Errorf("IsKimi(%s) = %v, want %v", model, got, want)
		}
	}
}
