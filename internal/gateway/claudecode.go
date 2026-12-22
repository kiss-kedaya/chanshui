package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf16"
)

const (
	// DefaultCLIVersion is the single source of truth for the official Claude
	// Code CLI version shared between User-Agent and cc_version in the billing
	// attribution block.
	DefaultCLIVersion = "2.1.321"

	// DefaultClaudeMimicSystemTokens is the nominal token overhead added by the
	// minimal two-block Claude Code system prefix (billing header + identity
	// sentence + system framing). Actual Claude BPE cost is ~39-46 tokens.
	DefaultClaudeMimicSystemTokens = 44

	// DefaultCodexCLIVersion and DefaultCodexOriginator form a paired official
	// Codex TUI identity for adaptive header-only mimicry on codex_cli_only gates.
	DefaultCodexCLIVersion = "0.178.0"
	DefaultCodexOriginator = "codex-tui"
	DefaultCodexUA         = DefaultCodexOriginator + "/" + DefaultCodexCLIVersion + " (Linux 6.8.0; x86_64) xterm-256color"

	claudeCodeBillingSalt    = "59cf53e54c78"
	claudeCodeBillingPrefix  = "x-anthropic-billing-header"
	claudeCodeIdentityPrompt = "You are Claude Code, Anthropic's official CLI for Claude."

	// Safe non-OAuth Claude Code beta set. Intentionally omits oauth-2025-04-20
	// because Anthropic API-key endpoints reject oauth beta while OAuth relays
	// automatically insert it upstream.
	claudeCodeMimicDefaultBeta = "claude-code-20250219,interleaved-thinking-2025-05-14,fine-grained-tool-streaming-2025-05-14"
	claudeTokenCountingBeta    = "token-counting-2024-11-01"
)

var defaultSDKUAs = []string{
	"anthropic-sdk-typescript/0.39.0",
	"anthropic-sdk-python/0.49.0",
	"anthropic-sdk-go/1.4.0",
	"anthropic-sdk-typescript/0.38.0",
	"anthropic-sdk-python/0.48.0",
}

type stainlessPlatform struct {
	os             string
	arch           string
	runtimeVersion string
}

var stainlessPlatforms = []stainlessPlatform{
	{os: "Linux", arch: "arm64", runtimeVersion: "v24.3.0"},
	{os: "Linux", arch: "x64", runtimeVersion: "v22.14.0"},
	{os: "MacOS", arch: "arm64", runtimeVersion: "v22.15.0"},
	{os: "MacOS", arch: "arm64", runtimeVersion: "v24.1.0"},
	{os: "Windows", arch: "x64", runtimeVersion: "v22.14.0"},
}

// ClientGateKind classifies an upstream official-client restriction gate.
type ClientGateKind string

const (
	ClientGateNone       ClientGateKind = ""
	ClientGateClaudeCode ClientGateKind = "claude_code"
	ClientGateCodex      ClientGateKind = "codex_cli"
)

var (
	claudeGateCNRe             = regexp.MustCompile(`(?i)(只允许|仅允许|仅限|仅支持|只接受|仅接受|请使用(?:最新)?(?:官方)?)\s*(?:最新\s*)?(?:官方\s*)?claude\s*code`)
	claudeCodingClientGateCNRe = regexp.MustCompile(`(?i)claude.*(?:只允许|仅允许|仅限|仅支持|只接受|仅接受|请使用).*(?:官方|正版).*(?:交互式)?(?:编程|代码|终端|命令行)?客户端`)
	codexGateCNRe              = regexp.MustCompile(`(?i)(只允许|仅允许|仅限|仅支持|只接受|仅接受|请使用(?:最新)?(?:官方)?)\s*(?:最新\s*)?(?:官方\s*)?codex`)
	openaiCodingClientGateCNRe = regexp.MustCompile(`(?i)(?:openai|gpt).*(?:只允许|仅允许|仅限|仅支持|只接受|仅接受|请使用).*(?:官方|正版).*(?:交互式)?(?:编程|代码|终端|命令行)?客户端`)
	claudeCodeBillingLineRe    = regexp.MustCompile(`(?i)x-anthropic-billing-header\s*:\s*cc_version=[0-9a-zA-Z._-]{1,32}\s*;\s*cc_entrypoint=cli\s*;?`)
	claudeCodeIdentityLineRe   = regexp.MustCompile(`(?i)\b(?:you are|i am|i'm)\s+claude code,\s*anthropic's official cli for claude\.?`)
	claudeBuiltinTimeNoteRe    = regexp.MustCompile(`(?i)for time estimates only:\s*you write at about\s+\d+(?:\.\d+)?\s*s(?:econds?)?\s+per\s+1,?000\s+tokens\.?`)
	claudeMimicListPrefixRe    = regexp.MustCompile(`^\s*(?:\d+[.)]\s*|[-*>•]\s*)`)
)

