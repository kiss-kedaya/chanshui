package api

import (
	"encoding/json"
	"fmt"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/identity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"log"
	"math"
	mathrand "math/rand"
	"net/http"
	"strings"
	"time"
)

const publicRate = time.Minute

var publicSectionOrder = []string{"fingerprint", "injection", "cache", "tools", "web", "tokenizer", "identity_signals", "knowledge", "token_inflation", "thinking", "deepseek_official", "kimi_kvv", "gpt_official", "iq", "vision", "pelican"}

func (s *Server) takePublicSlot(host string) (bool, int) {
	now := time.Now()
	s.publicMu.Lock()
	defer s.publicMu.Unlock()
	if s.publicHits == nil {
		s.publicHits = map[string]time.Time{}
	}
	for key, at := range s.publicHits {
		if now.Sub(at) >= publicRate {
			delete(s.publicHits, key)
		}
	}
	if at, ok := s.publicHits[host]; ok {
		wait := publicRate - now.Sub(at)
		secs := int(math.Ceil(wait.Seconds()))
		if secs < 1 {
			secs = 1
		}
		return false, secs
	}
	if len(s.publicHits) >= 8192 {
		return false, 60
	}
	s.publicHits[host] = now
	return true, 0
}

func (s *Server) releasePublicSlot(host string) {
	s.publicMu.Lock()
	delete(s.publicHits, host)
	s.publicMu.Unlock()
}

func parsePublicSections(raw json.RawMessage, model string) (map[string]bool, []map[string]string, error) {
	allowed := map[string]bool{}
	for _, id := range publicSectionOrder {
		allowed[id] = true
	}
	all := len(strings.TrimSpace(string(raw))) == 0 || string(raw) == "null"
	var list []string
	if !all {
		var text string
		if json.Unmarshal(raw, &text) == nil {
			if text == "" || text == "all" {
				all = true
			} else {
				return nil, nil, fmt.Errorf("sections 只能是 all 或板块数组")
			}
		} else if json.Unmarshal(raw, &list) != nil {
			return nil, nil, fmt.Errorf("sections 只能是 all 或板块数组")
		} else if len(list) == 1 && list[0] == "all" {
			all = true
		}
	}
	var skipped []map[string]string
	if all {
		for _, id := range publicSectionOrder {
			if id == "pelican" {
				// Opt-in only: do not force slow SVG drawing in default "all" audits.
				continue
			}
			list = append(list, id)
		}
	}
	if len(list) == 0 {
		return nil, nil, fmt.Errorf("至少选择一个检测板块")
	}
	selected := map[string]bool{}
	sawOther := false
	for _, id := range list {
		if !allowed[id] {
			return nil, nil, fmt.Errorf("未知检测板块: %s", id)
		}
		if id != "thinking" && id != "deepseek_official" && id != "kimi_kvv" && id != "gpt_official" && id != "identity_signals" {
			sawOther = true
		}
		if id == "thinking" && !gateway.IsClaude(model) {
			continue
		}
		if id == "deepseek_official" && !gateway.IsDeepSeek(model) {
			continue
		}
		if id == "kimi_kvv" && !gateway.IsKimi(model) {
			continue
		}
		if id == "gpt_official" && !gateway.IsGPTCacheModel(model) {
			continue
		}
		if id == "identity_signals" && identity.IsSupportedModel(model) == "" {
			continue
		}
		selected[id] = true
	}
	if !gateway.IsClaude(model) && containsSection(list, "thinking") {
		if !sawOther && len(selected) == 0 {
			return nil, nil, fmt.Errorf("思维链回传只适用于 claude- 前缀模型")
		}
		skipped = append(skipped, map[string]string{"id": "thinking", "reason": "思维链回传只适用于 claude- 前缀模型，已跳过"})
	}
	if !gateway.IsDeepSeek(model) && containsSection(list, "deepseek_official") {
		if !sawOther && len(selected) == 0 {
			return nil, nil, fmt.Errorf("DeepSeek 原厂鉴定只适用于 deepseek- 前缀模型")
		}
		skipped = append(skipped, map[string]string{"id": "deepseek_official", "reason": "DeepSeek 原厂鉴定只适用于 deepseek- 前缀模型，已跳过"})
	}
	if !gateway.IsKimi(model) && containsSection(list, "kimi_kvv") {
		if !sawOther && len(selected) == 0 {
			return nil, nil, fmt.Errorf("Kimi KVV 校验只适用于 kimi- / moonshot- 前缀模型")
		}
		skipped = append(skipped, map[string]string{"id": "kimi_kvv", "reason": "Kimi KVV 校验只适用于 kimi- / moonshot- 前缀模型，已跳过"})
	}
	if !gateway.IsGPTCacheModel(model) && containsSection(list, "gpt_official") {
		if !sawOther && len(selected) == 0 {
			return nil, nil, fmt.Errorf("GPT 官方协议校验只适用于 gpt- / o1 / o3 / o4 / codex- 模型")
		}
		skipped = append(skipped, map[string]string{"id": "gpt_official", "reason": "GPT 官方协议校验只适用于 gpt- / o1 / o3 / o4 / codex- 模型，已跳过"})
	}
	if identity.IsSupportedModel(model) == "" && containsSection(list, "identity_signals") {
		if !sawOther && len(selected) == 0 {
			return nil, nil, fmt.Errorf("API 物理身份探测仅适用于 claude- / gpt-5+ / gemini-3+ 模型")
		}
		skipped = append(skipped, map[string]string{"id": "identity_signals", "reason": "API 物理身份探测仅适用于 claude- / gpt-5+ / gemini-3+ 模型，已跳过"})
	}
	if len(selected) == 0 {
		return nil, nil, fmt.Errorf("至少选择一个检测板块")
	}
	return selected, skipped, nil
}

