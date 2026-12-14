package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	defaultReleasesAPIURL = "https://api.github.com/repos/kiss-kedaya/chanshui/releases?per_page=15"
	releasesRepoURL       = "https://github.com/kiss-kedaya/chanshui/releases"
	releasesCacheTTL      = 5 * time.Minute
	releasesFetchTimeout  = 5 * time.Second
)

// ReleaseItem is one compact user-facing entry in the homepage changelog timeline.
type ReleaseItem struct {
	Tag         string   `json:"tag"`
	Title       string   `json:"title"`
	PublishedAt string   `json:"published_at"`
	Date        string   `json:"date"`
	URL         string   `json:"url"`
	Items       []string `json:"items"`
}

// ReleasesPayload is returned by GET /api/releases.
type ReleasesPayload struct {
	Source    string        `json:"source"`
	RepoURL   string        `json:"repo_url"`
	FetchedAt string        `json:"fetched_at"`
	Releases  []ReleaseItem `json:"releases"`
}

type releasesInFlight struct {
	done    chan struct{}
	payload ReleasesPayload
	etag    string
}

type releasesCacheState struct {
	payload      ReleasesPayload
	etag         string
	upstreamETag string
	fetchedAt    time.Time
	hasLive      bool
	inFlight     *releasesInFlight
}

var releasesCSTZone = time.FixedZone("CST", 8*3600)

var (
	mdLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdBoldRe = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	mdCodeRe = regexp.MustCompile("`([^`]+)`")
)

