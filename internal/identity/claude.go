package identity

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kiss-kedaya/chanshui/internal/polygen"
)

// SignatureHeader represents the unencrypted metadata header of an Anthropic
// thinking signature. Only envelope version, canonical model ID, and compact flag
// are extracted — account IDs and UUIDs are never retained or logged.
type SignatureHeader struct {
	Envelope *uint64
	Model    string
	Compact  bool
}

type pbField struct {
	num   int
	wt    int
	uval  uint64
	bytes []byte
}

var (
	sigModelRe = regexp.MustCompile(`^claude-[a-z0-9]+(?:-[a-z0-9]+){1,6}$`)
	sigB64Re   = regexp.MustCompile(`^[A-Za-z0-9+/_-]+={0,2}$`)

	claudeNamedRe   = regexp.MustCompile(`(?:^|[\s:'"(])'?(claude-[a-z]+-\d+(?:-\d+)?(?:-\d{8})?)'?\s+(?:does not support|requires)\b`)
	claudeNamedOnRe = regexp.MustCompile(`\bnot supported on (?:anthropic/)?(claude-[a-z]+-\d+(?:[.-]\d+)?(?:-\d{8})?)\b`)
	claudeGenV1Re   = regexp.MustCompile(`type "tool" and "any" are not supported for this model`)
	claudeGenRe     = regexp.MustCompile(`is not supported for this model|does not match any of the expected tags`)
	claudeMaskedRe  = regexp.MustCompile(`(?i)upstream request failed|^\s*request failed`)
	claudeCapRe     = regexp.MustCompile(`(?i)max_tokens:\s*\d+\s*>\s*(\d+),\s*which is the maximum allowed number of output tokens(?: for\s+'?([a-z0-9.*_-]+))?`)
)

func readPBVarint(b []byte, i int) (uint64, int, bool) {
	var x uint64
	var shift uint
	for k := 0; k < 10; k++ {
		if i >= len(b) {
			return 0, i, false
		}
		c := b[i]
		i++
		x |= uint64(c&0x7f) << shift
		if (c & 0x80) == 0 {
			return x, i, true
		}
		shift += 7
	}
	return 0, i, false
}

func parsePBStrict(b []byte) ([]pbField, bool) {
	var out []pbField
	i := 0
	for i < len(b) {
		tag, j, ok := readPBVarint(b, i)
		if !ok {
			return nil, false
		}
		i = j
		num := int(tag >> 3)
		wt := int(tag & 7)
		if num < 1 {
			return nil, false
		}
		switch wt {
		case 0:
			v, next, ok := readPBVarint(b, i)
			if !ok {
				return nil, false
			}
			out = append(out, pbField{num: num, wt: wt, uval: v})
			i = next
		case 2:
			n, next, ok := readPBVarint(b, i)
			if !ok || n > uint64(len(b)-next) {
				return nil, false
			}
			end := next + int(n)
			out = append(out, pbField{num: num, wt: wt, bytes: b[next:end]})
			i = end
		case 5:
			if i+4 > len(b) {
				return nil, false
			}
			i += 4
		case 1:
			if i+8 > len(b) {
				return nil, false
			}
			i += 8
		default:
			return nil, false
		}
	}
	return out, true
}

func findPB(fields []pbField, num, wt int) (pbField, bool) {
	for _, f := range fields {
		if f.num == num && f.wt == wt {
			return f, true
		}
	}
	return pbField{}, false
}