func containsSection(list []string, id string) bool {
	for _, item := range list {
		if item == id {
			return true
		}
	}
	return false
}

func orderedSections(selected map[string]bool) []string {
	out := make([]string, 0, len(selected))
	for _, id := range publicSectionOrder {
		if selected[id] {
			out = append(out, id)
		}
	}
	return out
}

type publicAuditRequest struct {
	BaseURL      string          `json:"base_url"`
	APIKey       string          `json:"api_key"`
	Model        string          `json:"model"`
	Protocol     string          `json:"protocol,omitempty"`
	Timeout      int             `json:"timeout,omitempty"`
	Sections     json.RawMessage `json:"sections,omitempty"`
	Preset       string          `json:"preset,omitempty"`
	ClaudeDeep   bool            `json:"claude_deep,omitempty"`
	ForceCache   bool            `json:"force_cache,omitempty"`
	Pelican      bool            `json:"pelican,omitempty"`
	Conversation bool            `json:"conversation,omitempty"`
	IQVisionOnly bool            `json:"iq_vision_only,omitempty"`
}

func (s *Server) publicIndex(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.AuditStats(r.Context())
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("public index stats failed: %v", err)
		}
		reply(w, 503, map[string]string{"error": "公益次数暂时读不到"})
		return
	}
	reply(w, 200, map[string]any{
		"name":          "chanshui",
		"version":       "v1",
		"public_audits": stats.TotalAPI,
		"today_audits":  stats.Today,
		"total_audits":  stats.Total,
		"rate_limit":    map[string]any{"limit": 1, "window_seconds": 60, "scope": "client_ip", "counts": "POST /api/v1/audits"},
		"sections":      publicSectionOrder,
		"presets":       []string{"fast", "standard", "deep"},
		"docs":          "/docs",
		"openapi":       "/api/v1/openapi.json",
		"history":       false,
		"retention":     "30d",
	})
}

func (s *Server) publicOpenAPI(w http.ResponseWriter, r *http.Request) {
	reply(w, 200, publicOpenAPI())
}

