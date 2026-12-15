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
		Tag: "v0.1.123", Title: "掺水？ v0.1.123", PublishedAt: "2026-12-15T00:45:00Z", Date: "2026-12-15",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.123",
		Items: []string{
			"封堵动态陷阱混池、跨类组合与截断漏网漏洞，提升工具劫持探测预算",
		},
	},
	{
		Tag: "v0.1.122", Title: "掺水？ v0.1.122", PublishedAt: "2026-12-14T21:10:00Z", Date: "2026-12-15",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.122",
		Items: []string{
			"升级反劫持多态动态陷阱与拼接篡改拦截，校准多模型误判",
			"支持 cURL 粘贴解析、仅重试失败项、疑点直达与历史分页",
		},
	},
	{
		Tag: "v0.1.121", Title: "掺水？ v0.1.121", PublishedAt: "2026-12-14T17:40:00Z", Date: "2026-12-15",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.121",
		Items: []string{"精简首页更新日志展示，简明扼要一目了然"},
	},
	{
		Tag: "v0.1.120", Title: "掺水？ v0.1.120", PublishedAt: "2026-12-14T17:20:00Z", Date: "2026-12-15",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.120",
		Items: []string{
			"鹈鹕画图改为可选开关（默认关闭）",
			"代码相似度改用纯源码比对，>90% 才显示",
		},
	},
	{
		Tag: "v0.1.119", Title: "掺水？ v0.1.119", PublishedAt: "2026-12-14T16:00:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.119",
		Items: []string{
			"数字指纹升级跨报告查重与动态陷阱",
			"新增鹈鹕骑车动画相册；修复首页输入框对齐",
		},
	},
	{
		Tag: "v0.1.118", Title: "掺水？ v0.1.118", PublishedAt: "2026-12-14T15:00:00Z", Date: "2026-12-14",
		URL: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.118",
		Items: []string{
			"Claude 5+ / GPT 6+ 恢复 K 线识图主分权重",
			"新增识图外挂与暗藏作弊指令检测",
		},
	},
	{
		Tag: "v0.1.117", Title: "掺水？ v0.1.117", PublishedAt: "2026-12-14T14:10:00Z", Date: "2026-12-14",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.117",
		Items: []string{"新增 8 套明暗主题色板与全站交互优化"},
	},
	{
		Tag: "v0.1.116", Title: "掺水？ v0.1.116", PublishedAt: "2026-12-14T12:15:00Z", Date: "2026-12-14",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.116",
		Items: []string{"修复 DeepSeek 指纹超时循环，耗时降至 20s 内"},
	},
	{
		Tag: "v0.1.115", Title: "掺水？ v0.1.115", PublishedAt: "2026-12-14T12:00:00Z", Date: "2026-12-14",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.115",
		Items: []string{"新增 DeepSeek-V4.1-Flash-1214 官方指纹"},
	},
	{
		Tag: "v0.1.114", Title: "掺水？ v0.1.114", PublishedAt: "2026-12-13T14:25:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.114",
		Items: []string{"适配 GPT-6.3-Astra 知识拒答与纯流式通道"},
	},
	{
		Tag: "v0.1.113", Title: "掺水？ v0.1.113", PublishedAt: "2026-12-13T12:20:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.113",
		Items: []string{"新增昨日 BTC/ETH 行情防暗中联网诱饵"},
	},
	{
		Tag: "v0.1.112", Title: "掺水？ v0.1.112", PublishedAt: "2026-12-13T11:55:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.112",
		Items: []string{"知识截止题库扩至 2026 年底；修复标签型号识别"},
	},
	{
		Tag: "v0.1.111", Title: "掺水？ v0.1.111", PublishedAt: "2026-12-13T11:00:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.111",
		Items: []string{"GPT 官方协议对齐 OpenAI / Codex 并平反旧报告"},
	},
	{
		Tag: "v0.1.110", Title: "掺水？ v0.1.110", PublishedAt: "2026-12-12T17:50:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.110",
		Items: []string{"上线防伪鉴定证书 PNG 与扫码验真（留存 30 天）"},
	},
	{
		Tag: "v0.1.109", Title: "掺水？ v0.1.109", PublishedAt: "2026-12-12T16:50:00Z", Date: "2026-12-13",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.109",
		Items: []string{"拆分为「渠道真实度 + 模型能力实测」双口径"},
	},
	{
		Tag: "v0.1.108", Title: "掺水？ v0.1.108", PublishedAt: "2026-12-12T14:42:00Z", Date: "2026-12-12",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.108",
		Items: []string{"修复 GPT 注入检测非流式限流与缓存抖动"},
	},
	{
		Tag: "v0.1.107", Title: "掺水？ v0.1.107", PublishedAt: "2026-12-12T14:20:00Z", Date: "2026-12-12",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.107",
		Items: []string{"兼容 Claude Code / Codex 客户端门控与 GPT 缓存注入"},
	},
	{
		Tag: "v0.1.106", Title: "掺水？ v0.1.106", PublishedAt: "2026-12-08T23:45:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.106",
		Items: []string{"修复上游模型指纹库同步截断"},
	},
	{
		Tag: "v0.1.105", Title: "掺水？ v0.1.105", PublishedAt: "2026-12-08T22:20:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.105",
		Items: []string{"优化思维链/工具检测速度并补齐 6 语译文"},
	},
	{
		Tag: "v0.1.104", Title: "掺水？ v0.1.104", PublishedAt: "2026-12-08T20:05:00Z", Date: "2026-12-09",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.104",
		Items: []string{"反作弊分级防误杀复签，新增跨样本回放检测"},
	},
	{
		Tag: "v0.1.103", Title: "掺水？ v0.1.103", PublishedAt: "2026-12-08T14:30:00Z", Date: "2026-12-08",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.103",
		Items: []string{"Claude 深度体检升级；首页新增更新日志"},
	},
	{
		Tag: "v0.1.102", Title: "掺水？ v0.1.102", PublishedAt: "2026-12-07T22:20:03Z", Date: "2026-12-07",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.102",
		Items: []string{"Claude 规则对齐官方文档；修复双小眼睛"},
	},
	{
		Tag: "v0.1.101", Title: "掺水？ v0.1.101", PublishedAt: "2026-12-07T17:10:45Z", Date: "2026-12-07",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.101",
		Items: []string{"全站 SEO 优化"},
	},
	{
		Tag: "v0.1.100", Title: "掺水？ v0.1.100", PublishedAt: "2026-12-06T21:46:15Z", Date: "2026-12-06",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.100",
		Items: []string{"校准 Haiku 5.5 缓存门槛与 effort 校验"},
	},
	{
		Tag: "v0.1.99", Title: "掺水？ v0.1.99", PublishedAt: "2026-12-04T04:46:58Z", Date: "2026-12-04",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.99",
		Items: []string{"新增 Kimi KVV 官方合规校验"},
	},
	{
		Tag: "v0.1.98", Title: "掺水？ v0.1.98", PublishedAt: "2026-12-03T18:00:10Z", Date: "2026-12-03",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.98",
		Items: []string{"现签/复签升级为时间戳核验，抓旧签复用"},
	},
	{
		Tag: "v0.1.97", Title: "掺水？ v0.1.97", PublishedAt: "2026-12-03T13:53:46Z", Date: "2026-12-03",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.97",
		Items: []string{"新增全站今日/累计检测实时统计"},
	},
	{
		Tag: "v0.1.96", Title: "掺水？ v0.1.96", PublishedAt: "2026-12-02T20:02:15Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.96",
		Items: []string{"新增 DeepSeek 原厂 Key 鉴定"},
	},
	{
		Tag: "v0.1.95", Title: "掺水？ v0.1.95", PublishedAt: "2026-12-02T15:18:25Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.95",
		Items: []string{"修复 Claude 大额可见前缀注入漏判"},
	},
	{
		Tag: "v0.1.94", Title: "掺水？ v0.1.94", PublishedAt: "2026-12-02T07:55:37Z", Date: "2026-12-02",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.94",
		Items: []string{"新增检测前 Token 预估与实测明细"},
	},
	{
		Tag: "v0.1.93", Title: "掺水？ v0.1.93", PublishedAt: "2026-12-01T15:45:54Z", Date: "2026-12-01",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.93",
		Items: []string{"新增 Token 膨胀检测与 Claude 深度体检扩容"},
	},
	{
		Tag: "v0.1.92", Title: "掺水？ v0.1.92", PublishedAt: "2026-12-01T08:27:53Z", Date: "2026-12-01",
		URL:   "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.92",
		Items: []string{"新增「仅测识图与推理」快速模式"},
	},
}

func curatedReleaseItems(tag string) []string {
	for _, item := range bundledReleases {
		if item.Tag == tag && len(item.Items) > 0 {
			return append([]string(nil), item.Items...)
		}
	}
	return nil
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
		var items []string
		if strings.TrimSpace(s.opts.ReleasesURL) == "" {
			items = curatedReleaseItems(rel.TagName)
		}
		if len(items) == 0 {
			items = parseReleaseBullets(rel.Body)
		}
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

// parseReleaseBullets extracts up to 2 crisp headline bullets from a GitHub
// release Markdown body so long technical release notes stay scannable in the
// compact homepage widget.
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
		line = compactReleaseLine(cleanReleaseMarkdown(line))
		if line == "" {
			continue
		}
		items = append(items, clipRunes(line, 40))
		if len(items) >= 2 {
			break
		}
	}
	return items
}

func compactReleaseLine(s string) string {
	if len([]rune(s)) <= 36 {
		return s
	}
	for _, sep := range []string{"：", ": "} {
		if idx := strings.Index(s, sep); idx > 0 {
			head := strings.TrimSpace(s[:idx])
			if r := len([]rune(head)); r >= 6 && r <= 36 {
				return head
			}
		}
	}
	return s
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
