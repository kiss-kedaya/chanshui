package api

import (
	"context"
	"github.com/kiss-kedaya/chanshui/internal/fingerprint"
	"github.com/kiss-kedaya/chanshui/internal/gateway"
	"github.com/kiss-kedaya/chanshui/internal/history"
	"github.com/kiss-kedaya/chanshui/internal/identity"
	"github.com/kiss-kedaya/chanshui/internal/integrity"
	"github.com/kiss-kedaya/chanshui/internal/iq"
	"github.com/kiss-kedaya/chanshui/internal/tokenizer"

	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	mathrand "math/rand"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Options controls local runtime and test transport injection.
type Options struct {
	AutoSync           bool
	AllowPrivate       bool
	SkipRecover        bool
	HTTP               *http.Client
	ReleasesURL        string
	Workers            int
	QueueSize          int
	MaxRequests        int
	DetectRatePerMin   int
	ModelsRatePerMin   int
	AskRatePerMin      int
	MaxActiveJobsPerIP int
}
type Server struct {
	bankMu          sync.RWMutex
	bankWriteMu     sync.Mutex
	releasesMu      sync.Mutex
	releasesCache   releasesCacheState
	feedbackMu      sync.Mutex
	feedbackLimits  map[string]feedbackWindow
	adminRefsMu     sync.Mutex
	captureMu       sync.Mutex
	capture         *adminCapture
	publicMu        sync.Mutex
	publicHits      map[string]time.Time
	adminMu         sync.Mutex
	adminHits       map[string]feedbackWindow
	adminToken      string
	certSecret      string
	detectLimiter   *slidingLimiter
	modelsLimiter   *slidingLimiter
	askLimiter      *slidingLimiter
	activeByIP      map[string]int
	ctx             context.Context
	stop            context.CancelFunc
	wg              sync.WaitGroup
	queue           chan queuedJob
	transport       *http.Transport
	httpClient      *http.Client
	proxyTransports []*http.Transport
	proxyClients    []*http.Client
	proxyCursor     atomic.Uint64
	globalSem       chan struct{}
	mu              sync.Mutex
	tasks           map[string]*Task
	store           *history.Store
	bank            *fingerprint.Bank
	tokenizerBank   *tokenizer.Bank
	opts            Options
	keys            *sealer
	draining        atomic.Bool
}
type Request struct {
	Protocol    string `json:"protocol,omitempty"`
	BaseURL     string `json:"base_url"`
	Key         string `json:"key"`
	Model       string `json:"model"`
	Concurrency int    `json:"concurrency"`
	Timeout     int    `json:"timeout"`
	Cache       bool   `json:"cache"`
	// Preset selects a detection profile ("fast" | "standard" | "deep").
	// Empty keeps the legacy default behavior for backward compatibility.
	Preset string `json:"preset,omitempty"`
	// Conversation runs the reasoning paper as one serial chat thread so a
	// gateway that classifies or re-routes mid-session shows up as a cache drop.
	Conversation bool `json:"conversation,omitempty"`
	// ClaudeDeep opts into the expensive Claude-only checks: channel
	// fingerprint, thinking block binding and context compaction.
	ClaudeDeep bool `json:"claude_deep,omitempty"`
	// ForceCache measures whether the upstream writes cache without
	// cache_control. Costs about 48k input tokens.
	ForceCache bool `json:"force_cache,omitempty"`
	// Pelican opts into the animated inline-SVG pelican-on-bicycle probe
	// (binding to the prior K-line vision sum when vision ran, or a dynamic
	// 4-digit code otherwise). Default false so standard/deep runs stay fast.
	Pelican bool `json:"pelican,omitempty"`
	// IQVisionOnly runs only the reasoning paper (Q1–Q9) and vision chart check,
	// skipping fingerprint, injection, tools, web, knowledge, thinking, cache,
	// and Claude deep/force-cache checks.
	IQVisionOnly bool `json:"iq_vision_only,omitempty"`
}
type Probe struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Ms     int64  `json:"ms"`
	Error  string `json:"error,omitempty"`
}
type Verdict struct {
	Timing           *Timing                `json:"timing,omitempty"`
	Usage            *gateway.UsageSnapshot `json:"usage,omitempty"`
	Protocol         string                 `json:"protocol,omitempty"`
	AbortError       string                 `json:"abort_error,omitempty"`
	ClientMimic      string                 `json:"client_mimic,omitempty"`
	ClientMimicNote  string                 `json:"client_mimic_note,omitempty"`
	Sections         []string               `json:"sections,omitempty"`
	Tools            any                    `json:"tools"`
	Web              any                    `json:"web"`
	ScoringVersion   string                 `json:"scoring_version"`
	Injection        any                    `json:"injection"`
	Hidden           any                    `json:"hidden"`
	Fingerprint      any                    `json:"fingerprint"`
	Thinking         any                    `json:"thinking"`
	ClaudeDeep       any                    `json:"claude_deep,omitempty"`
	ForceCache       any                    `json:"force_cache,omitempty"`
	DeepSeekOfficial any                    `json:"deepseek_official,omitempty"`
	KimiKVV          any                    `json:"kimi_kvv,omitempty"`
	GPTOfficial      any                    `json:"gpt_official,omitempty"`
	Tokenizer        any                    `json:"tokenizer,omitempty"`
	IdentitySignals  any                    `json:"identity_signals,omitempty"`
	Stealth          any                    `json:"stealth_session,omitempty"`
	Vision           any                    `json:"vision"`
	Pelican          any                    `json:"pelican,omitempty"`
	Conversation     any                    `json:"conversation,omitempty"`
	Cache            any                    `json:"cache"`
	Knowledge        any                    `json:"knowledge"`
	TokenInflation   any                    `json:"token_inflation,omitempty"`
	Integrity        any                    `json:"integrity"`
	AntiCheat        any                    `json:"anticheat,omitempty"`
	Total            any                    `json:"total,omitempty"`
	Capability       any                    `json:"capability,omitempty"`
	IQ               any                    `json:"iq"`
}
type Task struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	BaseURL      string  `json:"-"`
	Model        string  `json:"model"`
	CreatedAt    string  `json:"created_at"`
	Probes       []Probe `json:"probes"`
	Verdict      Verdict `json:"verdict"`
	ReportID     string  `json:"report_id,omitempty"`
	HistoryID    int64   `json:"history_id,omitempty"`
	Warning      string  `json:"warning,omitempty"`
	ExpiresAt    int64   `json:"expires_at"`
	Source       string  `json:"-"`
	persistMu    sync.Mutex
	lastPersist  time.Time
	controlHash  string
	visitorHash  string
	finished     time.Time
	mu           sync.Mutex
	cancel       context.CancelFunc
	questions    []iq.Question
	answers      map[string]QuestionResult
	baseUsage    gateway.UsageSnapshot
	usageTracker *gateway.UsageTracker
}
type QuestionResult struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Max          int      `json:"max"`
	Earned       int      `json:"earned"`
	Half         bool     `json:"half"`
	Tags         []string `json:"tags"`
	Prompt       string   `json:"prompt"`
	Expected     string   `json:"expected"`
	Answer       string   `json:"answer"`
	ThinkingText string   `json:"thinking_text"`
	Signature    string   `json:"signature"`
	Ms           int64    `json:"ms"`
	Error        string   `json:"error,omitempty"`
	// Image is the Q10 chart as a data URI so the report stays verifiable.
	Image      string          `json:"image,omitempty"`
	Skipped    bool            `json:"skipped,omitempty"`
	Metrics    gateway.Metrics `json:"metrics"`
	seedPrompt string
	seedSystem string
}