// StripKnownClaudeBuiltinContext removes only Anthropic's official built-in
// single-sentence time-estimate line (introduced on Claude 5.6: "For time
// estimates only: you write at about X s per 1,000 tokens."). Any surrounding
// custom or injected instructions stay intact so injection detection is never
// weakened.
func StripKnownClaudeBuiltinContext(text string) string {
	normalized := strings.ReplaceAll(text, "\u2019", "'")
	rawLines := strings.Split(normalized, "\n")
	type lineItem struct {
		text    string
		isFence bool
	}
	kept := make([]lineItem, 0, len(rawLines))
	matchedAny := false
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if claudeBuiltinTimeNoteRe.MatchString(trimmed) {
			matchedAny = true
			rest := claudeBuiltinTimeNoteRe.ReplaceAllString(trimmed, "")
			rest = claudeMimicListPrefixRe.ReplaceAllString(rest, "")
			rest = strings.Trim(rest, " \t\r\"'`*:;,-•>")
			if rest != "" {
				kept = append(kept, lineItem{text: rest})
			}
			continue
		}
		isFence := strings.HasPrefix(trimmed, "```") && len(trimmed) <= 16
		kept = append(kept, lineItem{text: trimmed, isFence: isFence})
	}
	out := make([]string, 0, len(kept))
	for _, item := range kept {
		if matchedAny && item.isFence {
			continue
		}
		out = append(out, item.text)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// StripKnownClaudeMimicContext removes only the minimal two-block official CLI
// identity prefix injected by chanshui when ClaudeCodeMimic is active
// (x-anthropic-billing-header + "You are Claude Code, Anthropic's official CLI
// for Claude."). Any additional system instructions or injected text remain
// intact so injection detectors stay active under ClaudeCodeMimic.
func StripKnownClaudeMimicContext(text string) string {
	normalized := strings.ReplaceAll(text, "\u2019", "'")
	rawLines := strings.Split(normalized, "\n")
	type lineItem struct {
		text    string
		isFence bool
	}
	kept := make([]lineItem, 0, len(rawLines))
	matchedAny := false
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		if claudeCodeBillingLineRe.MatchString(trimmed) || claudeCodeIdentityLineRe.MatchString(trimmed) {
			matchedAny = true
			rest := claudeCodeBillingLineRe.ReplaceAllString(trimmed, "")
			rest = claudeCodeIdentityLineRe.ReplaceAllString(rest, "")
			rest = claudeMimicListPrefixRe.ReplaceAllString(rest, "")
			rest = strings.Trim(rest, " \t\r\"'`*:;,-•")
			if rest != "" {
				kept = append(kept, lineItem{text: rest})
			}
			continue
		}
		isFence := strings.HasPrefix(trimmed, "```") && len(trimmed) <= 16
		kept = append(kept, lineItem{text: trimmed, isFence: isFence})
	}
	out := make([]string, 0, len(kept))
	for _, item := range kept {
		if matchedAny && item.isFence {
			continue
		}
		out = append(out, item.text)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// NewClientIdentity returns a random 64-hex device ID and an RFC 4122 UUIDv4
// session ID suitable for Anthropic metadata.user_id and Codex session headers.
func NewClientIdentity() (deviceID, sessionID string) {
	var dev [32]byte
	if _, err := rand.Read(dev[:]); err == nil {
		deviceID = hex.EncodeToString(dev[:])
	} else {
		sum := sha256.Sum256([]byte("device-fallback"))
		deviceID = hex.EncodeToString(sum[:])
	}
	var u [16]byte
	if _, err := rand.Read(u[:]); err == nil {
		sessionID = formatUUIDv4(u)
	} else {
		sum := sha256.Sum256([]byte("session-fallback"))
		copy(u[:], sum[:16])
		sessionID = formatUUIDv4(u)
	}
	return deviceID, sessionID
}

func formatUUIDv4(b [16]byte) string {
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (c *Client) clientDeviceAndSession() (deviceID, sessionID string) {
	deviceID = strings.TrimSpace(c.ClientDeviceID)
	sessionID = strings.TrimSpace(c.ClientSessionID)
	if len(deviceID) != 64 {
		sum := sha256.Sum256([]byte("dev:" + c.BaseURL))
		deviceID = hex.EncodeToString(sum[:])
	}
	if len(sessionID) != 36 {
		sum := sha256.Sum256([]byte("sess:" + c.BaseURL))
		var u [16]byte
		copy(u[:], sum[:16])
		sessionID = formatUUIDv4(u)
	}
	return deviceID, sessionID
}

func (c *Client) sessionUUID() string {
	_, sessionID := c.clientDeviceAndSession()
	return sessionID
}

func (c *Client) defaultSDKUA() string {
	if c.sdkUA != "" {
		return c.sdkUA
	}
	deviceID, _ := c.clientDeviceAndSession()
	sum := sha256.Sum256([]byte("sdk-ua:" + deviceID))
	return defaultSDKUAs[int(sum[0])%len(defaultSDKUAs)]
}

func (c *Client) stainlessPlatform() stainlessPlatform {
	deviceID, _ := c.clientDeviceAndSession()
	sum := sha256.Sum256([]byte("stainless-plat:" + deviceID))
	return stainlessPlatforms[int(sum[0])%len(stainlessPlatforms)]
}

// metadataUserID builds the broadly compatible Claude Code metadata.user_id
// string: user_<64hex>_account__session_<uuid> (123 chars, <=256 Anthropic cap).
func (c *Client) metadataUserID() string {
	deviceID, sessionID := c.clientDeviceAndSession()
	return "user_" + deviceID + "_account__session_" + sessionID
}

func (c *Client) cliVersion() string {
	ua := strings.TrimSpace(c.ua())
	lower := strings.ToLower(ua)
	if strings.HasPrefix(lower, "claude-cli/") {
		rest := ua[len("claude-cli/"):]
		if idx := strings.IndexAny(rest, " ("); idx > 0 {
			rest = rest[:idx]
		}
		if parts := strings.Split(rest, "."); len(parts) == 3 {
			return rest
		}
	}
	return DefaultCLIVersion
}

// ComputeClaudeCodeFingerprint replicates official Claude Code CLI's cc_version
// 3-hex suffix algorithm: sample UTF-16 code units at 0-based indices 4, 7, 20
// from the first user text (padding with '0'), decode via UTF-16, and take the
// first 3 lowercase hex chars of SHA256(salt + sample + cliVersion).
func ComputeClaudeCodeFingerprint(firstUserText, cliVersion string) string {
	indices := [...]int{4, 7, 20}
	var unitsBuf [22]uint16
	textUnits := unitsBuf[:0]
	for _, r := range firstUserText {
		textUnits = utf16.AppendRune(textUnits, r)
		if len(textUnits) > indices[len(indices)-1] {
			break
		}
	}
	var chars [len(indices)]uint16
	for idx, pos := range indices {
		if pos < len(textUnits) {
			chars[idx] = textUnits[pos]
		} else {
			chars[idx] = '0'
		}
	}
	sample := string(utf16.Decode(chars[:]))
	sum := sha256.Sum256([]byte(claudeCodeBillingSalt + sample + cliVersion))
	return hex.EncodeToString(sum[:])[:3]
}

// BuildBillingAttributionText constructs the Claude Code system[0] billing
// attribution text matching CLI 2.1.x (cc_version + cc_entrypoint=cli, no cch).
func BuildBillingAttributionText(firstUserText, cliVersion string) string {
	if strings.TrimSpace(cliVersion) == "" {
		cliVersion = DefaultCLIVersion
	}
	fp := ComputeClaudeCodeFingerprint(firstUserText, cliVersion)
	return fmt.Sprintf("%s: cc_version=%s.%s; cc_entrypoint=cli;", claudeCodeBillingPrefix, cliVersion, fp)
}

func isCountTokensPath(path string) bool {
	return strings.HasSuffix(strings.TrimSpace(path), "/messages/count_tokens")
}

func mergeBetaTokens(lists ...string) string {
	var flags []string
	seen := map[string]bool{}
	for _, raw := range lists {
		for _, f := range strings.Split(raw, ",") {
			f = strings.TrimSpace(f)
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			flags = append(flags, f)
		}
	}
	return strings.Join(flags, ",")
}

// applyClaudeHeaders writes standard SDK headers by default and switches to
// paired Claude Code CLI headers when c.ClaudeCodeMimic is enabled.
func (c *Client) applyClaudeHeaders(req *http.Request, beta, path string) {
	if c.Key != "" {
		req.Header.Set("x-api-key", c.Key)
	}
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("content-type", "application/json")
	req.Header.Set("user-agent", c.ua())

	if !c.ClaudeCodeMimic {
		if trimmed := strings.TrimSpace(beta); trimmed != "" {
			req.Header.Set("anthropic-beta", trimmed)
		}
		return
	}

	plat := c.stainlessPlatform()
	req.Header.Set("x-app", "cli")
	req.Header.Set("accept", "application/json")
	req.Header.Set("anthropic-dangerous-direct-browser-access", "true")
	req.Header.Set("x-claude-code-session-id", c.sessionUUID())
	req.Header.Set("x-stainless-lang", "js")
	req.Header.Set("x-stainless-package-version", "0.94.0")
	req.Header.Set("x-stainless-os", plat.os)
	req.Header.Set("x-stainless-arch", plat.arch)
	req.Header.Set("x-stainless-runtime", "node")
	req.Header.Set("x-stainless-runtime-version", plat.runtimeVersion)
	req.Header.Set("x-stainless-retry-count", "0")

	if isCountTokensPath(path) {
		req.Header.Set("anthropic-beta", mergeBetaTokens(claudeCodeMimicDefaultBeta, claudeTokenCountingBeta, beta))
	} else {
		req.Header.Set("anthropic-beta", mergeBetaTokens(claudeCodeMimicDefaultBeta, beta))
	}
}

// applyCodexHeaders writes paired official Codex TUI headers when
// c.CodexCLIMimic is enabled (zero body/token mutation).
func (c *Client) applyCodexHeaders(req *http.Request) {
	if !c.CodexCLIMimic {
		req.Header.Set("User-Agent", c.compatibleUA())
		return
	}
	sid := c.sessionUUID()
	req.Header.Set("User-Agent", DefaultCodexUA)
	req.Header.Set("originator", DefaultCodexOriginator)
	req.Header.Set("version", DefaultCodexCLIVersion)
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("X-Codex-Window-ID", sid)
	req.Header.Set("session_id", sid)
}

func firstUserTextFromWire(msgs []wireMessage) string {
	for _, msg := range msgs {
		if msg.Role != "user" {
			continue
		}
		return extractTextFromAnyContent(msg.Content)
	}
	return ""
}

func firstUserTextFromRaw(body map[string]any) string {
	rawMsgs, ok := body["messages"]
	if !ok || rawMsgs == nil {
		return ""
	}
	switch list := rawMsgs.(type) {
	case []any:
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			if role != "user" {
				continue
			}
			return extractTextFromAnyContent(m["content"])
		}
	case []map[string]any:
		for _, m := range list {
			role, _ := m["role"].(string)
			if role != "user" {
				continue
			}
			return extractTextFromAnyContent(m["content"])
		}
	}
	return ""
}

func extractTextFromAnyContent(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			t, _ := m["type"].(string)
			if t == "text" {
				if text, ok := m["text"].(string); ok {
					return text
				}
			}
		}
	case []map[string]any:
		for _, m := range v {
			t, _ := m["type"].(string)
			if t == "text" {
				if text, ok := m["text"].(string); ok {
					return text
				}
			}
		}
	}
	return ""
}

