"use client";
import { useEffect, useState } from "react";
import { getReleases, ReleaseItem } from "@/lib/api";

const REFRESH_MS = 5 * 60 * 1000;

export const FALLBACK_RELEASES: ReleaseItem[] = [
  {
    tag: "v0.1.120",
    title: "掺水？ v0.1.120",
    published_at: "2026-12-14T17:20:00Z",
    date: "2026-12-15",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.120",
    items: [
      "鹈鹕骑车画图改为按需开启（默认关闭）：自定义选项新增开关（pelican:true，兼容三档方案及公共 API），常规检测不再强制额外耗时 1–3 分钟",
      "鹈鹕相似度改为纯源码 MOSS/Dolos Winnowing 算法且严格 >90% 才显示：彻底去除配色/图元视觉权重，纯代码归一化滑窗指纹 + Dice 精准捕获模板克隆/缓存复用；≤90% 隐藏噪点百分比仅保留同模型相册对照，并修复顶部相似徽标不同步、手机端对照模式 `<` 箭头遮挡标签与长 SVG 截断兜底",
    ],
  },
  {
    tag: "v0.1.119",
    title: "掺水？ v0.1.119",
    published_at: "2026-12-14T16:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.119",
    items: [
      "数字指纹双层防回放升级：SQLite 跨报告指纹回放池索引（连续 ≥150 整数或 ≥120 前缀 100% 吻合即判 fingerprint_replay_pool）叠加随机穿插动态 4 字母锚点陷阱（二次确认 0% 误报，击穿静态回放库与定向分流路由暴露真实底层模型）",
      "新增「鹈鹕骑自行车」内联 SVG 循环动画探针与紧凑 PPT 滑动相册：复用前轮 K 线上下文要求将收盘价总和以车牌/车篮等视觉物件融入画面（防特调/JEV 静态回放），在严格隔离沙箱单卡内聚合本次生成、全站最相似匹配与同模型历史作品（支持左右滑动、双图对照、重播与全屏预览，全 6 语同步）",
      "修复首页「01 连接你的网关」接口地址与 API Key 输入框垂直未对齐问题",
    ],
  },
  {
    tag: "v0.1.118",
    title: "掺水？ v0.1.118",
    published_at: "2026-12-14T15:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.118",
    items: [
      "Claude 5+（含 fable-5*）与 GPT 6+ 旗舰模型恢复 20 根 K 线识图能力全额主分权重（weight=15，0–100 计入主分，精读未过不再给满分并触发疑点预警；老代际及其他模型维持识图连通权重 8），已存历史报告同步纠偏",
      "新增识图外挂测量注入（vision_ocr_injection）与暗藏固定随机数/读图壳作弊指令检测（1,000 份线上报告回测 4/4 命中、0 误报），命中即清零板块并直判针对性作假，同步全 6 语与鉴定证书",
    ],
  },
  {
    tag: "v0.1.117",
    title: "掺水？ v0.1.117",
    published_at: "2026-12-14T14:10:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.117",
    items: [
      "全新 8 主题 × 明暗（16 套）编辑仪器色板与可视化色卡面板：拓展玄墨灰/钴蓝仪/青瓷绿/赤陶橙/宣纸金/冰川青/绯檀红/黛青靛，全线通过 WCAG AA 校验；ThemeMenu 升级日/夜/自动三段开关 + 2×4 悬停预览色卡，证书导出同步 8 主题纹章箔色",
      "全站 UI/UX 与交互打磨：修复 SiteOverview/FAQ 未定义变量直角破相与证书弹窗 z-index 倒挂，解除三档方案说明截断并增 ModelPicker 家族快筛/快捷键提交，收敛报告首屏直出 ScoreHero 与点击钻取、历史列表语义色分胶囊+即时筛选，补齐 Docs 复制反馈、Admin GPU 进度条与触屏 hover/按压手感",
    ],
  },
  {
    tag: "v0.1.116",
    title: "掺水？ v0.1.116",
    published_at: "2026-12-14T12:15:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.116",
    items: [
      "修复 DeepSeek 数字指纹强设 reasoning_effort=\"none\" 导致的 5,400 数字失控循环与置信度骤降：对齐 lm-detector 与本地基线（默认不传 reasoning_effort），耗时由 315s 降至 20–45s 且 1214/1017 置信度恢复 90%+",
    ],
  },
  {
    tag: "v0.1.115",
    title: "掺水？ v0.1.115",
    published_at: "2026-12-14T12:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.115",
    items: [
      "新增 DeepSeek-V4.1-Flash-1214 官方 60 样本数字指纹基线（5/5 留出 + 跨 OpenAI/Anthropic 10/10 三元组全中，同步更新 deepseek-flash 映射与原厂 system_fingerprint 快照，保留 1017/0910 独立区分旧版通道）",
    ],
  },
  {
    tag: "v0.1.114",
    title: "掺水？ v0.1.114",
    published_at: "2026-12-13T14:25:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.114",
    items: [
      "适配 GPT-6.3-Astra 等编程/风控模型知识库问答拒答：中性化单选题文案并关闭默认高推理档，识别原生 refusal/策略 400 拒答（单题跳过、连拒 3 题早停标记「知识问答被拒（不计分）」且不降级整份报告，全 6 语同步）",
      "修复 /v1/responses 流式直连与重试路径：知识、工具、联网、缓存与预检统一走 stream:true，网关层先同协议流式自愈再降级 chat，避免仅流式 Codex/Astra 通道误判 web=unknown 扣分或知识探针全败",
    ],
  },
  {
    tag: "v0.1.113",
    title: "掺水？ v0.1.113",
    published_at: "2026-12-13T12:20:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.113",
    items: [
      "新增零维护「昨日 BTC/ETH 实时日线四价防联网诱饵」：每日自动同步 Binance UTC + OKX UTC+8 昨日收盘四价，开放式 JSON ±1.5% 精准捕获暗中联网（含 chat 协议，离线拒答 0% 误报，全 6 语展示）",
      "知识截止时间梯补充 2025-08-24 以太坊刷新历史新高头版锚点（24 个单答案锚点，收窄 2025 年夏 52 天空档）",
    ],
  },
  {
    tag: "v0.1.112",
    title: "掺水？ v0.1.112",
    published_at: "2026-12-13T11:55:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.112",
    items: [
      "知识截止日期升级至 22 个 2025–2026 客观单答案锚点与通用二分：填补 2026-02 至 2026-12 盲区、复活 45 天内联网诱饵并新增旗舰型号知识下限降代提示（不扣分，全 6 语展示）",
      "修复 Claude tool_range_hijack 强制 tool_choice 400 导致 92% 跳过的缺陷（自动回退 auto 重试），并剥离 [ent-0.1]/[kiro] 中转标签及 -thinking 后缀恢复数字指纹匹配",
    ],
  },
  {
    tag: "v0.1.111",
    title: "掺水？ v0.1.111",
    published_at: "2026-12-13T11:00:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.111",
    items: [
      "GPT 官方协议对齐 OpenAI OpenAPI 与 openai/codex 规范：区分 1P API 直连与 Codex OAuth 官方网关（新增输入结构/协议枚举硬校验与 7 档 service_tier），并全量按新口径平反历史 GPT 报告（兼容旧证书二维码验真）",
      "首页首屏减噪与交互精修：修复 API Key 记住密钥三行错位为单行对齐、精简 3 档分段预设与统一自定义工具条、零信任本机运行移至首屏下方并补全英文更新日志",
    ],
  },
  {
    tag: "v0.1.110",
    title: "掺水？ v0.1.110",
    published_at: "2026-12-12T17:50:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.110",
    items: [
      "官方鉴定证书 PNG 与扫码溯源验真：一图清晰展示全量能力板块与官方盖章，内置 HMAC-SHA256 签名二维码可扫码溯源核验（报告留存提至 30 天，同步上线 SVG 验真徽章、论坛战报 MD 与双站 PK）",
      "新增 GPT 官方协议保真套件并全面反绕过与安全加固：修补 22 个孤儿指纹、取消行为回退白送满分、删除 IQ 自评、加限流与 15m 硬超时、库内剥离 PNG 瘦身 67%，首页升级 3 档预设与移动端首屏置顶",
    ],
  },
  {
    tag: "v0.1.109",
    title: "掺水？ v0.1.109",
    published_at: "2026-12-12T16:50:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.109",
    items: [
      "修复 Anthropic 官方 1P 两处兼容误伤与 Q6/Q8 正则误杀：补全 does not support 识别、effort/thinking 优先同协议重试（修复 haiku-4-5 联网误降级），以及 parseNum 精准提取 k1+k2=N 避免误抓 k1 下标",
      "评分升级为「渠道真实度 + 模型能力实测」双口径：主分仅计真伪与渠道协议（含识图连通），推理与 20 根 K 线收盘价直接求和独立展示在能力实测副卡，老/轻模型官 Key 不再误扣渠道分",
    ],
  },
  {
    tag: "v0.1.108",
    title: "掺水？ v0.1.108",
    published_at: "2026-12-12T14:42:00Z",
    date: "2026-12-12",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.108",
    items: [
      "修复 GPT 注入探针非流式 429 与缓存抖动：全量切为 stream:true，热重放间隔提至 1200ms 并增 >=1024 二次防抖确认",
    ],
  },
  {
    tag: "v0.1.107",
    title: "掺水？ v0.1.107",
    published_at: "2026-12-12T14:20:00Z",
    date: "2026-12-12",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.107",
    items: [
      "官方客户端门控兼容：识别 HTTP 200/400/403 Claude Code 与 Codex 客户端限制，支持预检自适应模拟与探针补偿，杜绝误报零 token 作弊",
      "GPT 1,024 缓存阈值反推注入与多轮守恒 Token 膨胀 v2：GPT 全系新增 1,024 门槛隐藏注入二分检测；Token 膨胀改用 Hi 锚点 + 纯回声守恒 + 分家族标定与隐藏思考免误报",
    ],
  },
  {
    tag: "v0.1.106",
    title: "掺水？ v0.1.106",
    published_at: "2026-12-08T23:45:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.106",
    items: [
      "修复上游指纹库大体积截断：同步上限由 16 MiB 提至 64 MiB 并放宽下载超时，恢复自动同步最新 lm-detector 指纹库（新增 8 个模型）",
    ],
  },
  {
    tag: "v0.1.105",
    title: "掺水？ v0.1.105",
    published_at: "2026-12-08T22:20:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.105",
    items: [
      "线上巡检全量修复：恢复上游模型库自动同步、修复 AWS Bedrock 坏签 400 截断误扣、修复反作弊注入分回弹与 6 语明细翻译",
      "检测质量与速度升级：effort 实效与识图预算提升、Claude 编码题拒答自动纯文本回退、tool_use 1..355 双臂并发与 Tier-A 真 0 扣分",
    ],
  },
  {
    tag: "v0.1.104",
    title: "掺水？ v0.1.104",
    published_at: "2026-12-08T20:05:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.104",
    items: [
      "反作弊精准分级（零误杀复签渠道）：拆分复签/缓冲特征与主动劫持铁证，新增精确模回绕、跨样本块旋转及同容器 tool_use 1..355 劫持探测",
      "探针去指纹化与行为指纹修复：清除探针字面标识与双认证头差异、动态化金丝雀，并修复行为指纹全 6 维错位与跨家族误报",
    ],
  },
  {
    tag: "v0.1.103",
    title: "掺水？ v0.1.103",
    published_at: "2026-12-08T14:30:00Z",
    date: "2026-12-08",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.103",
    items: [
      "Claude 深度体检升级：新增思维链正文篡改绑定、纯数字流式分片真实性、1..355 语义劫持探测与隐藏流式拦截检测",
      "首页新增实时更新日志时间轴、Claude 深度体检 NEW 引导徽标及桌面端顶部悬浮更新提示",
    ],
  },
  {
    tag: "v0.1.102",
    title: "掺水？ v0.1.102",
    published_at: "2026-12-07T22:20:03Z",
    date: "2026-12-07",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.102",
    items: [
      "Claude 检测对齐官方文档：修正缓存首写、思考绑定、结构化输出与上下文压缩等 20+ 项口径误差",
      "修复 API Key 输入框在 Edge/Safari 下出现双小眼睛图标的问题（Issue #6）",
    ],
  },
  {
    tag: "v0.1.101",
    title: "掺水？ v0.1.101",
    published_at: "2026-12-07T17:10:45Z",
    date: "2026-12-07",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.101",
    items: [
      "全站 SEO / GEO 优化：重构各页面标题、描述与结构化数据，方便直接搜索「中转站检测」「掺水检测站」",
    ],
  },
  {
    tag: "v0.1.100",
    title: "掺水？ v0.1.100",
    published_at: "2026-12-06T21:46:15Z",
    date: "2026-12-06",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.100",
    items: [
      "Claude 规则校准：Haiku 5.5 缓存首写门槛修正为 512，优化 effort 实效校验、官方文档链接与 max_tokens=0 判定",
    ],
  },
  {
    tag: "v0.1.99",
    title: "掺水？ v0.1.99",
    published_at: "2026-12-04T04:46:58Z",
    date: "2026-12-04",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.99",
    items: [
      "新增 Kimi KVV 校验：接入官方 Kimi-Vendor-Verifier 合约套件，自动检测参数边界、工具名、正则保真与 Prompt Token 基准",
    ],
  },
  {
    tag: "v0.1.98",
    title: "掺水？ v0.1.98",
    published_at: "2026-12-03T18:00:10Z",
    date: "2026-12-04",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.98",
    items: [
      "现签 / 复签升级：改为解码签名 protobuf 内嵌时间戳（ch.f21）核验 5 分钟时效，精准抓出历史旧签池复用",
    ],
  },
  {
    tag: "v0.1.97",
    title: "掺水？ v0.1.97",
    published_at: "2026-12-03T13:53:46Z",
    date: "2026-12-03",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.97",
    items: [
      "全站实时统计：首页与侧边栏新增「今日已检测 / 累计已检测」实时计数（含网页与公共 API 调用）",
    ],
  },
  {
    tag: "v0.1.96",
    title: "掺水？ v0.1.96",
    published_at: "2026-12-02T20:02:15Z",
    date: "2026-12-02",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.96",
    items: [
      "新增 DeepSeek 原厂鉴定：自动验证 Logprobs、官方缓存字段、工具 ID 规范与非法参数严格性，鉴别原厂 Key",
    ],
  },
];