func New(store *history.Store, opts Options) (*Server, error) {
	b, e := fingerprint.LoadBank()
	if e != nil {
		return nil, e
	}
	tb, e := tokenizer.LoadBank()
	if e != nil {
		return nil, e
	}
	if opts.Workers <= 0 {
		opts.Workers = 16
	}
	if opts.QueueSize <= 0 {
		opts.QueueSize = 128
	}
	if opts.MaxRequests <= 0 {
		opts.MaxRequests = 64
	}
	if opts.Workers > 256 || opts.QueueSize > 4096 || opts.MaxRequests > 1024 {
		return nil, fmt.Errorf("worker/queue/request 配置超过上限")
	}
	ctx, stop := context.WithCancel(context.Background())
	keys, e := newSealerWithStore(store)
	if e != nil {
		stop()
		return nil, e
	}
	certSecret, e := loadOrCreateCertSecret(store)
	if e != nil {
		stop()
		return nil, e
	}
	detectRate := opts.DetectRatePerMin
	if detectRate <= 0 {
		detectRate = defaultDetectRatePerMin
	}
	modelsRate := opts.ModelsRatePerMin
	if modelsRate <= 0 {
		modelsRate = defaultModelsRatePerMin
	}
	askRate := opts.AskRatePerMin
	if askRate <= 0 {
		askRate = defaultAskRatePerMin
	}
	s := &Server{
		tasks:         map[string]*Task{},
		store:         store,
		bank:          b,
		tokenizerBank: tb,
		opts:          opts,
		ctx:           ctx,
		stop:          stop,
		queue:         make(chan queuedJob, opts.QueueSize),
		globalSem:     make(chan struct{}, opts.MaxRequests),
		keys:          keys,
		certSecret:    certSecret,
		detectLimiter: newSlidingLimiter(detectRate, time.Minute),
		modelsLimiter: newSlidingLimiter(modelsRate, time.Minute),
		askLimiter:    newSlidingLimiter(askRate, time.Minute),
		activeByIP:    map[string]int{},
	}
	s.feedbackLimits = map[string]feedbackWindow{}
	s.publicHits = map[string]time.Time{}
	s.adminHits = map[string]feedbackWindow{}
	s.loadAdminToken()
	s.loadCachedBank()
	s.initTransport()
	if !opts.SkipRecover {
		if e := store.RecoverInterrupted(); e != nil {
			stop()
			return nil, e
		}
	}
	s.reconcileLegacyGPTReports()
	s.backfillPelicanFeatures()
	s.startFingerprintBackfill()
	s.cleanup()
	s.startWorkers()
	if opts.AutoSync {
		s.startBankSync()
	}
	return s, nil
}
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/seal", s.sealKey)
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		queued, running := s.runtimeCounts()
		if s.store != nil {
			if err := s.store.Ping(r.Context()); err != nil {
				if r.Context().Err() == nil {
					log.Printf("health db ping failed: %v", err)
				}
				reply(w, 503, map[string]any{"status": "degraded", "db_ok": false, "mode": "local", "draining": s.draining.Load(), "queued_jobs": queued, "active_jobs": running})
				return
			}
		}
		reply(w, 200, map[string]any{"status": "ok", "db_ok": true, "mode": "local", "draining": s.draining.Load(), "queued_jobs": queued, "active_jobs": running})
	})
	m.HandleFunc("GET /api/ready", func(w http.ResponseWriter, r *http.Request) {
		if s.draining.Load() {
			reply(w, 503, map[string]any{"status": "draining"})
			return
		}
		reply(w, 200, map[string]any{"status": "ready"})
	})
	m.HandleFunc("GET /api/bank/stats", s.stats)
	m.HandleFunc("GET /api/stats", s.siteStats)
	m.HandleFunc("GET /api/releases", s.releases)
	m.HandleFunc("POST /api/detect", s.start)
	m.HandleFunc("GET /api/v1", s.publicIndex)
	m.HandleFunc("GET /api/v1/openapi.json", s.publicOpenAPI)
	m.HandleFunc("POST /api/v1/audits", s.publicCreate)
	m.HandleFunc("GET /api/v1/audits/{id}", s.publicGet)
	m.HandleFunc("GET /api/detect/{id}", s.get)
	m.HandleFunc("POST /api/detect/{id}/cancel", s.cancel)
	m.HandleFunc("POST /api/detect/{id}/retry", s.retry)
	m.HandleFunc("GET /api/history", s.list)
	m.HandleFunc("GET /api/history/{id}", s.detail)
	m.HandleFunc("GET /api/reports/{id}", s.report)
	m.HandleFunc("GET /api/reports/{id}/vision.png", s.visionImage)
	m.HandleFunc("GET /api/reports/{id}/pelican", s.pelicanGallery)
	m.HandleFunc("GET /api/reports/{id}/verify", s.verifyReport)
	m.HandleFunc("GET /api/reports/{id}/badge.svg", s.reportBadge)
	m.HandleFunc("POST /api/models", s.models)
	m.HandleFunc("POST /api/ask", s.ask)
	m.HandleFunc("POST /api/feedback", s.feedback)
	m.HandleFunc("POST /api/admin/login", s.adminLogin)
	m.HandleFunc("POST /api/admin/logout", s.adminLogout)
	m.HandleFunc("GET /api/admin/feedback", s.adminFeedback)
	m.HandleFunc("GET /api/admin/fingerprints", s.adminFingerprints)
	m.HandleFunc("POST /api/admin/fingerprints/capture", s.adminCaptureStart)
	m.HandleFunc("GET /api/admin/fingerprints/capture/{id}", s.adminCaptureStatus)
	m.HandleFunc("POST /api/admin/fingerprints/capture/{id}/cancel", s.adminCaptureCancel)
	m.HandleFunc("DELETE /api/admin/fingerprints/{id}", s.adminFingerprintDelete)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if o := r.Header.Get("Origin"); o != "" {
			u, e := url.Parse(o)
			if e != nil || u.Host != r.Host {
				reply(w, 403, map[string]string{"error": "仅允许同源本地请求"})
				return
			}
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			m.ServeHTTP(w, r)
		} else {
			http.NotFound(w, r)
		}
	})
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// normalizeAPIKey trims surrounding whitespace, matching quote pairs, and
// accidental auth-header prefixes ("Authorization:", "Bearer ", "x-api-key:")
// case-insensitively before forwarding to upstream gateways.
func normalizeAPIKey(raw string) string {
	s := strings.TrimSpace(raw)
	for i := 0; i < 4 && s != ""; i++ {
		prev := s
		for _, pair := range [][2]string{
			{`"`, `"`},
			{`'`, `'`},
			{"`", "`"},
			{"“", "”"},
			{"‘", "’"},
		} {
			if strings.HasPrefix(s, pair[0]) && strings.HasSuffix(s, pair[1]) && len(s) >= len(pair[0])+len(pair[1]) {
				s = strings.TrimSpace(s[len(pair[0]) : len(s)-len(pair[1])])
			}
		}
		lower := strings.ToLower(s)
		switch {
		case strings.HasPrefix(lower, "authorization:"):
			s = strings.TrimSpace(s[len("authorization:"):])
		case strings.HasPrefix(lower, "x-api-key:"):
			s = strings.TrimSpace(s[len("x-api-key:"):])
		case len(s) > len("bearer") && strings.HasPrefix(lower, "bearer") && (s[len("bearer")] == ' ' || s[len("bearer")] == '\t'):
			s = strings.TrimSpace(s[len("bearer"):])
		case lower == "bearer":
			s = ""
		}
		if s == prev {
			break
		}
	}
	return s
}