// DecodeSignatureHeader parses the unencrypted protobuf header of an Anthropic thinking signature.
func DecodeSignatureHeader(sig string) *SignatureHeader {
	if len(sig) < 16 || len(sig) > 64000 || !sigB64Re.MatchString(sig) {
		return nil
	}
	norm := strings.NewReplacer("-", "+", "_", "/").Replace(sig)
	if pad := len(norm) % 4; pad != 0 {
		norm += strings.Repeat("=", 4-pad)
	}
	buf, err := base64.StdEncoding.DecodeString(norm)
	if err != nil {
		return nil
	}
	top, ok := parsePBStrict(buf)
	if !ok {
		return nil
	}
	sealed, ok := findPB(top, 2, 2)
	if !ok || len(sealed.bytes) == 0 {
		return nil
	}
	body, ok := parsePBStrict(sealed.bytes)
	if !ok {
		return nil
	}
	hdrField, ok := findPB(body, 1, 2)
	if !ok || len(hdrField.bytes) == 0 {
		return nil
	}
	hdr, ok := parsePBStrict(hdrField.bytes)
	if !ok {
		return nil
	}
	if _, hasKind := findPB(hdr, 8, 2); !hasKind {
		return nil
	}
	var env *uint64
	if ef, ok := findPB(top, 1, 0); ok {
		v := ef.uval
		env = &v
	}
	nameField, hasName := findPB(hdr, 6, 2)
	model := ""
	if hasName && len(nameField.bytes) > 0 && len(nameField.bytes) <= 64 {
		s := string(nameField.bytes)
		if sigModelRe.MatchString(s) {
			model = s
		}
	}
	return &SignatureHeader{Envelope: env, Model: model, Compact: !hasName}
}

type behaviorCode struct {
	kind  string // accepted | named | generic | generic_v1 | masked | rejected_other | unavailable | refused | error
	model string
}

type behaviorRow struct {
	betweenTools string // accepted | generic | self
	forcedTool   string // accepted | generic_v1 | self
	temperature  string // accepted | self
}

var (
	// Claude 4.5 / 4.6 still accept temperature=0.5 on Anthropic 1P.
	olderClaudeBehavior = behaviorRow{betweenTools: "generic", forcedTool: "accepted", temperature: "accepted"}
	// Starting with Claude 4.7 (4.7, 4.8, 5, 5.1, 5.2, 5.5), Anthropic 1P
	// deprecated custom sampling parameters and returns HTTP 400
	// ("`temperature` is deprecated for this model.").
	deprecatedTempClaudeBehavior = behaviorRow{betweenTools: "generic", forcedTool: "accepted", temperature: "self"}
	claudeBehaviorTable          = map[string]behaviorRow{
		"anthropic/claude-fable-5.1":  {betweenTools: "generic", forcedTool: "generic_v1", temperature: "self"},
		"anthropic/claude-fable-5.2":  {betweenTools: "self", forcedTool: "self", temperature: "self"},
		"anthropic/claude-opus-5.6":   {betweenTools: "self", forcedTool: "self", temperature: "self"},
		"anthropic/claude-sonnet-5.6": {betweenTools: "self", forcedTool: "self", temperature: "self"},
		"anthropic/claude-opus-5.5":   {betweenTools: "self", forcedTool: "self", temperature: "self"},
		"anthropic/claude-sonnet-5.5": {betweenTools: "accepted", forcedTool: "self", temperature: "self"},
		"anthropic/claude-haiku-5.5":  {betweenTools: "self", forcedTool: "accepted", temperature: "self"},
		"anthropic/claude-fable-5":    deprecatedTempClaudeBehavior,
		"anthropic/claude-opus-5":     deprecatedTempClaudeBehavior,
		"anthropic/claude-sonnet-5":   deprecatedTempClaudeBehavior,
		"anthropic/claude-opus-4.8":   deprecatedTempClaudeBehavior,
		"anthropic/claude-opus-4.7":   deprecatedTempClaudeBehavior,
		"anthropic/claude-opus-4.6":   olderClaudeBehavior,
		"anthropic/claude-sonnet-4.6": olderClaudeBehavior,
		"anthropic/claude-opus-4.5":   olderClaudeBehavior,
		"anthropic/claude-haiku-4.5":  olderClaudeBehavior,
		"anthropic/claude-sonnet-4.5": olderClaudeBehavior,
	}

	claudeOutputCapModels = map[string][]string{
		"64000": {
			"anthropic/claude-haiku-4.5", "anthropic/claude-sonnet-4.5", "anthropic/claude-opus-4.5",
			"anthropic/claude-haiku-5.5",
		},
		"128000": {
			"anthropic/claude-opus-4.6", "anthropic/claude-sonnet-4.6",
			"anthropic/claude-opus-4.7", "anthropic/claude-opus-4.8",
			"anthropic/claude-opus-5", "anthropic/claude-sonnet-5",
			"anthropic/claude-fable-5", "anthropic/claude-fable-5.1", "anthropic/claude-fable-5.2",
			"anthropic/claude-opus-5.5", "anthropic/claude-sonnet-5.5",
			"anthropic/claude-opus-5.6", "anthropic/claude-sonnet-5.6",
		},
		"accepted": {
			"anthropic/claude-opus-5", "anthropic/claude-sonnet-5",
			"anthropic/claude-fable-5", "anthropic/claude-fable-5.1", "anthropic/claude-fable-5.2",
			"anthropic/claude-opus-5.5", "anthropic/claude-sonnet-5.5", "anthropic/claude-haiku-5.5",
			"anthropic/claude-opus-5.6", "anthropic/claude-sonnet-5.6",
		},
	}
)