var bundledReleases = []ReleaseItem{
	{
		Tag: "v0.1.120", Title: "掺水？ v0.1.120", PublishedAt: "2026-12-14T17:20:00Z", Date: "2026-12-15",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.120",
		Items: []string{
			"鹈鹕骑车画图改为按需开启（默认关闭）：自定义选项新增开关（pelican:true，兼容三档方案及公共 API），常规检测不再强制额外耗时 1–3 分钟",
			"鹈鹕相似度改为纯源码 MOSS/Dolos Winnowing 算法且严格 >90% 才显示：彻底去除配色/图元视觉权重，纯代码归一化滑窗指纹 + Dice 精准捕获模板克隆/缓存复用；≤90% 隐藏噪点百分比仅保留同模型相册对照，并修复顶部相似徽标不同步、手机端对照模式 `<` 箭头遮挡标签与长 SVG 截断兜底",
		},
	},
	{
		Tag: "v0.1.119", Title: "掺水？ v0.1.119", PublishedAt: "2026-12-14T16:00:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.119",
		Items: []string{
			"数字指纹双层防回放升级：SQLite 跨报告指纹回放池索引（连续 ≥150 整数或 ≥120 前缀 100% 吻合即判 fingerprint_replay_pool）叠加随机穿插动态 4 字母锚点陷阱（二次确认 0% 误报，击穿静态回放库与定向分流路由暴露真实底层模型）",
			"新增「鹈鹕骑自行车」内联 SVG 循环动画探针与紧凑 PPT 滑动相册：复用前轮 K 线上下文要求将收盘价总和以车牌/车篮等视觉物件融入画面（防特调/JEV 静态回放），在严格隔离沙箱单卡内聚合本次生成、全站最相似匹配与同模型历史作品（支持左右滑动、双图对照、重播与全屏预览，全 6 语同步）",
			"修复首页「01 连接你的网关」接口地址与 API Key 输入框垂直未对齐问题",
		},
	},
	{
		Tag: "v0.1.118", Title: "掺水？ v0.1.118", PublishedAt: "2026-12-14T15:00:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.118",
		Items: []string{
			"Claude 5+（含 fable-5*）与 GPT 6+ 旗舰模型恢复 20 根 K 线识图能力全额主分权重（weight=15，0–100 计入主分，精读未过不再给满分并触发疑点预警；老代际及其他模型维持识图连通权重 8），已存历史报告同步纠偏",
			"新增识图外挂测量注入（vision_ocr_injection）与暗藏固定随机数/读图壳作弊指令检测（1,000 份线上报告回测 4/4 命中、0 误报），命中即清零板块并直判针对性作假，同步全 6 语与鉴定证书",
		},
	},
	{
		Tag: "v0.1.117", Title: "掺水？ v0.1.117", PublishedAt: "2026-12-14T14:10:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.117",
		Items: []string{
			"全新 8 主题 × 明暗（16 套）编辑仪器色板与可视化色卡面板：拓展玄墨灰/钴蓝仪/青瓷绿/赤陶橙/宣纸金/冰川青/绯檀红/黛青靛，全线通过 WCAG AA 校验；ThemeMenu 升级日/夜/自动三段开关 + 2×4 悬停预览色卡，证书导出同步 8 主题纹章箔色",
			"全站 UI/UX 与交互打磨：修复 SiteOverview/FAQ 未定义变量直角破相与证书弹窗 z-index 倒挂，解除三档方案说明截断并增 ModelPicker 家族快筛/快捷键提交，收敛报告首屏直出 ScoreHero 与点击钻取、历史列表语义色分胶囊+即时筛选，补齐 Docs 复制反馈、Admin GPU 进度条与触屏 hover/按压手感",
		},
	},
	{
		Tag: "v0.1.116", Title: "掺水？ v0.1.116", PublishedAt: "2026-12-14T12:15:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.116",
		Items: []string{
			"修复 DeepSeek 数字指纹强设 reasoning_effort=\"none\" 导致的 5,400 数字失控循环与置信度骤降：对齐 lm-detector 与本地基线（默认不传 reasoning_effort），耗时由 315s 降至 20–45s 且 1214/1017 置信度恢复 90%+",
		},
	},
	{
		Tag: "v0.1.115", Title: "掺水？ v0.1.115", PublishedAt: "2026-12-14T12:00:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.115",
		Items: []string{
			"新增 DeepSeek-V4.1-Flash-1214 官方 60 样本数字指纹基线（5/5 留出 + 跨 OpenAI/Anthropic 10/10 三元组全中，同步更新 deepseek-flash 映射与原厂 system_fingerprint 快照，保留 1017/0910 独立区分旧版通道）",
		},
	},
	{
		Tag: "v0.1.114", Title: "掺水？ v0.1.114", PublishedAt: "2026-12-13T14:25:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.114",
		Items: []string{
			"适配 GPT-6.3-Astra 等编程/风控模型知识库问答拒答：中性化单选题文案并关闭默认高推理档，识别原生 refusal/策略 400 拒答（单题跳过、连拒 3 题早停标记「知识问答被拒（不计分）」且不降级整份报告，全 6 语同步）",
			"修复 /v1/responses 流式直连与重试路径：知识、工具、联网、缓存与预检统一走 stream:true，网关层先同协议流式自愈再降级 chat，避免仅流式 Codex/Astra 通道误判 web=unknown 扣分或知识探针全败",
		},
	},
	{
		Tag: "v0.1.113", Title: "掺水？ v0.1.113", PublishedAt: "2026-12-13T12:20:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.113",
		Items: []string{
			"新增零维护「昨日 BTC/ETH 实时日线四价防联网诱饵」：每日自动同步 Binance UTC + OKX UTC+8 昨日收盘四价，开放式 JSON ±1.5% 精准捕获暗中联网（含 chat 协议，离线拒答 0% 误报，全 6 语展示）",
			"知识截止时间梯补充 2025-08-24 以太坊刷新历史新高头版锚点（24 个单答案锚点，收窄 2025 年夏 52 天空档）",
		},
	},
	{
		Tag: "v0.1.112", Title: "掺水？ v0.1.112", PublishedAt: "2026-12-13T11:55:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.112",
		Items: []string{
			"知识截止日期升级至 22 个 2025–2026 客观单答案锚点与通用二分：填补 2026-02 至 2026-12 盲区、复活 45 天内联网诱饵并新增旗舰型号知识下限降代提示（不扣分，全 6 语展示）",
			"修复 Claude tool_range_hijack 强制 tool_choice 400 导致 92% 跳过的缺陷（自动回退 auto 重试），并剥离 [ent-0.1]/[kiro] 中转标签及 -thinking 后缀恢复数字指纹匹配",
		},
	},
	{
		Tag: "v0.1.111", Title: "掺水？ v0.1.111", PublishedAt: "2026-12-13T11:00:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.111",
		Items: []string{
			"GPT 官方协议对齐 OpenAI OpenAPI 与 openai/codex 规范：区分 1P API 直连与 Codex OAuth 官方网关（新增输入结构/协议枚举硬校验与 7 档 service_tier），并全量按新口径平反历史 GPT 报告（兼容旧证书二维码验真）",
			"首页首屏减噪与交互精修：修复 API Key 记住密钥三行错位为单行对齐、精简 3 档分段预设与统一自定义工具条、零信任本机运行移至首屏下方并补全英文更新日志",
		},
	},
	{
		Tag: "v0.1.110", Title: "掺水？ v0.1.110", PublishedAt: "2026-12-12T17:50:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.110",
		Items: []string{
			"官方鉴定证书 PNG 与扫码溯源验真：一图清晰展示全量能力板块与官方盖章，内置 HMAC-SHA256 签名二维码可扫码溯源核验（报告留存提至 30 天，同步上线 SVG 验真徽章、论坛战报 MD 与双站 PK）",
			"新增 GPT 官方协议保真套件并全面反绕过与安全加固：修补 22 个孤儿指纹、取消行为回退白送满分、删除 IQ 自评、加限流与 15m 硬超时、库内剥离 PNG 瘦身 67%，首页升级 3 档预设与移动端首屏置顶",
		},
	},
	{
		Tag: "v0.1.109", Title: "掺水？ v0.1.109", PublishedAt: "2026-12-12T16:50:00Z", Date: "2026-12-13",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.109",
		Items: []string{
			"修复 Anthropic 官方 1P 两处兼容误伤与 Q6/Q8 正则误杀：补全 does not support 识别、effort/thinking 优先同协议重试（修复 haiku-4-5 联网误降级），以及 parseNum 精准提取 k1+k2=N 避免误抓 k1 下标",
			"评分升级为「渠道真实度 + 模型能力实测」双口径：主分仅计真伪与渠道协议（含识图连通），推理与 20 根 K 线收盘价直接求和独立展示在能力实测副卡，老/轻模型官 Key 不再误扣渠道分",
		},
	},
	{
		Tag: "v0.1.108", Title: "掺水？ v0.1.108", PublishedAt: "2026-12-12T14:42:00Z", Date: "2026-12-12",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.108",
		Items: []string{"修复 GPT 注入探针非流式 429 与缓存抖动：全量切为 stream:true，热重放间隔提至 1200ms 并增 >=1024 二次防抖确认"},
	},
	{
		Tag: "v0.1.107", Title: "掺水？ v0.1.107", PublishedAt: "2026-12-12T14:20:00Z", Date: "2026-12-12",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.107",
		Items: []string{"官方客户端门控兼容：识别 HTTP 200/400/403 Claude Code 与 Codex 客户端限制，支持预检自适应模拟与探针补偿，杜绝误报零 token 作弊", "GPT 1,024 缓存阈值反推注入与多轮守恒 Token 膨胀 v2：GPT 全系新增 1,024 门槛隐藏注入二分检测；Token 膨胀改用 Hi 锚点 + 纯回声守恒 + 分家族标定与隐藏思考免误报"},
	},
	{
		Tag: "v0.1.106", Title: "掺水？ v0.1.106", PublishedAt: "2026-12-08T23:45:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.106",
		Items: []string{"修复上游指纹库大体积截断：同步上限由 16 MiB 提至 64 MiB 并放宽下载超时，恢复自动同步最新 lm-detector 指纹库（新增 8 个模型）"},
	},
	{
		Tag: "v0.1.105", Title: "掺水？ v0.1.105", PublishedAt: "2026-12-08T22:20:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.105",
		Items: []string{"线上巡检全量修复：恢复上游模型库自动同步、修复 AWS Bedrock 坏签 400 截断误扣、修复反作弊注入分回弹与 6 语明细翻译", "检测质量与速度升级：effort 实效与识图预算提升、Claude 编码题拒答自动纯文本回退、tool_use 1..355 双臂并发与 Tier-A 真 0 扣分"},
	},
	{
		Tag: "v0.1.104", Title: "掺水？ v0.1.104", PublishedAt: "2026-12-08T20:05:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.104",
		Items: []string{"反作弊精准分级（零误杀复签渠道）：拆分复签/缓冲特征与主动劫持铁证，新增精确模回绕、跨样本块旋转及同容器 tool_use 1..355 劫持探测", "探针去指纹化与行为指纹修复：清除探针字面标识与双认证头差异、动态化金丝雀，并修复行为指纹全 6 维错位与跨家族误报"},
	},
	{
		Tag: "v0.1.103", Title: "掺水？ v0.1.103", PublishedAt: "2026-12-08T14:30:00Z", Date: "2026-12-08",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.103",
		Items: []string{"Claude 深度体检升级：新增思维链正文篡改绑定、纯数字流式分片真实性、1..355 语义劫持探测与隐藏流式拦截检测", "首页新增实时更新日志时间轴、Claude 深度体检 NEW 引导徽标及桌面端顶部悬浮更新提示"},
	},
	{
		Tag: "v0.1.102", Title: "掺水？ v0.1.102", PublishedAt: "2026-12-07T22:20:03Z", Date: "2026-12-07",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.102",
		Items: []string{"Claude 检测对齐官方文档：修正缓存首写、思考绑定、结构化输出与上下文压缩等 20+ 项口径误差", "修复 API Key 输入框在 Edge/Safari 下出现双小眼睛图标的问题（Issue #6）"},
	},
	{
		Tag: "v0.1.101", Title: "掺水？ v0.1.101", PublishedAt: "2026-12-07T17:10:45Z", Date: "2026-12-07",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.101",
		Items: []string{"全站 SEO / GEO 优化：重构各页面标题、描述与结构化数据，方便直接搜索「中转站检测」「掺水检测站」"},
	},
	{
		Tag: "v0.1.100", Title: "掺水？ v0.1.100", PublishedAt: "2026-12-06T21:46:15Z", Date: "2026-12-06",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.100",
		Items: []string{"Claude 规则校准：Haiku 5.5 缓存首写门槛修正为 512，优化 effort 实效校验、官方文档链接与 max_tokens=0 判定"},
	},
	{
		Tag: "v0.1.99", Title: "掺水？ v0.1.99", PublishedAt: "2026-12-04T04:46:58Z", Date: "2026-12-04",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.99",
		Items: []string{"新增 Kimi KVV 校验：接入官方 Kimi-Vendor-Verifier 合约套件，自动检测参数边界、工具名、正则保真与 Prompt Token 基准"},
	},
	{
		Tag: "v0.1.98", Title: "掺水？ v0.1.98", PublishedAt: "2026-12-03T18:00:10Z", Date: "2026-12-03",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.98",
		Items: []string{"现签 / 复签升级：改为解码签名 protobuf 内嵌时间戳（ch.f21）核验 5 分钟时效，精准抓出历史旧签池复用"},
	},
	{
		Tag: "v0.1.97", Title: "掺水？ v0.1.97", PublishedAt: "2026-12-03T13:53:46Z", Date: "2026-12-03",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.97",
		Items: []string{"全站实时统计：首页与侧边栏新增「今日已检测 / 累计已检测」实时计数（含网页与公共 API 调用）"},
	},
	{
		Tag: "v0.1.96", Title: "掺水？ v0.1.96", PublishedAt: "2026-12-02T20:02:15Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.96",
		Items: []string{"新增 DeepSeek 原厂鉴定：自动验证 Logprobs、官方缓存字段、工具 ID 规范与非法参数严格性，鉴别原厂 Key"},
	},
	{
		Tag: "v0.1.95", Title: "掺水？ v0.1.95", PublishedAt: "2026-12-02T15:18:25Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.95",
		Items: []string{"大额注入防漏判：修复 Claude 巨量可见计费前缀注入被误判为「0 注入」的问题，超额直接扣分"},
	},
	{
		Tag: "v0.1.94", Title: "掺水？ v0.1.94", PublishedAt: "2026-12-02T07:55:37Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.94",
		Items: []string{"Token 用量透明化：提交前动态预估消耗区间，完成后在报告页与历史记录展示实测输入/输出/缓存明细"},
	},
	{
		Tag: "v0.1.93", Title: "掺水？ v0.1.93", PublishedAt: "2026-12-01T15:45:54Z", Date: "2026-12-01",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.93",
		Items: []string{"新增 Token 膨胀检测：三档多轮对话对比估算与上报 usage，识别虚标计费膨胀", "Claude 体检扩容：协议校验扩至 17 项并发、深度体检扩至 10 项（新增结构化输出、effort、上下文清理、PDF 计费）"},
	},
	{
		Tag: "v0.1.92", Title: "掺水？ v0.1.92", PublishedAt: "2026-12-01T08:27:53Z", Date: "2026-12-01",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.92",
		Items: []string{"新增「仅测识图与推理」：支持低用量快速单测 9 道推理题 + 动态 K 线识图，跳过其他探针"},
	},
}