export function parseReleases(raw: unknown): ReleaseItem[] | null {
  if (!raw || typeof raw !== "object") return null;
  const list = (raw as { releases?: unknown }).releases;
  if (!Array.isArray(list) || list.length === 0) return null;
  const out: ReleaseItem[] = [];
  for (const row of list) {
    if (!row || typeof row !== "object") continue;
    const r = row as Record<string, unknown>;
    const tag = typeof r.tag === "string" ? r.tag.trim() : "";
    const items = Array.isArray(r.items)
      ? r.items.filter((x): x is string => typeof x === "string" && x.trim().length > 0)
      : [];
    if (!tag || items.length === 0) continue;
    out.push({
      tag,
      title: typeof r.title === "string" && r.title.trim() ? r.title.trim() : tag,
      published_at: typeof r.published_at === "string" ? r.published_at : "",
      date: typeof r.date === "string" ? r.date : "",
      url:
        typeof r.url === "string" && r.url.startsWith("https://")
          ? r.url
          : `https://github.com/kiss-kedaya/chanshui/releases/tag/${encodeURIComponent(tag)}`,
      items,
    });
  }
  return out.length > 0 ? out : null;
}

export function formatShortReleaseDate(date: string): string {
  const m = date.match(/^\d{4}-(\d{2}-\d{2})$/);
  return m ? m[1] : date;
}