func isOpaqueKeyBody(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// looksLikeAPIKey detects API keys or auth headers accidentally pasted into the
// model field so they are rejected before reaching the public history list and
// redacted defensively if already present in legacy rows.
func looksLikeAPIKey(model string) bool {
	raw := strings.TrimSpace(model)
	if raw == "" {
		return false
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "bearer ") || strings.HasPrefix(lower, "authorization:") || strings.HasPrefix(lower, "x-api-key:") {
		return true
	}
	if strings.ContainsAny(raw, " \t\r\n/") {
		return false
	}
	switch {
	case strings.HasPrefix(lower, "sk-") && len(raw) >= 24 && isOpaqueKeyBody(raw[3:]):
		return true
	case strings.HasPrefix(raw, "AIza") && len(raw) >= 30 && isOpaqueKeyBody(raw[4:]):
		return true
	case strings.HasPrefix(raw, "gsk_") && len(raw) >= 24 && isOpaqueKeyBody(raw[4:]):
		return true
	case strings.HasPrefix(lower, "xai-") && len(raw) >= 24 && isOpaqueKeyBody(raw[4:]):
		return true
	case strings.HasPrefix(raw, "cr_") && len(raw) >= 24 && isOpaqueKeyBody(raw[3:]):
		return true
	case strings.HasPrefix(raw, "csk-") && len(raw) >= 24 && isOpaqueKeyBody(raw[4:]):
		return true
	case strings.HasPrefix(lower, "nvapi-") && len(raw) >= 24 && isOpaqueKeyBody(raw[6:]):
		return true
	case strings.HasPrefix(raw, "hf_") && len(raw) >= 24 && isOpaqueKeyBody(raw[3:]):
		return true
	case (strings.HasPrefix(raw, "ghp_") || strings.HasPrefix(raw, "github_pat_")) && len(raw) >= 24 && isOpaqueKeyBody(raw):
		return true
	}
	return false
}

func sanitizePublicModel(model string) string {
	if looksLikeAPIKey(model) {
		return "[redacted-api-key]"
	}
	return model
}

func (s *Server) validate(q *Request, model bool) error {
	q.BaseURL = strings.TrimRight(strings.TrimSpace(q.BaseURL), "/")
	q.Key = normalizeAPIKey(q.Key)
	q.Model = strings.TrimSpace(q.Model)
	if q.Protocol == "" {
		q.Protocol = "auto"
	}
	if q.Protocol != "auto" && q.Protocol != "chat" && q.Protocol != "anthropic" && q.Protocol != "openai" {
		return fmt.Errorf("接口模式无效")
	}
	u, e := url.Parse(q.BaseURL)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("接口地址需为 HTTP(S) 地址，不能带凭据、查询参数或片段")
	}
	if e := validateOutboundHost(u.Hostname(), s.opts.AllowPrivate); e != nil {
		return e
	}
	if q.Key == "" || len(q.Key) > 4096 {
		return fmt.Errorf("请填写有效的 API Key")
	}
	if model && (q.Model == "" || len(q.Model) > 256 || strings.ContainsAny(q.Model, "\r\n\t")) {
		return fmt.Errorf("请填写有效的模型名称（1～256 字节，不含换行或制表符）")
	}
	if model && (looksLikeAPIKey(q.Model) || (len(q.Key) >= 16 && q.Model == q.Key)) {
		return fmt.Errorf("模型名称疑似误填了 API Key，已拦截以防泄露，请填写真实模型名")
	}
	if q.Timeout == 0 {
		q.Timeout = 360
	}
	if q.Timeout < 10 || q.Timeout > 600 {
		return fmt.Errorf("单请求超时应在 10～600 秒")
	}
	if q.Concurrency < 0 || q.Concurrency > 32 {
		return fmt.Errorf("并发应在 0～32，0 表示当前有限探针全部并行")
	}
	q.Preset = strings.ToLower(strings.TrimSpace(q.Preset))
	switch q.Preset {
	case "", "fast", "standard", "deep":
	default:
		return fmt.Errorf("检测预设无效（仅支持 fast / standard / deep）")
	}

	return nil
}
func cleanModel(id string) string {
	if i := strings.Index(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	if strings.HasPrefix(strings.ToLower(id), "claude-") {
		id = strings.ReplaceAll(id, ".", "-")
		if strings.EqualFold(id, "claude-haiku-4-5") {
			id = "claude-haiku-4-5-20251001"
		}
	}
	return id
}
func (s *Server) supported(id string) bool {
	bank := s.currentBank()
	if bank.NumericModel(id) != nil {
		return true
	}
	want := cleanModel(id)
	for _, m := range bank.Numeric.Models {
		if m.ID == id || cleanModel(m.ID) == want {
			return true
		}
	}
	for _, m := range bank.Behavioral.Models {
		if cleanModel(m.ModelID) == want {
			return true
		}
	}
	return false
}
func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	bank := s.currentBank()
	seen := map[string]bool{}
	familySet := map[string]bool{}
	for _, m := range bank.Numeric.Models {
		seen[cleanModel(m.ID)] = true
		for _, alias := range m.Aliases {
			seen[cleanModel(alias)] = true
		}
		familySet[m.FamilyName] = true
	}
	for _, m := range bank.Behavioral.Models {
		seen[cleanModel(m.ModelID)] = true
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	families := make([]string, 0, len(familySet))
	for family := range familySet {
		families = append(families, family)
	}
	sort.Strings(families)
	w.Header().Set("Cache-Control", "public, max-age=60, s-maxage=120, stale-while-revalidate=300")
	replyConditional(w, r, map[string]any{"supported_models": ids, "fingerprint_count": len(ids), "numeric_count": len(bank.Numeric.Models), "behavioral_count": len(bank.Behavioral.Models), "families": []string{"GPT", "Claude", "Gemini", "DeepSeek", "Grok", "GLM"}, "numeric_families": families, "source": bank.Source})
}
func (s *Server) siteStats(w http.ResponseWriter, r *http.Request) {
	stats, err := s.store.AuditStats(r.Context())
	if err != nil {
		if r.Context().Err() == nil {
			log.Printf("site stats query failed: %v", err)
		}
		reply(w, 503, map[string]string{"error": "统计次数暂时读不到"})
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=10, s-maxage=15, stale-while-revalidate=30")
	replyConditional(w, r, stats)
}
func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		w.Header().Set("Retry-After", "5")
		reply(w, 503, map[string]string{"error": "服务正在平滑切换，当前不接收新检测"})
		return
	}
	ip := clientIP(r)
	if ok, wait := s.detectLimiter.allow(ip); !ok {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", wait))
		reply(w, http.StatusTooManyRequests, map[string]any{"error": "提交检测过于频繁，请稍后再试", "retry_after": wait})
		return
	}
	var q Request
	if !s.readJSON(w, r, &q, true, true) {
		return
	}
	if e := s.validate(&q, true); e != nil {
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	id, e := history.NewReportID()
	if e != nil {
		reply(w, 500, map[string]string{"error": "任务创建失败"})
		return
	}
	token, e := history.NewReportID()
	if e != nil {
		reply(w, 500, map[string]string{"error": "任务创建失败"})
		return
	}
	t := &Task{ID: id, ReportID: id, Status: "queued", BaseURL: q.BaseURL, Model: q.Model, CreatedAt: time.Now().UTC().Format(time.RFC3339), ExpiresAt: time.Now().Add(history.JobTTL).Unix(), controlHash: controlHash(token), visitorHash: visitorHashOf(r), answers: map[string]QuestionResult{}}
	rng := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	t.Verdict.Protocol = q.Protocol
	t.Verdict.ScoringVersion = currentScoringVersion
	var selected map[string]bool
	if q.IQVisionOnly {
		q.Cache = false
		q.Conversation = false
		q.ClaudeDeep = false
		q.ForceCache = false
		t.questions = append(iq.GenerateBattery(rng), iq.GenChart(rng))
		t.Verdict.Sections = []string{"iq", "vision"}
		selected = map[string]bool{"iq": true, "vision": true}
		t.Probes = []Probe{{ID: "vision", Name: "识图能力", Status: "queued"}}
		for _, item := range t.questions {
			if item.ID == "vision" {
				continue
			}
			t.Probes = append(t.Probes, Probe{ID: item.ID, Name: item.Title, Status: "queued"})
			selected[item.ID] = true
		}
	} else if q.Preset == "fast" {
		q.Cache = false
		q.Conversation = false
		q.ClaudeDeep = false
		q.ForceCache = false
		t.questions = []iq.Question{}
		fastSections := []string{"fingerprint", "injection", "tools", "tokenizer"}
		t.Probes = []Probe{
			{ID: "fingerprint", Name: "模型指纹归因", Status: "queued"},
			{ID: "injection", Name: "注入大小", Status: "queued"},
			{ID: "tools", Name: "工具调用检测", Status: "queued"},
			{ID: "tokenizer", Name: "分词器探测", Status: "queued"},
		}
		if identity.IsSupportedModel(q.Model) != "" {
			fastSections = append(fastSections, "identity_signals")
			t.Probes = append(t.Probes, Probe{ID: "identity_signals", Name: "API 物理身份", Status: "queued"})
		}
		if gateway.IsClaude(q.Model) {
			fastSections = append(fastSections, "thinking")
			t.Probes = append(t.Probes, Probe{ID: "thinking", Name: "思维链回传", Status: "queued"})
		}
		if gateway.IsDeepSeek(q.Model) {
			fastSections = append(fastSections, "deepseek_official")
			t.Probes = append(t.Probes, Probe{ID: "deepseek_official", Name: "DeepSeek 原厂鉴定", Status: "queued"})
		}
		if gateway.IsKimi(q.Model) {
			fastSections = append(fastSections, "kimi_kvv")
			t.Probes = append(t.Probes, Probe{ID: "kimi_kvv", Name: "Kimi KVV 校验", Status: "queued"})
		}
		if gateway.IsGPTCacheModel(q.Model) {
			fastSections = append(fastSections, "gpt_official")
			t.Probes = append(t.Probes, Probe{ID: "gpt_official", Name: "GPT 官方协议", Status: "queued"})
		}
		if q.Pelican {
			fastSections = append(fastSections, "pelican")
			t.Probes = append(t.Probes, Probe{ID: "pelican", Name: "鹈鹕骑车画图", Status: "queued"})
		}
		t.Verdict.Sections = fastSections
		selected = make(map[string]bool, len(fastSections))
		for _, sec := range fastSections {
			selected[sec] = true
		}
	} else {
		if q.Preset == "deep" {
			q.Cache = true
			q.Conversation = true
			if gateway.IsClaude(q.Model) {
				q.ClaudeDeep = true
				q.ForceCache = true
			}
		}
		t.questions = append(iq.GenerateBattery(rng), iq.GenChart(rng))
		t.Probes = []Probe{{ID: "fingerprint", Name: "模型指纹归因", Status: "queued"}, {ID: "injection", Name: "注入大小", Status: "queued"}, {ID: "tools", Name: "工具调用检测", Status: "queued"}, {ID: "web", Name: "联网检测", Status: "queued"}, {ID: "tokenizer", Name: "分词器探测", Status: "queued"}, {ID: "knowledge", Name: "知识截止日期", Status: "queued"}, {ID: "token_inflation", Name: "Token 膨胀检测", Status: "queued"}, {ID: "vision", Name: "识图能力", Status: "queued"}}
		if identity.IsSupportedModel(q.Model) != "" {
			t.Probes = append(t.Probes, Probe{ID: "identity_signals", Name: "API 物理身份", Status: "queued"})
		}
		if q.Pelican {
			t.Probes = append(t.Probes, Probe{ID: "pelican", Name: "鹈鹕骑车画图", Status: "queued"})
		}
		if q.Cache && !q.Conversation {
			t.Probes = append(t.Probes[:2], append([]Probe{{ID: "cache", Name: "缓存读写验证", Status: "queued"}}, t.Probes[2:]...)...)
		}
		if gateway.IsClaude(q.Model) {
			t.Probes = append(t.Probes, Probe{ID: "thinking", Name: "思维链回传", Status: "queued"})
			if q.ClaudeDeep {
				t.Probes = append(t.Probes, Probe{ID: "claude_deep", Name: "Claude 深度体检", Status: "queued"})
			}
			if q.ForceCache {
				t.Probes = append(t.Probes, Probe{ID: "cache_force", Name: "强制缓存检测", Status: "queued"})
			}
		}
		if gateway.IsDeepSeek(q.Model) {
			t.Probes = append(t.Probes, Probe{ID: "deepseek_official", Name: "DeepSeek 原厂鉴定", Status: "queued"})
		}
		if gateway.IsKimi(q.Model) {
			t.Probes = append(t.Probes, Probe{ID: "kimi_kvv", Name: "Kimi KVV 校验", Status: "queued"})
		}
		if gateway.IsGPTCacheModel(q.Model) {
			t.Probes = append(t.Probes, Probe{ID: "gpt_official", Name: "GPT 官方协议", Status: "queued"})
		}
		for _, item := range t.questions {
			if item.ID == "vision" {
				continue
			}
			t.Probes = append(t.Probes, Probe{ID: item.ID, Name: item.Title, Status: "queued"})
		}
	}
	ctx, cancel := s.executionContext(q, t.ExpiresAt)
	t.cancel = cancel
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draining.Load() {
		cancel()
		w.Header().Set("Retry-After", "5")
		reply(w, 503, map[string]string{"error": "服务正在平滑切换，当前不接收新检测"})
		return
	}
	if len(s.queue) >= cap(s.queue) {
		cancel()
		w.Header().Set("Retry-After", "5")
		reply(w, 429, map[string]string{"error": "检测队列已满，请稍后再提交"})
		return
	}
	if !s.takeActiveJobLocked(ip) {
		cancel()
		w.Header().Set("Retry-After", "5")
		reply(w, 429, map[string]string{"error": "当前 IP 同时进行的检测已达上限，请等待完成后再试"})
		return
	}
	progress, _ := json.Marshal(t.Probes)
	raw, _ := json.Marshal(t.Verdict)
	questions, _ := json.Marshal(t.questions)
	historyID, e := s.store.CreateJob(r.Context(), history.Record{ReportID: id, Source: "web", CreatedAt: t.CreatedAt, BaseURL: t.BaseURL, Model: t.Model, Verdict: raw, Questions: questions}, progress, t.controlHash, t.visitorHash)
	if e != nil {
		if n := s.activeByIP[ip]; n <= 1 {
			delete(s.activeByIP, ip)
		} else {
			s.activeByIP[ip] = n - 1
		}
		cancel()
		if r.Context().Err() == nil {
			log.Printf("create web job failed: %v", e)
		}
		reply(w, 503, map[string]string{"error": "任务存储繁忙，请稍后重试"})
		return
	}
	t.HistoryID = historyID
	s.tasks[id] = t
	s.queue <- queuedJob{t, q, selected, ctx, ip}
	reply(w, 202, map[string]any{"task_id": id, "job_id": id, "report_id": id, "control_token": token, "expires_at": t.ExpiresAt})
}
func (s *Server) find(id string) *Task { s.mu.Lock(); defer s.mu.Unlock(); return s.tasks[id] }
func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	t := s.find(id)
	if t != nil && t.Source == "api" {
		t = nil
	}
	if t == nil {
		if rec, e := s.store.GetByReportID(id); e == nil && rec.Source != "api" {
			t = s.fromRecord(rec)
		}
	}
	if t == nil {
		reply(w, 404, map[string]string{"error": "任务不存在或已过期（有效期30天）"})
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.refreshUsageLocked()
	if t.ExpiresAt <= time.Now().Unix() {
		reply(w, 410, map[string]string{"error": "检测报告已超过30天有效期"})
		return
	}
	rawVerdict, _ := json.Marshal(t.Verdict)
	trimmedVerdict := trimVisionImage(scrubReferenceSource(rawVerdict), t.ID)
	safeModel := sanitizePublicModel(t.Model)
	payload := map[string]any{
		"id": t.ID, "task_id": t.ID, "job_id": t.ID, "report_id": t.ID,
		"status": t.Status, "model": safeModel,
		"created_at": t.CreatedAt, "expires_at": t.ExpiresAt,
		"probes": t.Probes, "verdict": trimmedVerdict,
	}
	if cert := s.buildCertMeta(t.ID, t.CreatedAt, safeModel, t.Status, t.ExpiresAt, rawVerdict); cert != nil {
		payload["cert"] = cert
	}
	if t.Warning != "" {
		payload["warning"] = t.Warning
	}
	replyConditional(w, r, payload)
}
func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	reply(w, 403, map[string]string{"error": "操作 key 仅可重试对应任务的失败项，不支持停止任务"})
}
func (s *Server) retry(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		w.Header().Set("Retry-After", "5")
		reply(w, 503, map[string]string{"error": "服务正在平滑切换，暂不接收重试任务"})
		return
	}
	t := s.find(r.PathValue("id"))
	if t == nil {
		if rec, e := s.store.GetByReportID(r.PathValue("id")); e == nil {
			hash, _ := s.store.ControlHash(rec.ReportID)
			vhash, _ := s.store.VisitorHash(rec.ReportID)
			if !controlHashMatches(r.Header.Get("X-Job-Token"), hash) &&
				(vhash == "" || !controlHashMatches(r.Header.Get("X-Visitor-ID"), vhash)) {
				reply(w, 403, map[string]string{"error": "只有任务创建者可重跑检测"})
				return
			}
			t = s.fromRecord(rec)
			t.controlHash = hash
			t.visitorHash = vhash
			s.mu.Lock()
			if existing := s.tasks[t.ID]; existing != nil {
				t = existing
			} else {
				s.tasks[t.ID] = t
			}
			s.mu.Unlock()
		}
	}
	if t == nil {
		reply(w, 404, map[string]string{"error": "任务已过期，请新建检测"})
		return
	}
	t.mu.Lock()
	if t.ExpiresAt <= time.Now().Unix() {
		t.mu.Unlock()
		reply(w, 410, map[string]string{"error": "任务已超过30天有效期"})
		return
	}
	if !s.authorize(r, t) {
		t.mu.Unlock()
		reply(w, 403, map[string]string{"error": "只有任务创建者可重跑检测"})
		return
	}
	t.mu.Unlock()
	var q Request
	if !s.readJSON(w, r, &q, true, true) {
		return
	}
	t.mu.Lock()
	if t.ExpiresAt <= time.Now().Unix() {
		t.mu.Unlock()
		reply(w, 410, map[string]string{"error": "任务已超过30天有效期"})
		return
	}
	q.BaseURL, q.Model = t.BaseURL, t.Model
	q.Protocol = t.Verdict.Protocol
	if e := s.validate(&q, true); e != nil {
		t.mu.Unlock()
		reply(w, 400, map[string]string{"error": e.Error()})
		return
	}
	if t.Status == "running" || t.Status == "queued" {
		t.mu.Unlock()
		reply(w, 409, map[string]string{"error": "任务仍在运行"})
		return
	}
	beforeProbes := append([]Probe(nil), t.Probes...)
	pick := map[string]bool{}
	for i, p := range t.Probes {
		if p.Status == "error" || p.Status == "cancelled" {
			pick[p.ID] = true
			t.Probes[i].Status = "queued"
			t.Probes[i].Error = ""
		}
	}
	if len(pick) == 0 {
		t.mu.Unlock()
		reply(w, 400, map[string]string{"error": "没有请求失败项；低分或未通过不是网络错误"})
		return
	}
	t.Status = "queued"
	t.Warning = ""
	// Note: keep Verdict.AbortError until run() checks whether to re-run preflight.
	ctx, cancel := s.executionContext(q, t.ExpiresAt)
	t.cancel = cancel
	t.mu.Unlock()
	s.mu.Lock()
	if s.draining.Load() {
		s.mu.Unlock()
		cancel()
		t.mu.Lock()
		t.Status = "partial"
		t.Probes = beforeProbes
		t.mu.Unlock()
		w.Header().Set("Retry-After", "5")
		reply(w, 503, map[string]string{"error": "服务正在平滑切换，暂不接收重试任务"})
		return
	}
	if len(s.queue) >= cap(s.queue) {
		s.mu.Unlock()
		cancel()
		t.mu.Lock()
		t.Status = "partial"
		t.Probes = beforeProbes
		t.mu.Unlock()
		reply(w, 429, map[string]string{"error": "检测队列已满，请稍后重试"})
		return
	}
	s.queue <- queuedJob{t, q, pick, ctx, ""}
	s.mu.Unlock()
	reply(w, 202, map[string]string{"task_id": t.ID})
}
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n < 1 || n > 10 {
		n = 10
	}
	before := int64(0)
	if value := r.URL.Query().Get("before"); value != "" {
		var err error
		before, err = strconv.ParseInt(value, 10, 64)
		if err != nil || before < 1 {
			reply(w, 400, map[string]string{"error": "历史分页游标无效"})
			return
		}
	}
	items, e := s.store.ListBefore(n, before)
	if e != nil {
		if r.Context().Err() == nil {
			log.Printf("list history failed: %v", e)
		}
		reply(w, 500, map[string]string{"error": "历史读取失败"})
		return
	}
	if items == nil {
		items = []history.Summary{}
	}
	bank := s.currentBank()
	for i := range items {
		items[i].Model = sanitizePublicModel(items[i].Model)
		if items[i].TotalScore == nil {
			continue
		}
		state := integrity.FingerprintState(items[i].Model, items[i].Family, items[i].TopModel)
		switch {
		case items[i].AntiCheatFingerprint:
			state = integrity.FingerprintFake
		case !integrity.Confirmed(items[i].FingerprintBasis, items[i].FingerprintTopProb) || isUncalibratedLocalRef(bank, items[i].TopModel):
			state = integrity.FingerprintMatch
		case state != integrity.FingerprintMatch:
			state = integrity.FingerprintFake
		}
		shown := integrity.PresentedScore(*items[i].TotalScore, items[i].FingerprintContribution, items[i].FingerprintCoefficient, state)
		items[i].TotalScore = &shown
	}
	w.Header().Set("Cache-Control", "public, max-age=10, s-maxage=30, stale-while-revalidate=30")
	replyConditional(w, r, items)
}
func (s *Server) detail(w http.ResponseWriter, r *http.Request) {
	id, e := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if e != nil || id <= 0 {
		reply(w, 400, map[string]string{"error": "历史编号无效"})
		return
	}
	rec, e := s.store.Get(id)
	if e != nil {
		reply(w, 404, map[string]string{"error": "历史记录不存在"})
		return
	}
	setReportCacheHeaders(w, rec.Status, rec.Progress)
	replyConditional(w, r, s.reportPayload(rec.ID, rec.ReportID, rec.Model, rec.CreatedAt, rec.Status, rec.ExpiresAt, rec.Progress, rec.Verdict))
}