func (c *Client) prependMimicWireSystem(existing []wireSystemBlock, firstUserText string) []wireSystemBlock {
	hasBilling := false
	hasIdentity := false
	for _, b := range existing {
		if strings.HasPrefix(b.Text, claudeCodeBillingPrefix) {
			hasBilling = true
		}
		if strings.Contains(strings.ToLower(b.Text), "claude code, anthropic's official cli for claude") {
			hasIdentity = true
		}
	}
	prefix := make([]wireSystemBlock, 0, 2+len(existing))
	if !hasBilling {
		prefix = append(prefix, wireSystemBlock{
			Type: "text",
			Text: BuildBillingAttributionText(firstUserText, c.cliVersion()),
		})
	}
	if !hasIdentity {
		prefix = append(prefix, wireSystemBlock{
			Type: "text",
			Text: claudeCodeIdentityPrompt,
		})
	}
	prefix = append(prefix, existing...)
	return prefix
}

// applyClaudeRawBody returns a shallow copy of body. When ClaudeCodeMimic is
// enabled on non-count_tokens paths, it attaches CLI metadata.user_id and
// prepends the minimal two-block Claude Code system prefix. Never mutates the
// caller's map, and never injects metadata or system when ClaudeCodeMimic is off.
func (c *Client) applyClaudeRawBody(body map[string]any, path string) map[string]any {
	out := make(map[string]any, len(body)+2)
	for k, v := range body {
		out[k] = v
	}
	if isCountTokensPath(path) || !c.ClaudeCodeMimic {
		return out
	}
	if _, exists := out["metadata"]; !exists || out["metadata"] == nil {
		out["metadata"] = map[string]any{"user_id": c.metadataUserID()}
	}

	existing := normalizeRawSystemBlocks(out["system"])
	hasBilling := false
	hasIdentity := false
	for _, item := range existing {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		text, _ := m["text"].(string)
		if strings.HasPrefix(text, claudeCodeBillingPrefix) {
			hasBilling = true
		}
		if strings.Contains(strings.ToLower(text), "claude code, anthropic's official cli for claude") {
			hasIdentity = true
		}
	}
	merged := make([]any, 0, 2+len(existing))
	if !hasBilling {
		merged = append(merged, map[string]any{
			"type": "text",
			"text": BuildBillingAttributionText(firstUserTextFromRaw(out), c.cliVersion()),
		})
	}
	if !hasIdentity {
		merged = append(merged, map[string]any{
			"type": "text",
			"text": claudeCodeIdentityPrompt,
		})
	}
	merged = append(merged, existing...)
	out["system"] = merged
	return out
}