const EN_RELEASE_SUMMARIES: Record<string, string[]> = {
  "v0.1.120": [
    "Made Pelican SVG animation opt-in (default OFF across Standard, Deep & Public API): added an explicit toggle in Advanced Custom Options (pelican:true, works with Fast/Standard/Deep) so routine audits no longer spend an extra 1-3 minutes drawing SVG",
    "Replaced Pelican visual heuristics with pure-code MOSS/Dolos Winnowing similarity (k=11, w=20, boilerplate-stripped Dice) gated strictly at >90%: hides noisy sub-90% percentages while keeping same-model peers for visual browsing, syncs the header badge with live gallery, moves Compare-mode nav arrows into the toolbar on mobile, and salvages truncated <svg outputs",
  ],
  "v0.1.119": [
    "Two-layer anti-fingerprint-replay upgrade: SQLite cross-report numeric replay-pool index (>=150 consecutive integers or 100% prefix >=120 flags fingerprint_replay_pool) paired with an interleaved 4-letter dynamic-anchor trap (2-shot confirmation, 0% FP) that exposes static banks and split-routed cheaper models",
    "Added animated inline-SVG pelican-on-a-bicycle probe & compact PPT slide deck: reuses Turn 1 K-line vision context to require visually integrating the closing-price sum (plate/basket) against JEV/template spoofing, aggregating this run, closest sitewide match & same-model peers inside one opaque-sandbox frame (swipe, A/B compare, replay & fullscreen across all 6 locales)",
    "Fixed vertical misalignment between the API Base URL and API Key inputs on the homepage connection card",
  ],
  "v0.1.118": [
    "Restored full 20-bar K-line vision accuracy weight (weight 15, 0-100) into the main channel score for flagship Claude 5+ (incl. fable-5*) and GPT 6+ models (failing precision reading drops points & flags caution; legacy/other models keep connectivity-only weight 8), with automatic saved-report reconciliation",
    "Added automatic vision OCR measurement-injection and hidden fixed-random-list / image-file-tool anti-cheat detectors (backtested 4/4 true positives, 0 false positives across 1,000 live reports), zeroing affected sections and flagging targeted cheating across all 6 locales & certificates",
  ],
  "v0.1.117": [
    "Redesigned & expanded 8 Light/Dark editorial instrument themes (16 WCAG AA palettes: Obsidian, Cobalt Lab, Celadon, Burnt Copper, Archival Brass, Nordic Fjord, Rosewood, Prussian Ink) with upgraded Light/Dark/System ThemeMenu 2x4 hover-preview swatches & 8-theme certificate foil accents",
    "Full-site UI/UX & interaction overhaul: fixed broken SiteOverview/FAQ CSS vars and modal z-index stacking, untruncated preset descriptions, added ModelPicker family pills & Cmd/Ctrl+Enter submit, compacted report header with clickable ScoreHero drilldown & History semantic score pills/live filter, plus Docs copy check icons, Admin GPU scaleX progress & tactile hover/press guards",
  ],
  "v0.1.116": [
    "Fixed DeepSeek numeric fingerprint forcing reasoning_effort=\"none\" which triggered 5,400-number runaway loops and dropped attribution confidence to ~50%: aligns probes with upstream lm-detector & local baselines, cutting audit latency from 315s to 20-45s and restoring 90%+ confidence on 1214 & 1017",
  ],
  "v0.1.115": [
    "Added 60-sample official DeepSeek-V4.1-Flash-1214 numeric fingerprint baseline (5/5 holdout + 10/10 cross-protocol OpenAI/Anthropic triples matched), updated deepseek-flash alias & official system_fingerprint snapshot while retaining 1017/0910 baselines to spot stale relays",
  ],
  "v0.1.114": [
    "Adapted knowledge-cutoff audit for GPT-6.3-Astra and strict-policy / coding-only models: neutralized quiz phrasing, suppressed default high reasoning effort, and added native refusal / policy-400 detection (skips single refused anchors, bails out after 3 consecutive refusals as unscored refused without downgrading the report, 6-locale UI & certificate)",
    "Fixed /v1/responses streaming across knowledge, tools, web search, cache, and preflight probes plus same-protocol stream:true recovery on stream-only & redacted-400 relays before chat fallback (prevents false web=unknown deductions and 10/10 knowledge failures)",
  ],
  "v0.1.113": [
    "Added zero-maintenance T-1 live BTC/ETH 4-price anti-web-cheat bait: auto-syncs Binance UTC & OKX UTC+8 closed daily highs/lows and uses open-ended JSON (±1.5% union match) to catch covert web search even over chat protocol (0% FP on honest abstention, 6-locale UI)",
    "Added 2025-08-24 ETH all-time-high headline milestone anchor to the knowledge-cutoff ladder (24 single-answer anchors, closing the 52-day summer 2025 gap)",
  ],
  "v0.1.112": [
    "Knowledge cutoff upgraded to 22 verified 2025-2026 single-answer anchors with generic binary search: fills the Feb-Dec 2026 blindspot, revives the 45-day live-web bait, and adds non-scoring baseline downgrade hints across all 6 locales",
    "Fixed Claude tool_range_hijack 92% skip rate on forced tool_choice HTTP 400 (auto-retries with tool_choice=auto), and stripped [relay] bracket tags and -thinking suffixes for numeric fingerprint matching",
  ],
  "v0.1.111": [
    "Aligned GPT Official Protocol audit with OpenAI OpenAPI & openai/codex specs: distinguishes 1P API direct vs. Codex OAuth gateways (structural input/protocol enum checks + 7 service_tier values) and retroactively reconciles historical GPT reports with dual-signature QR compatibility",
    "Home first-fold decluttering & UI polish: fixed 3-line API Key remember-checkbox layout into a single horizontal bar, refined compact 3-column segmented presets & unified custom options strip, relocated local-run Docker box below the fold & localized release notes",
  ],
  "v0.1.110": [
    "Official PNG audit certificate & QR verification: full capability summary with official stamp and HMAC-SHA256 signed QR (30-day retention, SVG verify badge, forum Markdown & side-by-side PK)",
    "Added GPT official protocol fidelity suite & anti-bypass hardening: fixed 22 orphan fingerprints, removed behavioral fallback inflation & IQ self-grading, added rate limits, 15m hard timeout, 3 presets & mobile first-fold form",
  ],
  "v0.1.109": [
    "Fixed Anthropic 1P compatibility false positives & Q6/Q8 regex parsing: added unsupported-feature detection, same-protocol effort/thinking retry & exact k1+k2=N extraction",
    "Split scoring into Channel Authenticity + Model Capability tracks: main score measures channel integrity only, while reasoning & 20-bar K-line vision display separately without penalizing older official keys",
  ],
  "v0.1.108": [
    "Fixed GPT cache-threshold injection probe: switched to stream:true to avoid non-stream 429 blocks, widened warm-read delay to 1200ms & added confirmation retry above 1,024 tokens",
  ],
  "v0.1.107": [
    "Adaptive official client gate support: detects HTTP 200/400/403 Claude Code & Codex client gates with one-shot mimic retry, probe compensation & zero false replay anti-cheat",
    "GPT 1,024-token cache-threshold injection & multi-turn conservation Token Inflation v2: binary-searches hidden GPT prefixes via 1,024 caching; Hi-anchor echo conservation with hidden-reasoning tolerance",
  ],
  "v0.1.106": [
    "Fixed upstream fingerprint bank 16 MiB truncation: raised sync limit to 64 MiB & widened download timeout, restoring auto-sync for the latest lm-detector bank (+8 models)",
  ],
  "v0.1.105": [
    "Production audit overhaul: restored upstream model bank sync, fixed AWS Bedrock 400 truncation, fixed anti-cheat score bounce-back & full 6-locale detail i18n",
    "Speed & accuracy upgrades: bumped effort/vision budgets, auto-fallback to decoded IQ prompt on refusal, concurrent tool_use 1..355 probe & true 0-deduction Tier-A checks",
  ],
  "v0.1.104": [
    "Tiered anti-cheat (0% FP on re-signed channels): separated re-signing/buffering notices from active hijacking, adding cyclic wrap, block-rotation & paired tool_use 1..355 hijack checks",
    "Probe de-fingerprinting & behavioral fix: removed literal probe tags/dual-header tells, dynamicized canaries & fixed all 6 behavioral dimensions",
  ],
  "v0.1.103": [
    "Claude deep audit upgraded: thinking-text binding, SSE chunk integrity, 1..355 hijack & hidden guardrail checks",
    "Added live release timeline in hero, NEW badge on Claude deep audit & desktop top update notice",
  ],
  "v0.1.102": [
    "Aligned 20+ Claude checks with official Anthropic docs (cache threshold, thinking binding, structured output & compact)",
    "Fixed duplicate password eye icon in Edge/Safari (Issue #6)",
  ],
  "v0.1.101": [
    "Site-wide SEO/GEO overhaul with per-route metadata, structured data & sitemap",
  ],
  "v0.1.100": [
    "Calibrated Haiku 5.5 cache threshold (512), effort scaling, official docs URL & max_tokens=0 rules",
  ],
  "v0.1.99": [
    "Added Kimi KVV (Kimi-Vendor-Verifier) contract suite for Kimi/Moonshot channels",
  ],
  "v0.1.98": [
    "Signature freshness now decodes protobuf ch.f21 timestamp (5-min window) to catch stale replay pools",
  ],
  "v0.1.97": [
    "Added live site-wide today & total audit counters (web + public API)",
  ],
  "v0.1.96": [
    "Added DeepSeek official API Key verification (logprobs, cache tokens, tool IDs & strictness)",
  ],
  "v0.1.95": [
    "Fixed massive billed Claude prefix injections being misclassified as zero injection",
  ],
  "v0.1.94": [
    "Added pre-submit token usage estimator and measured token breakdown on reports",
  ],
  "v0.1.93": [
    "Added Token Inflation audit across 3 multi-turn ranges",
    "Expanded Claude strictness to 17 checks and deep audit to 10 checks",
  ],
  "v0.1.92": [
    "Added fast Vision & Reasoning-only mode (10 questions)",
  ],
  "v0.1.91": [
    "Reused reasoning-question thinking traces & signatures to cut audit latency",
  ],
  "v0.1.90": [
    "Added Russian UI (6 locales total) and live per-question reasoning progress",
  ],
  "v0.1.89": [
    "Fixed homepage model dropdown stacking overlap",
  ],
  "v0.1.88": [
    "Upgraded reasoning benchmark to anti-memorization encoded questions & Mono Light default theme",
  ],
  "v0.1.87": [
    "Launched anti-cheat zero-score enforcement against forged signatures & static numeric pools",
  ],
};

