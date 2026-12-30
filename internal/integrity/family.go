package integrity

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	oFamily          = regexp.MustCompile(`^o[134](?:[.-]|$)`)
	stepFamily       = regexp.MustCompile(`^step(?:\d|[.-]|$)`)
	sweFamily        = regexp.MustCompile(`^swe(?:\d|[.-]|$)`)
	claudeMajorVerRe = regexp.MustCompile(`^claude[-.](?:[a-z]+[-.])?([0-9]{1,2})(?:$|[^0-9])`)
	gptMajorVerRe    = regexp.MustCompile(`^(?:gpt|chatgpt|codex)[-.]([0-9]{1,2})(?:$|[^0-9])`)
)

// RequiresVisionAccuracy reports whether the claimed model belongs to the
// flagship Claude 5+ (opus/sonnet/haiku/fable/mythos 5.x+) or GPT 6+ series,
// for which full 20-bar K-line chart accuracy (0..100, weight 15) enters the
// main channel score instead of connectivity-only (weight 8).
func RequiresVisionAccuracy(model string) bool {
	m := StripRoutingVariantSuffix(unqualifiedModel(model))
	if sub := claudeMajorVerRe.FindStringSubmatch(m); len(sub) == 2 {
		if major, err := strconv.Atoi(sub[1]); err == nil && major >= 5 {
			return true
		}
	}
	if sub := gptMajorVerRe.FindStringSubmatch(m); len(sub) == 2 {
		if major, err := strconv.Atoi(sub[1]); err == nil && major >= 6 {
			return true
		}
	}
	return false
}

func ModelFamily(model string) string {
	m := unqualifiedModel(model)
	switch {
	case strings.HasPrefix(m, "claude"):
		return "claude"
	case strings.HasPrefix(m, "gpt") || strings.HasPrefix(m, "codex") || oFamily.MatchString(m) || strings.Contains(m, "chatgpt"):
		return "gpt"
	case strings.HasPrefix(m, "gemini"):
		return "gemini"
	case strings.HasPrefix(m, "deepseek"):
		return "deepseek"
	case strings.HasPrefix(m, "grok"):
		return "grok"
	case strings.HasPrefix(m, "kimi") || strings.HasPrefix(m, "moonshot-") || strings.HasPrefix(m, "moonshot.") || m == "moonshot":
		return "kimi"
	case strings.HasPrefix(m, "glm") || strings.HasPrefix(m, "chatglm") || strings.HasPrefix(m, "zhipu"):
		return "glm"
	case strings.HasPrefix(m, "qwen"):
		return "qwen"
	case strings.HasPrefix(m, "minimax"):
		return "minimax"
	case strings.HasPrefix(m, "mimo"):
		return "mimo"
	case strings.HasPrefix(m, "hunyuan") || strings.HasPrefix(m, "hy4") || strings.HasPrefix(m, "hy-"):
		return "hunyuan"
	case strings.HasPrefix(m, "muse"):
		return "muse"
	case strings.HasPrefix(m, "seed") || strings.HasPrefix(m, "doubao"):
		return "seed"
	case strings.HasPrefix(m, "openpangu") || strings.HasPrefix(m, "pangu"):
		return "openpangu"
	case stepFamily.MatchString(m):
		return "step"
	case sweFamily.MatchString(m):
		return "swe"
	case strings.HasPrefix(m, "ergo") || strings.HasPrefix(m, "amazon-ergo") || strings.HasPrefix(m, "amazon.ergo"):
		return "ergo"
	default:
		return ""
	}
}