// visitorMatches reports whether the request's visitor identifier owns this job.
func (s *Server) visitorMatches(r *http.Request, reportID string) bool {
	raw := r.Header.Get("X-Visitor-ID")
	if raw == "" || s.store == nil {
		return false
	}
	expected, e := s.store.VisitorHash(reportID)
	if e != nil || expected == "" {
		return false
	}
	return controlHashMatches(raw, expected)
}

func (s *Server) reportPayload(id int64, reportID, model, createdAt, status string, expiresAt int64, probes, verdict json.RawMessage) map[string]any {
	model = sanitizePublicModel(model)
	if reconciled, _, changed := reconcileGPTVerdictJSON(model, verdict); changed {
		verdict = reconciled
	}
	payload := map[string]any{
		"id": id, "report_id": reportID, "job_id": reportID,
		"model":      model,
		"created_at": createdAt, "status": status, "expires_at": expiresAt,
		"probes": probes, "verdict_json": trimVisionImage(scrubReferenceSource(verdict), reportID),
	}
	if cert := s.buildCertMeta(reportID, createdAt, model, status, expiresAt, verdict); cert != nil {
		payload["cert"] = cert
	}
	return payload
}

func visionImageURL(reportID string) string { return "/api/reports/" + reportID + "/vision.png" }