func (s *Server) publicCreate(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		w.Header().Set("Retry-After", "5")
		reply(w, 503, map[string]string{"error": "服务正在平滑切换，当前不接收新检测"})
		return
	}
	var body publicAuditRequest
	if !s.readJSON(w, r, &body, false, true) {
		return
	}
	q := Request{
		Protocol:     body.Protocol,
		BaseURL:      body.BaseURL,
		Key:          body.APIKey,
		Model:        body.Model,
		Timeout:      body.Timeout,
		Preset:       body.Preset,
		ClaudeDeep:   body.ClaudeDeep,
		ForceCache:   body.ForceCache,
		Pelican:      body.Pelican,
		Conversation: body.Conversation,
		IQVisionOnly: body.IQVisionOnly,
	}
	if err := s.validate(&q, true); err != nil {
		reply(w, 400, map[string]string{"error": err.Error()})
		return
	}
	sectionsRaw := body.Sections
	sectionsOmitted := len(strings.TrimSpace(string(sectionsRaw))) == 0 || string(sectionsRaw) == "null"
	if q.IQVisionOnly {
		q.Cache = false
		q.Conversation = false
		q.ClaudeDeep = false
		q.ForceCache = false
		if sectionsOmitted {
			sectionsRaw = json.RawMessage(`["iq","vision"]`)
		}
	} else if q.Preset != "" && sectionsOmitted {
		switch q.Preset {
		case "fast":
			q.Cache = false
			q.Conversation = false
			q.ClaudeDeep = false
			q.ForceCache = false
			sectionsRaw = json.RawMessage(`["fingerprint","injection","tools","tokenizer","identity_signals","thinking","deepseek_official","kimi_kvv","gpt_official"]`)
		case "standard":
			sectionsRaw = json.RawMessage(`["fingerprint","injection","tools","web","tokenizer","identity_signals","knowledge","token_inflation","thinking","deepseek_official","kimi_kvv","gpt_official","iq","vision"]`)
		case "deep":
			q.Cache = true
			q.Conversation = true
			if gateway.IsClaude(q.Model) {
				q.ClaudeDeep = true
				q.ForceCache = true
			}
			sectionsRaw = json.RawMessage(`"all"`)
		}
	}
	selected, skipped, err := parsePublicSections(sectionsRaw, q.Model)
	if err != nil {
		reply(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if q.Conversation && !selected["iq"] {
		q.Conversation = false
	}
	if selected["cache"] {
		q.Cache = true
	}
	if q.Pelican && !q.IQVisionOnly {
		selected["pelican"] = true
	}
	host := clientIP(r)
	ok, wait := s.takePublicSlot(host)
	if !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", wait))
		reply(w, 429, map[string]any{"error": "公共检测每分钟 1 次", "retry_after": wait})
		return
	}
	fail := func(status int, msg, retry string) {
		s.releasePublicSlot(host)
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		reply(w, status, map[string]string{"error": msg})
	}
	id, err := history.NewReportID()
	if err != nil {
		fail(500, "任务创建失败", "")
		return
	}
	now := time.Now()
	t := &Task{
		ID: id, ReportID: id, Status: "queued", Source: "api",
		BaseURL: q.BaseURL, Model: q.Model,
		CreatedAt: now.UTC().Format(time.RFC3339),
		ExpiresAt: now.Add(history.JobTTL).Unix(),
		answers:   map[string]QuestionResult{},
	}
	t.Verdict.Protocol = q.Protocol
	t.Verdict.ScoringVersion = currentScoringVersion
	t.Verdict.Sections = orderedSections(selected)
	names := map[string]string{
		"fingerprint": "模型指纹归因", "injection": "注入大小", "cache": "缓存读写验证",
		"tools": "工具调用检测", "web": "联网检测", "tokenizer": "分词器探测", "identity_signals": "API 物理身份",
		"knowledge": "知识截止日期", "token_inflation": "Token 膨胀检测",
		"thinking": "思维链回传", "deepseek_official": "DeepSeek 原厂鉴定", "kimi_kvv": "Kimi KVV 校验", "gpt_official": "GPT 官方协议",
		"vision": "识图能力", "pelican": "鹈鹕骑车画图",
	}
	for _, section := range orderedSections(selected) {
		if section == "iq" {
			continue
		}
		if section == "cache" && q.Conversation {
			continue
		}
		t.Probes = append(t.Probes, Probe{ID: section, Name: names[section], Status: "queued"})
	}
	if q.ClaudeDeep && gateway.IsClaude(q.Model) {
		selected["claude_deep"] = true
		t.Probes = append(t.Probes, Probe{ID: "claude_deep", Name: "Claude 深度体检", Status: "queued"})
	}
	if q.ForceCache && gateway.IsClaude(q.Model) {
		selected["cache_force"] = true
		t.Probes = append(t.Probes, Probe{ID: "cache_force", Name: "强制缓存检测", Status: "queued"})
	}
	rng := mathrand.New(mathrand.NewSource(now.UnixNano()))
	if selected["iq"] {
		t.questions = append(t.questions, iq.GenerateBattery(rng)...)
		for _, item := range t.questions {
			t.Probes = append(t.Probes, Probe{ID: item.ID, Name: item.Title, Status: "queued"})
			// 题库按题号报告结果，但选择器只有 iq 这个板块；不展开的话
			// run() 会按题号过滤，公共接口的推理题一道都不会执行。
			selected[item.ID] = true
		}
	}
	if selected["vision"] {
		t.questions = append(t.questions, iq.GenChart(rng))
	}
	ctx, cancel := s.executionContext(q, t.ExpiresAt)
	t.cancel = cancel
	s.mu.Lock()
	if s.draining.Load() {
		s.mu.Unlock()
		cancel()
		fail(503, "服务正在平滑切换，当前不接收新检测", "5")
		return
	}
	if len(s.queue) >= cap(s.queue) {
		s.mu.Unlock()
		cancel()
		fail(429, "检测队列已满，请稍后再提交", "5")
		return
	}
	if !s.takeActiveJobLocked(host) {
		s.mu.Unlock()
		cancel()
		fail(429, "当前 IP 同时进行的检测已达上限，请等待完成后再试", "5")
		return
	}
	progress, _ := json.Marshal(t.Probes)
	raw, _ := json.Marshal(t.Verdict)
	questions, _ := json.Marshal(t.questions)
	historyID, err := s.store.CreateJob(r.Context(), history.Record{
		ReportID: id, Source: "api", CreatedAt: t.CreatedAt, BaseURL: t.BaseURL, Model: t.Model,
		Verdict: raw, Questions: questions,
	}, progress, "", "")
	if err != nil {
		if n := s.activeByIP[host]; n <= 1 {
			delete(s.activeByIP, host)
		} else {
			s.activeByIP[host] = n - 1
		}
		s.mu.Unlock()
		cancel()
		if r.Context().Err() == nil {
			log.Printf("create public audit job failed: %v", err)
		}
		fail(503, "公益次数暂时记不上，请稍后重试", "5")
		return
	}
	t.HistoryID = historyID
	s.tasks[id] = t
	t.mu.Lock()
	status, expires := t.Status, t.ExpiresAt
	t.mu.Unlock()
	s.queue <- queuedJob{t, q, selected, ctx, host}
	s.mu.Unlock()
	reply(w, 202, map[string]any{
		"id": id, "report_id": id, "status": status, "sections": orderedSections(selected), "skipped": skipped,
		"poll_url": "/api/v1/audits/" + id, "report_url": "/history?id=" + id, "expires_at": expires,
	})
}