func classifyClaudeBehavior(res RawResponse, err error) behaviorCode {
	if err != nil {
		return behaviorCode{kind: "error"}
	}
	if isPolicyRefusal(res) {
		return behaviorCode{kind: "refused"}
	}
	if res.Status >= 200 && res.Status < 300 {
		return behaviorCode{kind: "accepted"}
	}
	if res.Status == 404 {
		return behaviorCode{kind: "unavailable"}
	}
	if res.Status == 400 || res.Status == 422 {
		for _, txt := range errorTexts(res.Body, res.Err) {
			if m := claudeNamedRe.FindStringSubmatch(txt); len(m) >= 2 {
				if canon := HeaderModelToCanonical(m[1]); canon != "" {
					return behaviorCode{kind: "named", model: canon}
				}
			}
			if m := claudeNamedOnRe.FindStringSubmatch(txt); len(m) >= 2 {
				if canon := HeaderModelToCanonical(m[1]); canon != "" {
					return behaviorCode{kind: "named", model: canon}
				}
			}
			if claudeGenV1Re.MatchString(txt) {
				return behaviorCode{kind: "generic_v1"}
			}
			if claudeGenRe.MatchString(txt) {
				return behaviorCode{kind: "generic"}
			}
			if claudeMaskedRe.MatchString(txt) {
				return behaviorCode{kind: "masked"}
			}
		}
		return behaviorCode{kind: "rejected_other"}
	}
	return behaviorCode{kind: "error"}
}

func claudeBehaviorCompatible(model, probe string, code behaviorCode) bool {
	if code.kind == "named" {
		return code.model == model
	}
	row, ok := claudeBehaviorTable[model]
	if !ok {
		return true
	}
	var exp string
	switch probe {
	case "between_tools":
		exp = row.betweenTools
	case "forced_tool":
		exp = row.forcedTool
	case "temperature":
		exp = row.temperature
	default:
		return true
	}
	switch code.kind {
	case "accepted":
		// Compatibility proxies and Bedrock/Vertex adapters frequently strip
		// deprecated temperature or unsupported thinking.type="between_tools"
		// (returning HTTP 200), so accepting either probe cannot eliminate
		// models that reject it on 1P. Treating between_tools=accepted as
		// selective uniquely pinned anthropic/claude-sonnet-5.5 (the sole row
		// with betweenTools="accepted") whenever a proxy stripped thinking and
		// returned an unnamed 400 on forced_tool. Only explicit 400 rejections
		// narrow the matrix.
		if probe == "temperature" || probe == "between_tools" {
			return true
		}
		return exp == "accepted"
	case "generic", "generic_v1", "masked", "rejected_other":
		return exp != "accepted"
	default:
		return true
	}
}