// trimVisionImage replaces an inline PNG data URL — or populates the image URL
// when a vision question carries a deterministic chart seed tag — so persisted
// verdict_json stays free of Base64 PNG blobs while clients still fetch the
// exact chart from /api/reports/{id}/vision.png.
func trimVisionImage(verdict json.RawMessage, reportID string) json.RawMessage {
	if reportID == "" || len(verdict) == 0 {
		return verdict
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(verdict, &doc) != nil {
		return verdict
	}
	var vision map[string]json.RawMessage
	if raw, ok := doc["vision"]; !ok || json.Unmarshal(raw, &vision) != nil {
		return verdict
	}
	var question map[string]json.RawMessage
	if raw, ok := vision["question"]; !ok || json.Unmarshal(raw, &question) != nil {
		return verdict
	}
	hasInline := false
	if raw, ok := question["image"]; ok {
		var image string
		if json.Unmarshal(raw, &image) == nil && strings.HasPrefix(image, "data:image/png;base64,") {
			hasInline = true
		}
	}
	hasSeed := false
	if raw, ok := question["tags"]; ok {
		var tags []string
		if json.Unmarshal(raw, &tags) == nil {
			for _, tg := range tags {
				if strings.HasPrefix(tg, "种子:") {
					hasSeed = true
					break
				}
			}
		}
	}
	if !hasInline && !hasSeed {
		return verdict
	}
	question["image"], _ = json.Marshal(visionImageURL(reportID))
	vision["question"], _ = json.Marshal(question)
	doc["vision"], _ = json.Marshal(vision)
	out, err := json.Marshal(doc)
	if err != nil {
		return verdict
	}
	return out
}

func visionPNG(verdict json.RawMessage) []byte {
	var doc struct {
		Vision struct {
			Question struct {
				Image string `json:"image"`
			} `json:"question"`
		} `json:"vision"`
	}
	if json.Unmarshal(verdict, &doc) != nil {
		return nil
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(doc.Vision.Question.Image, prefix) {
		return nil
	}
	png, err := base64.StdEncoding.DecodeString(doc.Vision.Question.Image[len(prefix):])
	if err != nil {
		return nil
	}
	return png
}

func rebuildVisionPNG(verdict json.RawMessage, questions []iq.Question) []byte {
	var doc struct {
		Vision struct {
			Question struct {
				Tags []string `json:"tags"`
			} `json:"question"`
		} `json:"vision"`
	}
	if len(verdict) > 0 && json.Unmarshal(verdict, &doc) == nil && len(doc.Vision.Question.Tags) > 0 {
		rebuilt := iq.WithChartImage(iq.Question{ID: "vision", Tags: doc.Vision.Question.Tags})
		if len(rebuilt.ImagePNG) > 0 {
			return rebuilt.ImagePNG
		}
	}
	for _, q := range questions {
		if q.ID != "vision" {
			continue
		}
		rebuilt := iq.WithChartImage(q)
		if len(rebuilt.ImagePNG) > 0 {
			return rebuilt.ImagePNG
		}
	}
	return nil
}

func (s *Server) visionImage(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !history.ValidReportID(id) {
		reply(w, 400, map[string]string{"error": "检测 ID 无效"})
		return
	}
	var verdict json.RawMessage
	var questions []iq.Question
	if t := s.find(id); t != nil {
		t.mu.Lock()
		verdict, _ = json.Marshal(t.Verdict)
		questions = append([]iq.Question(nil), t.questions...)
		t.mu.Unlock()
	} else if rec, e := s.store.GetByReportID(id); e == nil {
		verdict = rec.Verdict
		if len(rec.Questions) > 0 {
			_ = json.Unmarshal(rec.Questions, &questions)
		}
	}
	png := visionPNG(verdict)
	if len(png) == 0 {
		png = rebuildVisionPNG(verdict, questions)
	}
	if len(png) == 0 {
		reply(w, 404, map[string]string{"error": "识图图片不存在"})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(png)))
	w.Header().Set("Cache-Control", "public, max-age=86400, immutable")
	w.Write(png)
}

// 旧快照把采集端点写进了 reference.source，出站前统一摘掉。
func scrubReferenceSource(verdict json.RawMessage) json.RawMessage {
	var doc map[string]json.RawMessage
	if len(verdict) == 0 || json.Unmarshal(verdict, &doc) != nil {
		return verdict
	}
	var fp map[string]json.RawMessage
	if raw, ok := doc["fingerprint"]; !ok || json.Unmarshal(raw, &fp) != nil {
		return verdict
	}
	var ref map[string]json.RawMessage
	if raw, ok := fp["reference"]; !ok || json.Unmarshal(raw, &ref) != nil {
		return verdict
	}
	if _, ok := ref["source"]; !ok {
		return verdict
	}
	delete(ref, "source")
	fp["reference"], _ = json.Marshal(ref)
	doc["fingerprint"], _ = json.Marshal(fp)
	out, err := json.Marshal(doc)
	if err != nil {
		return verdict
	}
	return out
}

// setReportCacheHeaders keeps running and retryable reports uncached while
// allowing a completed, stable report to be reused by the same browser.  The
// response stays private because job tokens vary per viewer.
func setReportCacheHeaders(w http.ResponseWriter, status string, probes json.RawMessage) {
	w.Header().Set("Vary", "X-Job-Token, X-Visitor-ID")
	if status != "done" || hasRetryableProbe(probes) {
		w.Header().Set("Cache-Control", "no-store")
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=300, stale-while-revalidate=60")
}

func hasRetryableProbe(raw json.RawMessage) bool {
	var probes []struct {
		Status string `json:"status"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &probes) != nil {
		return true
	}
	for _, probe := range probes {
		if probe.Status == "error" || probe.Status == "cancelled" {
			return true
		}
	}
	return false
}

func (s *Server) report(w http.ResponseWriter, r *http.Request) {
	id := strings.ToLower(r.PathValue("id"))
	if !history.ValidReportID(id) {
		reply(w, 400, map[string]string{"error": "检测 ID 无效"})
		return
	}
	if t := s.find(id); t != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.refreshUsageLocked()
		if t.ExpiresAt <= time.Now().Unix() {
			reply(w, 410, map[string]string{"error": "报告已过期"})
			return
		}
		verdict, _ := json.Marshal(t.Verdict)
		probes, _ := json.Marshal(t.Probes)
		setReportCacheHeaders(w, t.Status, probes)
		replyConditional(w, r, s.reportPayload(t.HistoryID, t.ID, t.Model, t.CreatedAt, t.Status, t.ExpiresAt, probes, verdict))
		return
	}
	rec, e := s.store.GetByReportID(id)
	if e != nil {
		reply(w, 404, map[string]string{"error": "报告不存在或已过期（有效期30天）"})
		return
	}
	setReportCacheHeaders(w, rec.Status, rec.Progress)
	replyConditional(w, r, s.reportPayload(rec.ID, rec.ReportID, rec.Model, rec.CreatedAt, rec.Status, rec.ExpiresAt, rec.Progress, rec.Verdict))
}