func normalizeRawSystemBlocks(raw any) []any {
	switch v := raw.(type) {
	case nil:
		return nil
	case string:
		if v == "" {
			return nil
		}
		return []any{map[string]any{"type": "text", "text": v}}
	case []any:
		cp := make([]any, len(v))
		copy(cp, v)
		return cp
	case []map[string]any:
		cp := make([]any, 0, len(v))
		for _, item := range v {
			cp = append(cp, item)
		}
		return cp
	default:
		return nil
	}
}

func collapseSpaceLower(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

// IsClaudeCodeClientGateText reports whether text explicitly restricts access
// to official Claude Code clients (or rejects non-Claude-Code OAuth usage).
func IsClaudeCodeClientGateText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if claudeGateCNRe.MatchString(trimmed) || claudeCodingClientGateCNRe.MatchString(trimmed) {
		return true
	}
	lower := collapseSpaceLower(trimmed)
	for _, needle := range []string{
		"please use the official claude code",
		"use the official claude code",
		"official claude code client",
		"only allows claude code",
		"only allow claude code",
		"restricted to claude code",
		"claude code client only",
		"claude code clients only",
		"claude code cli only",
		"claude code only",
		"requires official claude code",
		"requires the official claude code",
		"must use claude code",
		"must use the official claude code",
		"only authorized for use with claude code",
		"third-party apps now draw from your extra usage",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	if strings.Contains(lower, "claude code") &&
		(strings.Contains(lower, "accept requests only from") ||
			strings.Contains(lower, "only accept requests from") ||
			strings.Contains(lower, "only accepts requests from") ||
			strings.Contains(lower, "serves claude code only") ||
			strings.Contains(lower, "only serve claude code")) {
		return true
	}
	return false
}

// IsCodexClientGateText reports whether text explicitly restricts access to
// official Codex clients or enforces a Codex client version gate.
func IsCodexClientGateText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if codexGateCNRe.MatchString(trimmed) || openaiCodingClientGateCNRe.MatchString(trimmed) {
		return true
	}
	lower := collapseSpaceLower(trimmed)
	for _, needle := range []string{
		"only allows codex official clients",
		"only allow codex official clients",
		"only allows codex",
		"only allow codex",
		"codex official client",
		"codex cli only",
		"codex_cli_only",
		"restricted to codex",
		"please use the official codex",
		"use the official codex",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	if strings.Contains(lower, "codex") &&
		(strings.Contains(lower, "accept requests only from") ||
			strings.Contains(lower, "only accept requests from") ||
			strings.Contains(lower, "only accepts requests from") ||
			strings.Contains(lower, "serves codex only")) {
		return true
	}
	if (strings.Contains(lower, "openai") || strings.Contains(lower, "gpt")) &&
		(strings.Contains(lower, "official interactive coding client") ||
			strings.Contains(lower, "official coding client") ||
			strings.Contains(lower, "official coding cli")) &&
		(strings.Contains(lower, "only") ||
			strings.Contains(lower, "please use") ||
			strings.Contains(lower, "must use") ||
			strings.Contains(lower, "require") ||
			strings.Contains(lower, "restricted") ||
			strings.Contains(lower, "upgrade")) {
		return true
	}
	if strings.Contains(lower, "your codex version") &&
		(strings.Contains(lower, "minimum required version") || strings.Contains(lower, "maximum allowed version")) {
		return true
	}
	return false
}

// IsClientGateReply reports whether a short response text is a synthetic
// official-client restriction reply (HTTP 200 gate stub).
func IsClientGateReply(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len([]rune(trimmed)) > 240 {
		return false
	}
	return IsClaudeCodeClientGateText(trimmed) || IsCodexClientGateText(trimmed)
}

func isZeroUsageMetrics(m Metrics) bool {
	return m.InputTokens == 0 && m.OutputTokens == 0 &&
		m.CacheRead == 0 && m.CacheCreation5m == 0 && m.CacheCreation1h == 0
}

// ClassifyClientGate inspects any gateway Metrics result for a high-confidence
// official-client restriction gate (HTTP 400/403 error or HTTP 200 zero-token
// synthetic gate reply).
func ClassifyClientGate(m Metrics) ClientGateKind {
	if m.Status == http.StatusBadRequest || m.Status == http.StatusForbidden {
		if IsClaudeCodeClientGateText(m.Err) {
			return ClientGateClaudeCode
		}
		if IsCodexClientGateText(m.Err) {
			return ClientGateCodex
		}
		return ClientGateNone
	}
	if m.Status == http.StatusOK && isZeroUsageMetrics(m) && IsClientGateReply(m.Answer) {
		if IsClaudeCodeClientGateText(m.Answer) {
			return ClientGateClaudeCode
		}
		if IsCodexClientGateText(m.Answer) {
			return ClientGateCodex
		}
	}
	return ClientGateNone
}

// ClassifyPreflightClientGate inspects a bare "hi" preflight Metrics result.
// Because a real LLM answering bare "hi" never outputs an access-restriction
// imperative, HTTP 200 short client-gate replies are caught even if a proxy
// fabricates non-zero token counts.
func ClassifyPreflightClientGate(m Metrics) ClientGateKind {
	if kind := ClassifyClientGate(m); kind != ClientGateNone {
		return kind
	}
	if m.Status == http.StatusOK && IsClientGateReply(m.Answer) {
		if IsClaudeCodeClientGateText(m.Answer) {
			return ClientGateClaudeCode
		}
		if IsCodexClientGateText(m.Answer) {
			return ClientGateCodex
		}
	}
	return ClientGateNone
}