func (s *Server) releases(w http.ResponseWriter, r *http.Request) {
	payload, etag := s.loadReleases(r.Context())
	w.Header().Set("Cache-Control", "public, max-age=60")
	if etag != "" {
		w.Header().Set("ETag", etag)
		if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	reply(w, http.StatusOK, payload)
}

func (s *Server) loadReleases(ctx context.Context) (ReleasesPayload, string) {
	now := time.Now()
	s.releasesMu.Lock()
	cached := s.releasesCache
	if len(cached.payload.Releases) > 0 && now.Sub(cached.fetchedAt) < releasesCacheTTL {
		s.releasesMu.Unlock()
		return cached.payload, cached.etag
	}
	if call := s.releasesCache.inFlight; call != nil {
		s.releasesMu.Unlock()
		select {
		case <-call.done:
			return call.payload, call.etag
		case <-ctx.Done():
			if len(cached.payload.Releases) > 0 {
				return cached.payload, cached.etag
			}
			fallback := ReleasesPayload{
				Source:    "bundled",
				RepoURL:   releasesRepoURL,
				FetchedAt: now.UTC().Format(time.RFC3339),
				Releases:  append([]ReleaseItem(nil), bundledReleases...),
			}
			return fallback, releasesETag(fallback)
		}
	}
	call := &releasesInFlight{done: make(chan struct{})}
	s.releasesCache.inFlight = call
	prevUpstreamETag := cached.upstreamETag
	s.releasesMu.Unlock()

	live, nextUpstreamETag, notModified, err := s.fetchGitHubReleases(ctx, prevUpstreamETag)
	var out ReleasesPayload
	var outETag string

	s.releasesMu.Lock()
	s.releasesCache.inFlight = nil
	switch {
	case err == nil && notModified && cached.hasLive && len(cached.payload.Releases) > 0:
		s.releasesCache.fetchedAt = now
		if nextUpstreamETag != "" {
			s.releasesCache.upstreamETag = nextUpstreamETag
		}
		out, outETag = s.releasesCache.payload, s.releasesCache.etag
	case err == nil && len(live) > 0:
		payload := ReleasesPayload{
			Source:    "github",
			RepoURL:   releasesRepoURL,
			FetchedAt: now.UTC().Format(time.RFC3339),
			Releases:  live,
		}
		etag := releasesETag(payload)
		s.releasesCache.payload = payload
		s.releasesCache.etag = etag
		s.releasesCache.upstreamETag = nextUpstreamETag
		s.releasesCache.fetchedAt = now
		s.releasesCache.hasLive = true
		out, outETag = payload, etag
	case cached.hasLive && len(cached.payload.Releases) > 0:
		// On transient GitHub outage/rate-limit, reuse last good live cache.
		s.releasesCache.fetchedAt = now.Add(-releasesCacheTTL + time.Minute)
		out, outETag = cached.payload, cached.etag
	default:
		fallback := ReleasesPayload{
			Source:    "bundled",
			RepoURL:   releasesRepoURL,
			FetchedAt: now.UTC().Format(time.RFC3339),
			Releases:  append([]ReleaseItem(nil), bundledReleases...),
		}
		etag := releasesETag(fallback)
		s.releasesCache.payload = fallback
		s.releasesCache.etag = etag
		s.releasesCache.fetchedAt = now.Add(-releasesCacheTTL + time.Minute)
		out, outETag = fallback, etag
	}
	call.payload, call.etag = out, outETag
	close(call.done)
	s.releasesMu.Unlock()
	return out, outETag
}

func (s *Server) fetchGitHubReleases(ctx context.Context, prevETag string) ([]ReleaseItem, string, bool, error) {
	endpoint := strings.TrimSpace(s.opts.ReleasesURL)
	if endpoint == "" {
		endpoint = defaultReleasesAPIURL
	}
	callCtx, cancel := context.WithTimeout(ctx, releasesFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "chanshui-dev/releases-feed")
	if prevETag != "" {
		req.Header.Set("If-None-Match", prevETag)
	}
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{Timeout: releasesFetchTimeout}
	if s.opts.HTTP != nil {
		client = s.opts.HTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()
	nextETag := strings.TrimSpace(resp.Header.Get("ETag"))
	if resp.StatusCode == http.StatusNotModified {
		return nil, nextETag, true, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", false, &httpStatusError{status: resp.StatusCode}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, "", false, err
	}
	var gh []struct {
		TagName     string `json:"tag_name"`
		Name        string `json:"name"`
		Body        string `json:"body"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(raw, &gh); err != nil {
		return nil, "", false, err
	}
	out := make([]ReleaseItem, 0, len(gh))
	for _, rel := range gh {
		if rel.Draft || strings.TrimSpace(rel.TagName) == "" {
			continue
		}
		items := parseReleaseBullets(rel.Body)
		if len(items) == 0 {
			continue
		}
		date := releaseDateCST(rel.PublishedAt)
		url := strings.TrimSpace(rel.HTMLURL)
		if url == "" {
			url = releasesRepoURL + "/tag/" + rel.TagName
		}
		title := strings.TrimSpace(rel.Name)
		if title == "" {
			title = rel.TagName
		}
		out = append(out, ReleaseItem{
			Tag:         rel.TagName,
			Title:       title,
			PublishedAt: rel.PublishedAt,
			Date:        date,
			URL:         url,
			Items:       items,
		})
		if len(out) >= 15 {
			break
		}
	}
	return out, nextETag, false, nil
}

func releaseDateCST(publishedAt string) string {
	if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(publishedAt)); err == nil {
		return ts.In(releasesCSTZone).Format("2006-01-02")
	}
	if len(publishedAt) >= 10 {
		return publishedAt[:10]
	}
	return ""
}

type httpStatusError struct{ status int }

func (e *httpStatusError) Error() string { return http.StatusText(e.status) }

// parseReleaseBullets extracts up to 3 concise top-level bullet items from a
// GitHub release Markdown body so long technical prose stays crisp in a small
// homepage widget.
func parseReleaseBullets(body string) []string {
	var items []string
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(raw, "  ") || strings.HasPrefix(raw, "\t") {
			// Skip nested implementation sub-bullets to keep the timeline compact.
			continue
		}
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ">") || strings.HasPrefix(line, "```") {
			continue
		}
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(line[2:])
		} else if len(items) > 0 {
			continue
		}
		line = cleanReleaseMarkdown(line)
		if line == "" {
			continue
		}
		items = append(items, clipRunes(line, 110))
		if len(items) >= 3 {
			break
		}
	}
	return items
}

func cleanReleaseMarkdown(s string) string {
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdBoldRe.ReplaceAllString(s, "$1")
	s = mdCodeRe.ReplaceAllString(s, "$1")
	s = strings.TrimSpace(s)
	s = strings.TrimRight(s, "：:")
	return strings.TrimSpace(s)
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

func releasesETag(p ReleasesPayload) string {
	b, err := json.Marshal(p.Releases)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:8]) + `"`
}
