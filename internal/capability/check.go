package capability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/polygen"
	"io"
	"strings"
	"time"
)

type Result struct {
	Status   string `json:"status"`
	Pass     *bool  `json:"pass"`
	Reason   string `json:"reason"`
	Protocol string `json:"protocol"`
	Evidence any    `json:"evidence,omitempty"`
	Attempts int    `json:"attempts"`
}

var (
	confirmPrefixes = []string{"ack", "ref", "tok", "res", "val", "ok"}
)

func Tools(ctx context.Context, c gateway.Client, model string, timeout int) (Result, error) {
	var nonceBytes [8]byte
	if _, e := rand.Read(nonceBytes[:]); e != nil {
		return Result{}, e
	}
	var extra [3]byte
	if _, e := rand.Read(extra[:]); e != nil {
		return Result{}, e
	}
	nonce := hex.EncodeToString(nonceBytes[:])
	toolName, toolDesc, _, _ := polygen.BusinessTool()
	a := 11 + int(extra[1])%39
	b := 11 + int(extra[2])%39
	expectedSum := a + b
	r := Result{Status: "unknown", Protocol: c.ProtocolFor(model)}
	schema := map[string]any{"type": "object", "properties": map[string]any{"nonce": map[string]string{"type": "string"}, "sum": map[string]string{"type": "integer"}}, "required": []string{"nonce", "sum"}, "additionalProperties": false}
	forceTool := toolName
	if r.Protocol == "messages" && gateway.ClaudeRejectsForcedTool(model) {
		forceTool = ""
	}
	q := gateway.CallRequest{Model: model, Prompt: fmt.Sprintf("Call %s exactly once with nonce %s and sum equal to %d+%d. Do not print the arguments as prose. After the tool result arrives, reply only with the exact confirmation token from its result.", toolName, nonce, a, b), Tools: []gateway.ToolDefinition{{Name: toolName, Description: toolDesc, Parameters: schema}}, ForceTool: forceTool, MaxTokens: 512, Stream: r.Protocol == "responses", TimeoutSeconds: timeout}
	m, e := c.CallMessages(ctx, q)
	r.Attempts = m.Attempts
	if e != nil {
		return r, e
	}
	if m.Err != "" {
		return r, fmt.Errorf("%s", m.Err)
	}
	pass := false
	for _, call := range m.ToolCalls {
		var args struct {
			Nonce string
			Sum   int
		}
		if len(m.ToolCalls) == 1 && call.Name == toolName && call.ID != "" && decodeToolArgs(call.Arguments, &args) == nil && args.Nonce == nonce && args.Sum == expectedSum {
			pass = true
		}
	}
	r.Evidence = m.ToolCalls
	if !pass {
		r.Pass = &pass
		r.Status = "fail"
		r.Reason = "未收到名称、参数均正确的结构化工具调用；普通文本不算工具调用。"
		return r, nil
	}
	confirmation := make([]byte, 13)
	if _, err := rand.Read(confirmation); err != nil {
		r.Status = "unknown"
		r.Pass = nil
		r.Reason = "工具调用已触发，但结果回传校验初始化失败。"
		return r, err
	}
	token := fmt.Sprintf("%s-%s", confirmPrefixes[int(confirmation[0])%len(confirmPrefixes)], hex.EncodeToString(confirmation[1:]))
	c.PinProtocol(m.Protocol)
	q.ForceTool = ""
	q.Stream = m.Protocol == "responses"
	if m.Protocol == "chat" && m.EffortFallback && m.Effort == "none" {
		q.Effort = "none"
	}
	q.ToolReply = &gateway.ToolReply{Call: m.ToolCalls[0], Output: token}
	follow, err := c.CallMessages(ctx, q)
	r.Attempts += follow.Attempts
	if err != nil {
		r.Status = "unknown"
		r.Pass = nil
		r.Reason = "工具调用已触发，但结果回传请求失败，未能完成第二轮验证。"
		return r, err
	}
	if follow.Err != "" {
		r.Status = "unknown"
		r.Pass = nil
		r.Reason = "工具调用已触发，但结果回传请求失败，未能完成第二轮验证。"
		return r, fmt.Errorf("%s", follow.Err)
	}
	roundtrip := containsExactToken(follow.Answer, token) && len(follow.ToolCalls) == 0
	r.Pass = &roundtrip
	r.Evidence = map[string]any{"calls": m.ToolCalls, "roundtrip": roundtrip, "confirmation_received": follow.Answer}
	if roundtrip {
		r.Status = "pass"
		r.Reason = "工具名称、随机参数、调用ID与结果回传均验证通过。"
	} else {
		r.Status = "fail"
		r.Reason = "工具调用格式正确，但对应结果回传未完成，不能算完整通过。"
	}
	return r, nil
}

// containsExactToken reports whether answer contains the 96-bit random
// confirmation token as an intact, non-extended token. Models cannot guess a
// 24-hex-char random token without genuine tool_result roundtrip delivery, so
// polite prose wrappers, markdown backticks, or inline <think> blocks must not
// false-fail honest channels, while truncated/split/extended tokens still fail.
func containsExactToken(answer, token string) bool {
	if token == "" {
		return false
	}
	isTokenChar := func(b byte) bool {
		return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '-' || b == '_'
	}
	for offset := 0; offset < len(answer); {
		idx := strings.Index(answer[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || !isTokenChar(answer[start-1])
		rightOK := end == len(answer) || !isTokenChar(answer[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
	return false
}
func Web(ctx context.Context, c gateway.Client, model string, timeout int) (Result, error) {
	r := Result{Status: "unknown", Protocol: c.ProtocolFor(model)}
	if r.Protocol == "chat" {
		r.Reason = "Chat Completions没有统一的服务端联网工具协议；不根据模型自述判断联网。"
		return r, nil
	}
	q := gateway.CallRequest{Model: model, Prompt: polygen.WebSearchPrompt(time.Now().UTC().Format("2006-01-02")), WebSearch: true, MaxTokens: 1024, Stream: r.Protocol == "responses", TimeoutSeconds: timeout}
	m, e := c.CallMessages(ctx, q)
	r.Attempts = m.Attempts
	if e != nil {
		return r, e
	}
	if m.Err != "" {
		return r, fmt.Errorf("%s", m.Err)
	}
	r.Evidence = map[string]any{"search_completed": m.WebSearchCompleted, "sources": m.SearchURLs}
	if m.WebSearchCompleted && len(m.SearchURLs) > 0 {
		pass := true
		r.Pass = &pass
		r.Status = "pass"
		r.Reason = "响应包含已执行搜索工具和来源证据；不是仅凭模型声称能联网。"
	} else {
		r.Reason = "未收到完整搜索工具与来源证据，联网能力未经验证。"
	}
	return r, nil
}

func decodeToolArgs(raw json.RawMessage, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("extra tool data")
	}
	return nil
}