export function localizeReleaseItems(rel: ReleaseItem, lang: string): string[] {
  if (lang !== "zh" && lang !== "zh-Hant") {
    const en = EN_RELEASE_SUMMARIES[rel.tag];
    if (en && en.length > 0) return en;
  }
  return rel.items;
}

let cachedReleases: ReleaseItem[] = FALLBACK_RELEASES;
let lastFetchedAt = 0;
let inFlight: Promise<void> | null = null;
const listeners = new Set<(items: ReleaseItem[]) => void>();

function emit(next: ReleaseItem[]) {
  cachedReleases = next;
  listeners.forEach((fn) => fn(next));
}

function sameReleases(a: ReleaseItem[], b: ReleaseItem[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i].tag !== b[i].tag || a[i].items.join("|") !== b[i].items.join("|")) return false;
  }
  return true;
}

function refreshReleases(force = false) {
  if (typeof window === "undefined") return;
  if (document.visibilityState === "hidden" || navigator.onLine === false) return;
  if (inFlight) return;
  if (!force && lastFetchedAt > 0 && Date.now() - lastFetchedAt < REFRESH_MS) return;
  lastFetchedAt = Date.now();
  inFlight = getReleases()
    .then((raw) => {
      const parsed = parseReleases(raw);
      if (!parsed) return;
      if (!sameReleases(cachedReleases, parsed)) {
        emit(parsed);
      }
    })
    .catch(() => {
      // Keep fallback or last live releases silently on transient errors.
    })
    .finally(() => {
      inFlight = null;
    });
}

export function useReleases(initial?: ReleaseItem[]): ReleaseItem[] {
  const [items, setItems] = useState<ReleaseItem[]>(() =>
    initial && initial.length > 0 ? initial : cachedReleases,
  );

  useEffect(() => {
    if (initial && initial.length > 0) return;
    listeners.add(setItems);
    setItems(cachedReleases);
    refreshReleases(false);
    const onFocus = () => refreshReleases(false);
    const timer = window.setInterval(onFocus, REFRESH_MS);
    window.addEventListener("focus", onFocus);
    window.addEventListener("online", onFocus);
    return () => {
      listeners.delete(setItems);
      window.clearInterval(timer);
      window.removeEventListener("focus", onFocus);
      window.removeEventListener("online", onFocus);
    };
  }, [initial]);

  return items;
}