func runClaude(ctx context.Context, client Client, model string, opts Options) Verdict {
	claim := CanonicalClaudeID(model)
	v := Verdict{
		Family: "claude",
		Status: "no_info",
		Note:   defaultIdentityNote,
	}

	// 1. Passive thinking signature header decode (0 extra requests).
	sigModelsSet := map[string]bool{}
	compactCount := 0
	sigChecked := 0
	for _, s := range opts.ThinkingSigs {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if sigChecked >= 20 {
			break
		}
		sigChecked++
		hdr := DecodeSignatureHeader(s)
		if hdr == nil {
			continue
		}
		if hdr.Compact {
			compactCount++
		}
		if c := HeaderModelToCanonical(hdr.Model); c != "" {
			sigModelsSet[c] = true
		}
	}
	for m := range sigModelsSet {
		v.SigModels = append(v.SigModels, m)
	}
	sort.Strings(v.SigModels)
	v.SigCompactCount = compactCount

	sigCheck := Check{Name: "sig_header", Title: "思考签名明文头", Soft: true}
	switch {
	case sigChecked == 0:
		sigCheck.Skipped = true
		sigCheck.Detail = "未采集到思维链签名，跳过签名头解析"
	case len(v.SigModels) > 0:
		match := claim != "" && len(v.SigModels) == 1 && v.SigModels[0] == claim
		sigCheck.Pass = match || claim == ""
		sigCheck.Detail = fmt.Sprintf("签名明文头标示型号：%s（解析 %d 条）", strings.Join(v.SigModels, ", "), sigChecked)
	case compactCount > 0:
		sigCheck.Pass = true
		sigCheck.Detail = fmt.Sprintf("检测到 %d 条紧凑型签名头（v4/5.1+ 新代际格式，无明文型号字段）", compactCount)
	default:
		sigCheck.Skipped = true
		sigCheck.Detail = fmt.Sprintf("已检查 %d 条签名，未解析出标准明文头", sigChecked)
	}
	v.Checks = append(v.Checks, sigCheck)

	// Active probes require Anthropic Messages endpoint.
	if strings.EqualFold(opts.Protocol, "chat") && !opts.HasAnthropicPath {
		v.Checks = append(v.Checks,
			Check{Name: "api_behavior", Title: "参数校验行为指纹", Skipped: true, Detail: "当前仅走 OpenAI 兼容端点，跳过 Anthropic Messages 行为探测"},
			Check{Name: "output_cap", Title: "输出上限探针", Skipped: true, Detail: "当前仅走 OpenAI 兼容端点，跳过 Anthropic 输出上限探测"},
		)
		finalizeClaudeVerdict(&v, claim, nil, "", "", false, false, 0, "", nil)
		return v
	}

	stageCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	perCall := stageTimeout(opts.TimeoutSeconds, 12)

	okMsgs := []map[string]any{{"role": "user", "content": "Reply with the single word OK."}}
	probeCities := []string{"Tokyo", "Berlin", "Toronto", "Singapore", "Zurich", "Seoul", "Melbourne", "Amsterdam", "Osaka", "Austin"}
	city := probeCities[polygen.RandomCapMaxTokens(0, len(probeCities)-1)]
	toolName, toolDesc, toolArgKey, toolArgDesc := polygen.BusinessTool()
	bizTool := map[string]any{
		"name":        toolName,
		"description": toolDesc,
		"input_schema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"city":     map[string]any{"type": "string", "description": "Target city name."},
				toolArgKey: map[string]any{"type": "string", "description": toolArgDesc},
			},
			"required": []string{"city"},
		},
	}
	probeBody := func(probe string) map[string]any {
		switch probe {
		case "between_tools":
			return map[string]any{"model": model, "max_tokens": 16, "messages": okMsgs, "thinking": map[string]any{"type": "between_tools"}}
		case "forced_tool":
			return map[string]any{
				"model": model, "max_tokens": 16,
				"messages":    []map[string]any{{"role": "user", "content": fmt.Sprintf("Use %s to check the latest record for %s.", toolName, city)}},
				"tools":       []map[string]any{bizTool},
				"tool_choice": map[string]any{"type": "any"},
			}
		case "temperature":
			return map[string]any{"model": model, "max_tokens": 16, "messages": okMsgs, "temperature": 0.5}
		default:
			return nil
		}
	}

	obs := map[string]behaviorCode{}
	refused := false
	dead := false
	for idx, probe := range []string{"between_tools", "forced_tool"} {
		if stageCtx.Err() != nil {
			break
		}
		res, err := client.PostMessagesRaw(stageCtx, probeBody(probe), "", perCall)
		code := classifyClaudeBehavior(res, err)
		obs[probe] = code
		if code.kind == "refused" {
			refused = true
			break
		}
		if idx == 0 && (code.kind == "error" || code.kind == "unavailable") {
			dead = true
			break
		}
	}

	// Stage 2: run temperature probe only if Stage 1 neither decided nor accepted both.
	named1, decided1, strength1, conflict1, sanitized1, cands1, _ := decideClaudeBehavior(obs)
	bothAccepted := obs["between_tools"].kind == "accepted" && obs["forced_tool"].kind == "accepted"
	if !refused && !dead && decided1 == "" && !conflict1 && !bothAccepted && stageCtx.Err() == nil {
		res, err := client.PostMessagesRaw(stageCtx, probeBody("temperature"), "", perCall)
		code := classifyClaudeBehavior(res, err)
		obs["temperature"] = code
		if code.kind == "refused" {
			refused = true
		}
	}
	namedModel, decided, strength, conflict, sanitized, cands, conflictModels := decideClaudeBehavior(obs)
	_ = named1
	_ = strength1
	_ = sanitized1
	_ = cands1

	behCheck := Check{Name: "api_behavior", Title: "参数校验行为指纹"}
	switch {
	case refused || dead:
		behCheck.Skipped = true
		behCheck.Detail = "上游拒绝或端点不可用，行为指纹标不定"
	case conflict:
		behCheck.Pass = false
		behCheck.Detail = fmt.Sprintf("不同参数报错吐出冲突型号（%s），疑似双模混路由/分流", strings.Join(conflictModels, ", "))
	case sanitized:
		behCheck.Skipped = true
		behCheck.Detail = "中转静默剥离不支持参数（均返回 200），无法从参数校验判定"
	case decided != "":
		behCheck.Pass = claim == "" || decided == claim
		if strength == "named" {
			behCheck.Detail = fmt.Sprintf("上游 400 报错直接指明实际型号：%s", decided)
		} else {
			behCheck.Detail = fmt.Sprintf("参数接受/拒绝矩阵唯一命中：%s", decided)
		}
	case len(cands) > 0:
		inCands := claim == "" || sliceContains(cands, claim)
		behCheck.Pass = inCands
		behCheck.Detail = fmt.Sprintf("兼容候选集合（%d 个）：%s", len(cands), strings.Join(cands, ", "))
	default:
		behCheck.Skipped = true
		behCheck.Detail = "报错文案被屏蔽或信息不足，标不定"
	}
	v.Checks = append(v.Checks, behCheck)

	// 3. Output-cap probe (1 tiny oversized max_tokens call) unless refused/dead.
	capCheck := Check{Name: "output_cap", Title: "输出上限探针"}
	capVal := 0
	capNamed := ""
	var capCands []string
	if refused || dead || stageCtx.Err() != nil {
		capCheck.Skipped = true
		capCheck.Detail = "受上游拒绝或预算限制，跳过输出上限探针"
	} else {
		capProbeMaxTok := polygen.RandomCapMaxTokens(2000000, 18000000)
		capRes, capErr := client.PostMessagesRaw(stageCtx, map[string]any{
			"model":      model,
			"max_tokens": capProbeMaxTok,
			"messages":   okMsgs,
		}, "", perCall)
		capCheck.Status = capRes.Status
		if capErr != nil || isPolicyRefusal(capRes) || capRes.Status == 404 {
			capCheck.Skipped = true
			capCheck.Detail = "输出上限探针未获有效响应，标不定"
		} else if capRes.Status >= 200 && capRes.Status < 300 {
			if sanitized {
				capCheck.Skipped = true
				capCheck.Detail = "大额 max_tokens 返回 HTTP 200 静默截断（代理已清洗探针参数，标不定）"
			} else if claim == "" || sliceContains(claudeOutputCapModels["accepted"], claim) {
				capCands = claudeOutputCapModels["accepted"]
				capCheck.Pass = true
				capCheck.Detail = "大额 max_tokens 静默截断放行（5.x 代际特征）"
			} else {
				capCheck.Soft = true
				capCheck.Pass = false
				capCheck.Detail = "大额 max_tokens 返回 HTTP 200 静默截断（常见于网关自动限幅，不单独判矛盾）"
			}
		} else if capRes.Status == 400 || capRes.Status == 422 {
			matched := false
			for _, txt := range errorTexts(capRes.Body, capRes.Err) {
				if m := claudeCapRe.FindStringSubmatch(txt); len(m) >= 2 {
					if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
						capVal = n
					}
					if len(m) >= 3 && m[2] != "" {
						capNamed = HeaderModelToCanonical(m[2])
					}
					matched = true
					break
				}
			}
			if matched {
				if capNamed != "" {
					capCands = []string{capNamed}
					capCheck.Pass = claim == "" || capNamed == claim
					capCheck.Detail = fmt.Sprintf("400 报错暴露输出上限 %d 且直指型号 %s", capVal, capNamed)
				} else if list, ok := claudeOutputCapModels[strconv.Itoa(capVal)]; ok {
					capCands = list
					capCheck.Pass = claim == "" || sliceContains(list, claim)
					capCheck.Detail = fmt.Sprintf("400 报错暴露输出上限 %d（对应 %s）", capVal, strings.Join(list, ", "))
				} else {
					capCheck.Skipped = true
					capCheck.Detail = fmt.Sprintf("返回未知输出上限 %d，作参考", capVal)
				}
			} else {
				capCheck.Skipped = true
				capCheck.Detail = "400 报错未携带明确 max_tokens 上限数字，标不定"
			}
		} else {
			capCheck.Skipped = true
			capCheck.Detail = fmt.Sprintf("HTTP %d，标不定", capRes.Status)
		}
	}
	v.Checks = append(v.Checks, capCheck)

	finalizeClaudeVerdict(&v, claim, capCands, namedModel, decided, conflict, sanitized, capVal, capNamed, conflictModels)
	return v
}