func (s *Server) publicGet(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !history.ValidReportID(id) {
		reply(w, 404, map[string]string{"error": "检测不存在或已过期（有效期30天）"})
		return
	}
	t := s.find(id)
	if t == nil && s.store != nil {
		if rec, err := s.store.GetByReportID(id); err == nil && rec.Source == "api" {
			t = s.fromRecord(rec)
		}
	}
	if t == nil || t.Source != "api" {
		reply(w, 404, map[string]string{"error": "检测不存在或已过期（有效期30天）"})
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshUsageLocked()
	if t.ExpiresAt <= time.Now().Unix() {
		reply(w, 410, map[string]string{"error": "检测已超过30天有效期"})
		return
	}
	rawVerdict, _ := json.Marshal(t.Verdict)
	trimmedVerdict := trimVisionImage(scrubReferenceSource(rawVerdict), t.ID)
	safeModel := sanitizePublicModel(t.Model)
	payload := map[string]any{
		"id": t.ID, "report_id": t.ID, "report_url": "/history?id=" + t.ID,
		"status": t.Status, "model": safeModel,
		"created_at": t.CreatedAt, "expires_at": t.ExpiresAt,
		"probes": t.Probes, "verdict": trimmedVerdict,
	}
	if cert := s.buildCertMeta(t.ID, t.CreatedAt, safeModel, t.Status, t.ExpiresAt, rawVerdict); cert != nil {
		payload["cert"] = cert
	}
	reply(w, 200, payload)
}

func publicOpenAPI() map[string]any {
	sectionEnum := []any{"fingerprint", "injection", "cache", "tools", "web", "knowledge", "token_inflation", "thinking", "deepseek_official", "kimi_kvv", "gpt_official", "iq", "vision", "pelican"}
	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "掺水？公共检测 API",
			"version":     "v1",
			"description": "给 Agent 和接入方调用。POST /api/v1/audits 每个客户端 IP 每 60 秒 1 次。轮询不计数。结果持久化保存 30 天（重启不丢），可通过 report_url 在浏览器打开或验签，不进入全站公共历史流。支持 preset（fast / standard / deep）以及 claude_deep / force_cache / pelican / conversation / iq_vision_only 开关。省略 sections 且未设 preset 时跑全部默认板块（pelican 鹈鹕画图默认关闭，需显式传 pelican:true 或在 sections 中包含 \"pelican\"）。非 claude- 模型跳过 thinking；非 deepseek- 模型跳过 deepseek_official；非 kimi-/moonshot- 模型跳过 kimi_kvv；非 gpt-/o1/o3/o4/codex- 模型跳过 gpt_official。常规检测（total.mode=channel）总分按渠道真实度板块重算到 100（Claude 5+ 与 GPT 6+ 旗舰模型将 20 根 K 线识图能力 0–100 全额按权重 15 计入主分，其余模型主分仅计识图连通、不含推理分），推理与识图精读单独返回在 verdict.capability；仅选推理/识图时（total.mode=ability）按能力分合成到 100。知识截止日期、Token 膨胀检测与鹈鹕画图不进总分。",
		},
		"servers": []any{map[string]any{"url": "/"}},
		"paths": map[string]any{
			"/api/v1": map[string]any{
				"get": map[string]any{
					"operationId": "getPublicMeta",
					"summary":     "Rate limit, sections, and donated audit count",
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Service metadata",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"name":          map[string]any{"type": "string"},
											"version":       map[string]any{"type": "string"},
											"public_audits": map[string]any{"type": "integer"},
											"today_audits":  map[string]any{"type": "integer"},
											"total_audits":  map[string]any{"type": "integer"},
											"rate_limit":    map[string]any{"type": "object"},
											"sections":      map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": sectionEnum}},
											"docs":          map[string]any{"type": "string"},
											"openapi":       map[string]any{"type": "string"},
											"history":       map[string]any{"type": "boolean"},
											"retention":     map[string]any{"type": "string"},
										},
									},
								},
							},
						},
					},
				},
			},
			"/api/v1/openapi.json": map[string]any{
				"get": map[string]any{
					"operationId": "getOpenAPI",
					"summary":     "This document",
					"responses":   map[string]any{"200": map[string]any{"description": "OpenAPI 3.1"}},
				},
			},
			"/api/v1/audits": map[string]any{
				"post": map[string]any{
					"operationId": "createAudit",
					"summary":     "Start one audit",
					"requestBody": map[string]any{
						"required": true,
						"content": map[string]any{
							"application/json": map[string]any{
								"schema": map[string]any{
									"type":     "object",
									"required": []string{"base_url", "api_key", "model"},
									"properties": map[string]any{
										"base_url":       map[string]any{"type": "string"},
										"api_key":        map[string]any{"type": "string"},
										"model":          map[string]any{"type": "string"},
										"protocol":       map[string]any{"type": "string", "enum": []string{"auto", "chat", "anthropic", "openai"}, "default": "auto"},
										"timeout":        map[string]any{"type": "integer", "minimum": 10, "maximum": 600, "default": 360},
										"preset":         map[string]any{"type": "string", "enum": []string{"fast", "standard", "deep"}},
										"claude_deep":    map[string]any{"type": "boolean"},
										"force_cache":    map[string]any{"type": "boolean"},
										"pelican":        map[string]any{"type": "boolean"},
										"conversation":   map[string]any{"type": "boolean"},
										"iq_vision_only": map[string]any{"type": "boolean"},
										"sections": map[string]any{
											"description": "Omit, all, or a list of section ids. all includes cache, vision, gpt_official, and token_inflation (pelican is opt-in via pelican:true or explicit section).",
											"oneOf": []any{
												map[string]any{"type": "string", "enum": []string{"all"}},
												map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": sectionEnum}},
											},
										},
									},
								},
							},
						},
					},
					"responses": map[string]any{
						"202": map[string]any{
							"description": "Accepted. Poll poll_url or view report_url in browser (30d retention).",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"id":         map[string]any{"type": "string"},
											"report_id":  map[string]any{"type": "string"},
											"status":     map[string]any{"type": "string", "enum": []string{"queued", "running", "done", "partial", "cancelled"}},
											"sections":   map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": sectionEnum}},
											"skipped":    map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
											"poll_url":   map[string]any{"type": "string"},
											"report_url": map[string]any{"type": "string"},
											"expires_at": map[string]any{"type": "integer"},
										},
									},
								},
							},
						},
						"400": map[string]any{"description": "Invalid body, model, or sections"},
						"429": map[string]any{"description": "Rate limit or full queue. Retry-After is seconds."},
						"503": map[string]any{"description": "Draining or counter unavailable"},
					},
				},
			},
			"/api/v1/audits/{id}": map[string]any{
				"get": map[string]any{
					"operationId": "getAudit",
					"summary":     "Poll one API audit",
					"parameters":  []any{map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
					"responses": map[string]any{
						"200": map[string]any{
							"description": "Current probes and verdict",
							"content": map[string]any{
								"application/json": map[string]any{
									"schema": map[string]any{
										"type": "object",
										"properties": map[string]any{
											"id":         map[string]any{"type": "string"},
											"report_id":  map[string]any{"type": "string"},
											"report_url": map[string]any{"type": "string"},
											"status":     map[string]any{"type": "string", "enum": []string{"queued", "running", "done", "partial", "cancelled"}},
											"model":      map[string]any{"type": "string"},
											"created_at": map[string]any{"type": "string", "format": "date-time"},
											"expires_at": map[string]any{"type": "integer"},
											"cert":       map[string]any{"type": "object"},
											"probes": map[string]any{
												"type": "array",
												"items": map[string]any{
													"type": "object",
													"properties": map[string]any{
														"id":     map[string]any{"type": "string"},
														"name":   map[string]any{"type": "string"},
														"status": map[string]any{"type": "string"},
														"ms":     map[string]any{"type": "integer"},
														"error":  map[string]any{"type": "string"},
													},
												},
											},
											"verdict": map[string]any{
												"type": "object",
												"properties": map[string]any{
													"total": map[string]any{
														"type": "object",
														"properties": map[string]any{
															"score":  map[string]any{"type": "integer"},
															"max":    map[string]any{"type": "integer"},
															"mode":   map[string]any{"type": "string", "enum": []string{"channel", "ability"}, "description": "channel = 渠道真实度主分（不含推理，识图仅计连通性）；ability = 仅测推理/识图的能力分"},
															"parts":  map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
															"reason": map[string]any{"type": "string"},
														},
													},
													"capability": map[string]any{
														"type":        "object",
														"description": "模型能力实测副卡（推理表现与 K 线精读汇总，不计入 channel 模式渠道真实度主分）",
														"properties": map[string]any{
															"score":           map[string]any{"type": "integer"},
															"max":             map[string]any{"type": "integer"},
															"iq_score":        map[string]any{"type": "integer"},
															"iq_complete":     map[string]any{"type": "boolean"},
															"vision_score":    map[string]any{"type": "integer"},
															"vision_read":     map[string]any{"type": "integer"},
															"vision_read_max": map[string]any{"type": "integer"},
															"low_alert":       map[string]any{"type": "boolean"},
															"note":            map[string]any{"type": "string"},
														},
													},
													"fingerprint":       map[string]any{"type": "object"},
													"injection":         map[string]any{"type": "object"},
													"cache":             map[string]any{"type": "object"},
													"tools":             map[string]any{"type": "object"},
													"web":               map[string]any{"type": "object"},
													"tokenizer":         map[string]any{"type": "object"},
													"identity_signals":  map[string]any{"type": "object"},
													"knowledge":         map[string]any{"type": "object"},
													"token_inflation":   map[string]any{"type": "object"},
													"thinking":          map[string]any{"type": "object"},
													"deepseek_official": map[string]any{"type": "object"},
													"kimi_kvv":          map[string]any{"type": "object"},
													"gpt_official":      map[string]any{"type": "object"},
													"iq":                map[string]any{"type": "object"},
													"vision":            map[string]any{"type": "object"},
													"pelican":           map[string]any{"type": "object"},
													"anticheat":         map[string]any{"type": "object"},
													"timing":            map[string]any{"type": "object"},
													"usage":             map[string]any{"type": "object"},
												},
											},
										},
									},
								},
							},
						},
						"404": map[string]any{"description": "Unknown id, website job, or already expired"},
						"410": map[string]any{"description": "Older than 30 days"},
					},
				},
			},
		},
	}
}