func FingerprintFamily(family string) string {
	f := strings.ToLower(strings.TrimSpace(family))
	switch f {
	case "openai", "chatgpt", "codex":
		return "gpt"
	case "anthropic":
		return "claude"
	case "xai", "x-ai":
		return "grok"
	case "zhipu", "z-ai", "zhipuai", "chatglm":
		return "glm"
	case "google":
		return "gemini"
	case "moonshot", "moonshotai", "moonshot-ai":
		return "kimi"
	case "amazon ergo", "amazon-ergo", "amazon_ergo":
		return "ergo"
	case "doubao", "bytedance":
		return "seed"
	case "pangu":
		return "openpangu"
	case "hy", "hy4", "tencent":
		return "hunyuan"
	case "xiaomi":
		return "mimo"
	case "stepfun":
		return "step"
	default:
		return f
	}
}

func lineName(value string) string {
	v := strings.ToLower(value)
	for _, item := range []string{"opus", "sonnet", "haiku"} {
		if strings.Contains(v, item) {
			return item
		}
	}
	return ""
}

// StripModelPrefixes normalizes a claimed model name for family/capability
// matching by lowercasing, stripping leading relay bracket tags (e.g.
// "[量]gpt-6.3-astra", "[ais][按次]claude-opus-5-5"), and stripping any
// provider/namespace path prefix (e.g. "Pro/openai/o3-mini").
func StripModelPrefixes(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	// 剥离中转渠道方括号前缀（如 [ent-0.1]gemini-4-argon、[kiro]claude-haiku-5-5-thinking）。
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 || end+1 >= len(m) {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	// 网关会把供应商前缀一起带回来（deepseek-ai/DeepSeek-...），
	// 只比模型本体，否则同样的模型会被当成另一个名字。
	if i := strings.LastIndexByte(m, '/'); i >= 0 {
		m = strings.TrimSpace(m[i+1:])
	}
	// Handle provider-then-bracket forms such as "openai/[vip]gpt-6.3-astra".
	for strings.HasPrefix(m, "[") {
		end := strings.IndexByte(m, ']')
		if end <= 0 || end+1 >= len(m) {
			break
		}
		m = strings.TrimSpace(m[end+1:])
	}
	return m
}

func unqualifiedModel(model string) string {
	return StripModelPrefixes(model)
}

var routingVariantSuffixes = []string{
	"-non-thinking",
	"-no-thinking",
	"-nothinking",
	"-thinking",
	":thinking",
	":extended",
	":exacto",
	":online",
	":nitro",
	":floor",
	":free",
	"-free",
	":discount",
	"-discount",
	"-minimal",
	"-medium",
	"-xhigh",
	"-high",
	"-low",
	"-abliterated",
	"-uncensored",
	"-unc",
}

// StripRoutingVariantSuffix strips well-known aggregator/relay routing,
// free/discount billing-tier, thinking-mode, reasoning-effort, open-weight
// refusal-ablation suffixes (e.g. ":free", "-free", "-discount", ":discount",
// "-thinking", "-high", ":nitro", "-abliterated", "-uncensored", "-unc"),
// and trailing relay bracket tags (e.g. "[1m]", "[不补]", "[0.1]") without
// touching real model tier names such as "-pro", "-max", "-lite", "-mini",
// "-flash", or "-fast".
func StripRoutingVariantSuffix(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	for {
		stripped := false
		for _, suffix := range routingVariantSuffixes {
			if strings.HasSuffix(m, suffix) && len(m) > len(suffix) {
				m = strings.TrimSpace(strings.TrimSuffix(m, suffix))
				stripped = true
				break
			}
		}
		if !stripped && strings.HasSuffix(m, "]") {
			if open := strings.LastIndexByte(m, '['); open > 0 {
				if trimmed := strings.TrimSpace(m[:open]); trimmed != "" {
					m = trimmed
					stripped = true
				}
			}
		}
		if !stripped {
			return m
		}
	}
}

func CanonModel(model string) string {
	model = StripRoutingVariantSuffix(unqualifiedModel(model))
	if strings.EqualFold(strings.TrimSpace(model), "deepseek-flash") {
		model = "deepseek-v4.1-flash-1214"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(model)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Fingerprint attribution states. A different family or a different named
// Claude line is a confirmed substitution. Any other name mismatch may just be
// a name the library does not carry, so it stays suspicious and keeps part of
// the section's points.
const (
	FingerprintMatch      = "match"
	FingerprintSuspicious = "suspicious"
	FingerprintFake       = "fake"
)

func isEightDigitDate(s string) bool {
	if len(s) != 8 || s[0] != '2' || s[1] != '0' {
		return false
	}
	for i := 0; i < 8; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isKimiK3SWE21Alias(claimed, actual string) bool {
	if actual != "swe21" {
		return false
	}
	if claimed == "kimik3" {
		return true
	}
	return strings.HasPrefix(claimed, "kimik3") && isEightDigitDate(claimed[len("kimik3"):])
}

func FingerprintState(requested, family, topModel string) string {
	claimed := CanonModel(requested)
	actual := CanonModel(topModel)
	// Cognition's SWE-2.1 is pure RL on Moonshot's open-weight Kimi K3 base and
	// was enrolled in the upstream numeric bank with reasoning enabled (max),
	// whereas the upstream kimi-k3 reference was collected with reasoning
	// disabled. Live Moonshot/relay kimi-k3 endpoints run with thinking enabled
	// by default and consistently attribute to swe-2.1 across independent 1P/3P
	// hosts. Accept swe-2.1 strictly for claimed kimi-k3 (never for
	// kimi-k3.1-pro / kimi-k3.2-flash / other vendors, and never in reverse).
	if isKimiK3SWE21Alias(claimed, actual) {
		return FingerprintMatch
	}
	want, got := ModelFamily(requested), FingerprintFamily(family)
	if want != "" && got != "" && got != "unknown" && want != got {
		return FingerprintFake
	}
	wantLine, gotLine := lineName(requested), lineName(topModel)
	if wantLine != "" && gotLine != "" && wantLine != gotLine {
		return FingerprintFake
	}
	if claimed != "" && actual != "" && claimed != actual {
		// A non-dated version claim is compatible with any dated baseline of
		// the same version; the report still shows which date matched.
		// shortcut: library membership is not consulted, so an unlisted
		// same-family name stays suspicious instead of fake.
		if claimed == "deepseekv41flash" && strings.HasPrefix(actual, "deepseekv41flash") {
			return FingerprintMatch
		}
		// Upstream numeric bank merges gpt-6-astra and gpt-6.1-sol into one
		// baseline ("gpt-6-astra", display "gpt-6-astra/6.1-sol") because their
		// number distributions are indistinguishable across endpoints.
		if claimed == "gpt61sol" && actual == "gpt6astra" {
			return FingerprintMatch
		}
		if want == "claude" {
			if strings.HasPrefix(claimed, actual) && isEightDigitDate(claimed[len(actual):]) {
				return FingerprintMatch
			}
			if strings.HasPrefix(actual, claimed) && isEightDigitDate(actual[len(claimed):]) {
				return FingerprintMatch
			}
		}
		return FingerprintSuspicious
	}
	return FingerprintMatch
}

// Diluted is true only for a confirmed substitution.
func Diluted(requested, family, topModel string) bool {
	return FingerprintState(requested, family, topModel) == FingerprintFake
}

// Confirmed reports whether a numeric baseline pinned the model with certainty.
// Behavioral attribution and anything below 99.9% never move the score.
func Confirmed(basis string, prob float64) bool {
	return basis != "behavioral" && prob >= 0.999
}

// PresentedScore is the total shown to visitors. The fingerprint share is
// rescaled to the current rule, so reports saved earlier follow it too.
// Coefficient is the whole section's share of the total. Only a confirmed
// substitution costs points; every other state keeps the section whole so the
// fingerprint never scores on weak evidence.
func PresentedScore(score, contribution, coefficient int, state string) int {
	if coefficient <= 0 {
		return score
	}
	target := coefficient
	if state == FingerprintFake {
		target = 0
	}
	if target == contribution {
		return score
	}
	if next := score - contribution + target; next > 0 {
		return next
	}
	return 0
}