func decideClaudeBehavior(obs map[string]behaviorCode) (namedModel, decided, strength string, conflict, sanitized bool, candidates, conflictModels []string) {
	namedSet := map[string]bool{}
	informative := 0
	anyRejected := false
	anyAccepted := false
	for _, c := range obs {
		switch c.kind {
		case "named":
			namedSet[c.model] = true
			informative++
		case "accepted":
			anyAccepted = true
			informative++
		case "generic", "generic_v1", "masked", "rejected_other":
			anyRejected = true
			informative++
		}
	}
	if len(namedSet) > 1 {
		for m := range namedSet {
			conflictModels = append(conflictModels, m)
		}
		sort.Strings(conflictModels)
		return "", "", "", true, false, nil, conflictModels
	}
	if len(namedSet) == 1 {
		for m := range namedSet {
			return m, m, "named", false, false, []string{m}, nil
		}
	}
	if !anyRejected {
		return "", "", "", false, anyAccepted, nil, nil
	}
	for model := range claudeBehaviorTable {
		ok := true
		for p, c := range obs {
			if !claudeBehaviorCompatible(model, p, c) {
				ok = false
				break
			}
		}
		if ok {
			candidates = append(candidates, model)
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 1 && informative >= 2 {
		return "", candidates[0], "pattern", false, false, candidates, nil
	}
	return "", "", "", false, false, candidates, nil
}

func finalizeClaudeVerdict(v *Verdict, claim string, capCands []string, behNamed, behDecided string, conflict, sanitized bool, capVal int, capNamed string, conflictModels []string) {
	v.Sanitized = sanitized
	v.OutputCap = capVal

	// Collect all explicitly named canonical models (behavior 400 + conflict models + output_cap 400 + signature headers).
	namedSet := map[string]bool{}
	if behNamed != "" {
		namedSet[behNamed] = true
	}
	for _, m := range conflictModels {
		if m != "" {
			namedSet[m] = true
		}
	}
	if capNamed != "" {
		namedSet[capNamed] = true
	}
	for _, m := range v.SigModels {
		if m != "" {
			namedSet[m] = true
		}
	}

	if len(namedSet) >= 2 {
		split := make([]string, 0, len(namedSet))
		for m := range namedSet {
			split = append(split, m)
		}
		sort.Strings(split)
		v.SplitModels = split
		v.Status = "split"
		v.Strength = "named"
		v.Candidates = split
		if claim != "" {
			v.Reason = fmt.Sprintf("同次检测不同物理信号暴露多个冲突型号（%s），与单一声称型号 %s 矛盾，疑似后端双模混路由或分流。", strings.Join(split, " / "), claim)
		} else {
			v.Reason = fmt.Sprintf("同次检测不同物理信号暴露多个冲突型号（%s），疑似后端双模混路由或分流。", strings.Join(split, " / "))
		}
		return
	}

	if len(namedSet) == 1 {
		for m := range namedSet {
			v.NamedModel = m
		}
		v.Strength = "named"
		v.Candidates = []string{v.NamedModel}
		if claim != "" && v.NamedModel != claim {
			v.Status = "named_other"
			v.Reason = fmt.Sprintf("上游物理信号（400 报错或签名明文头）直指实际服务型号为 %s，与声称的 %s 不符。", v.NamedModel, claim)
			return
		}
		v.Status = "consistent"
		v.Reason = fmt.Sprintf("上游物理信号（400 报错/签名头）确认型号为 %s，与声称一致。", v.NamedModel)
		return
	}

	// Check pattern / output-cap contradiction against claimed model.
	if behDecided != "" && !conflict && claim != "" && behDecided != claim {
		v.Status = "contradiction"
		v.Strength = "pattern"
		v.Candidates = []string{behDecided}
		v.Reason = fmt.Sprintf("Anthropic 参数校验行为矩阵唯一指向 %s，与声称型号 %s 矛盾。", behDecided, claim)
		return
	}
	if capVal > 0 && len(capCands) > 0 && claim != "" && isKnownClaudeCapClaim(claim) && !sliceContains(capCands, claim) {
		v.Status = "contradiction"
		v.Strength = "cap"
		v.Candidates = append([]string(nil), capCands...)
		v.Reason = fmt.Sprintf("输出上限物理行为（cap=%d）与声称型号 %s 不符，兼容代际仅限 %s。", capVal, claim, strings.Join(capCands, ", "))
		return
	}
	if sanitized {
		v.Status = "sanitized"
		v.Reason = "中转静默剥离了探针参数（均返回 HTTP 200），未发现与声称型号的明确矛盾。"
		return
	}
	if (behDecided != "" && behDecided == claim) || (len(capCands) > 0 && sliceContains(capCands, claim)) || v.SigCompactCount > 0 {
		v.Status = "consistent"
		v.Strength = "pattern"
		v.Reason = "可观测的 Claude API 物理身份信号与声称型号兼容，未发现矛盾。"
		return
	}
	v.Status = "no_info"
	v.Reason = "上游屏蔽了报错细节或端点不支持 Messages 协议，未采集到可区分型号的物理信号。"
}

func isKnownClaudeCapClaim(claim string) bool {
	for _, list := range claudeOutputCapModels {
		if sliceContains(list, claim) {
			return true
		}
	}
	return false
}

func sliceContains(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
