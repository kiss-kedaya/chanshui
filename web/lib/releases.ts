"use client";
import { useEffect, useState } from "react";
import { getReleases, ReleaseItem } from "@/lib/api";

const REFRESH_MS = 5 * 60 * 1000;

export const FALLBACK_RELEASES: ReleaseItem[] = [
  {
    tag: "v0.1.123",
    title: "掺水？ v0.1.123",
    published_at: "2026-12-15T00:45:00Z",
    date: "2026-12-15",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.123",
    items: [
      "封堵动态陷阱混池、跨类组合与截断漏网漏洞，提升工具劫持探测预算",
    ],
  },
  {
    tag: "v0.1.122",
    title: "掺水？ v0.1.122",
    published_at: "2026-12-14T21:10:00Z",
    date: "2026-12-15",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.122",
    items: [
      "升级反劫持多态动态陷阱与拼接篡改拦截，校准多模型误判",
      "支持 cURL 粘贴解析、仅重试失败项、疑点直达与历史分页",
    ],
  },
  {
    tag: "v0.1.121",
    title: "掺水？ v0.1.121",
    published_at: "2026-12-14T17:40:00Z",
    date: "2026-12-15",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.121",
    items: ["精简首页更新日志展示，简明扼要一目了然"],
  },
  {
    tag: "v0.1.120",
    title: "掺水？ v0.1.120",
    published_at: "2026-12-14T17:20:00Z",
    date: "2026-12-15",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.120",
    items: [
      "鹈鹕画图改为可选开关（默认关闭）",
      "代码相似度改用纯源码比对，>90% 才显示",
    ],
  },
  {
    tag: "v0.1.119",
    title: "掺水？ v0.1.119",
    published_at: "2026-12-14T16:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.119",
    items: [
      "数字指纹升级跨报告查重与动态陷阱",
      "新增鹈鹕骑车动画相册；修复首页输入框对齐",
    ],
  },
  {
    tag: "v0.1.118",
    title: "掺水？ v0.1.118",
    published_at: "2026-12-14T15:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.118",
    items: [
      "Claude 5+ / GPT 6+ 恢复 K 线识图主分权重",
      "新增识图外挂与暗藏作弊指令检测",
    ],
  },
  {
    tag: "v0.1.117",
    title: "掺水？ v0.1.117",
    published_at: "2026-12-14T14:10:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.117",
    items: ["新增 8 套明暗主题色板与全站交互优化"],
  },
  {
    tag: "v0.1.116",
    title: "掺水？ v0.1.116",
    published_at: "2026-12-14T12:15:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.116",
    items: ["修复 DeepSeek 指纹超时循环，耗时降至 20s 内"],
  },
  {
    tag: "v0.1.115",
    title: "掺水？ v0.1.115",
    published_at: "2026-12-14T12:00:00Z",
    date: "2026-12-14",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.115",
    items: ["新增 DeepSeek-V4.1-Flash-1214 官方指纹"],
  },
  {
    tag: "v0.1.114",
    title: "掺水？ v0.1.114",
    published_at: "2026-12-13T14:25:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.114",
    items: ["适配 GPT-6.3-Astra 知识拒答与纯流式通道"],
  },
  {
    tag: "v0.1.113",
    title: "掺水？ v0.1.113",
    published_at: "2026-12-13T12:20:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.113",
    items: ["新增昨日 BTC/ETH 行情防暗中联网诱饵"],
  },
  {
    tag: "v0.1.112",
    title: "掺水？ v0.1.112",
    published_at: "2026-12-13T11:55:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.112",
    items: ["知识截止题库扩至 2026 年底；修复标签型号识别"],
  },
  {
    tag: "v0.1.111",
    title: "掺水？ v0.1.111",
    published_at: "2026-12-13T11:00:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.111",
    items: ["GPT 官方协议对齐 OpenAI / Codex 并平反旧报告"],
  },
  {
    tag: "v0.1.110",
    title: "掺水？ v0.1.110",
    published_at: "2026-12-12T17:50:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.110",
    items: ["上线防伪鉴定证书 PNG 与扫码验真（留存 30 天）"],
  },
  {
    tag: "v0.1.109",
    title: "掺水？ v0.1.109",
    published_at: "2026-12-12T16:50:00Z",
    date: "2026-12-13",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.109",
    items: ["拆分为「渠道真实度 + 模型能力实测」双口径"],
  },
  {
    tag: "v0.1.108",
    title: "掺水？ v0.1.108",
    published_at: "2026-12-12T14:42:00Z",
    date: "2026-12-12",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.108",
    items: ["修复 GPT 注入检测非流式限流与缓存抖动"],
  },
  {
    tag: "v0.1.107",
    title: "掺水？ v0.1.107",
    published_at: "2026-12-12T14:20:00Z",
    date: "2026-12-12",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.107",
    items: ["兼容 Claude Code / Codex 客户端门控与 GPT 缓存注入"],
  },
  {
    tag: "v0.1.106",
    title: "掺水？ v0.1.106",
    published_at: "2026-12-08T23:45:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.106",
    items: ["修复上游模型指纹库同步截断"],
  },
  {
    tag: "v0.1.105",
    title: "掺水？ v0.1.105",
    published_at: "2026-12-08T22:20:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.105",
    items: ["优化思维链/工具检测速度并补齐 6 语译文"],
  },
  {
    tag: "v0.1.104",
    title: "掺水？ v0.1.104",
    published_at: "2026-12-08T20:05:00Z",
    date: "2026-12-09",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.104",
    items: ["反作弊分级防误杀复签，新增跨样本回放检测"],
  },
  {
    tag: "v0.1.103",
    title: "掺水？ v0.1.103",
    published_at: "2026-12-08T14:30:00Z",
    date: "2026-12-08",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.103",
    items: ["Claude 深度体检升级；首页新增更新日志"],
  },
  {
    tag: "v0.1.102",
    title: "掺水？ v0.1.102",
    published_at: "2026-12-07T22:20:03Z",
    date: "2026-12-07",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.102",
    items: ["Claude 规则对齐官方文档；修复双小眼睛"],
  },
  {
    tag: "v0.1.101",
    title: "掺水？ v0.1.101",
    published_at: "2026-12-07T17:10:45Z",
    date: "2026-12-07",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.101",
    items: ["全站 SEO 优化"],
  },
  {
    tag: "v0.1.100",
    title: "掺水？ v0.1.100",
    published_at: "2026-12-06T21:46:15Z",
    date: "2026-12-06",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.100",
    items: ["校准 Haiku 5.5 缓存门槛与 effort 校验"],
  },
  {
    tag: "v0.1.99",
    title: "掺水？ v0.1.99",
    published_at: "2026-12-04T04:46:58Z",
    date: "2026-12-04",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.99",
    items: ["新增 Kimi KVV 官方合规校验"],
  },
  {
    tag: "v0.1.98",
    title: "掺水？ v0.1.98",
    published_at: "2026-12-03T18:00:10Z",
    date: "2026-12-04",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.98",
    items: ["现签/复签升级为时间戳核验，抓旧签复用"],
  },
  {
    tag: "v0.1.97",
    title: "掺水？ v0.1.97",
    published_at: "2026-12-03T13:53:46Z",
    date: "2026-12-03",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.97",
    items: ["新增全站今日/累计检测实时统计"],
  },
  {
    tag: "v0.1.96",
    title: "掺水？ v0.1.96",
    published_at: "2026-12-02T20:02:15Z",
    date: "2026-12-02",
    url: "https://github.com/kiss-kedaya/chanshui/releases/tag/v0.1.96",
    items: ["新增 DeepSeek 原厂 Key 鉴定"],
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
  "v0.1.123": ["Sealed 3 dynamic-trap evasion loopholes & raised tool-hijack budget"],
  "v0.1.122": [
    "Polymorphic anti-hijack traps & multi-model FP fixes",
    "cURL paste, failed-only retry, jump-to-card & paging",
  ],
  "v0.1.121": ["Simplified homepage changelog to crisp 1-2 line summaries"],
  "v0.1.120": [
    "Made Pelican SVG drawing opt-in (off by default)",
    "Switched similarity to pure-code matching (>90% only)",
  ],
  "v0.1.119": [
    "Added cross-report replay index & dynamic fingerprint traps",
    "Added Pelican SVG gallery; fixed homepage input alignment",
  ],
  "v0.1.118": [
    "Restored K-line vision score weight for Claude 5+ & GPT 6+",
    "Added vision OCR injection & hidden cheat detection",
  ],
  "v0.1.117": ["Added 8 Light/Dark themes and site-wide UI polish"],
  "v0.1.116": ["Fixed DeepSeek fingerprint timeout loop (<20s latency)"],
  "v0.1.115": ["Added official DeepSeek-V4.1-Flash-1214 fingerprint"],
  "v0.1.114": ["Adapted GPT-6.3-Astra refusals & stream-only relays"],
  "v0.1.113": ["Added T-1 BTC/ETH market bait for covert web search"],
  "v0.1.112": ["Expanded 2026 knowledge cutoff & relay model tag parsing"],
  "v0.1.111": ["Aligned GPT protocol with OpenAI/Codex & reconciled reports"],
  "v0.1.110": ["Launched PNG audit certificate & QR verification (30d)"],
  "v0.1.109": ["Split scoring into Channel Authenticity + Model Capability"],
  "v0.1.108": ["Fixed GPT injection stream 429 & cache warm-read drift"],
  "v0.1.107": ["Added Claude Code/Codex gate support & GPT cache injection"],
  "v0.1.106": ["Fixed upstream fingerprint bank sync truncation"],
  "v0.1.105": ["Improved thinking/tool probe speed & 6-locale details"],
  "v0.1.104": ["Tiered anti-cheat (0% FP on re-signed) & replay checks"],
  "v0.1.103": ["Upgraded Claude deep audit; added homepage changelog"],
  "v0.1.102": ["Aligned Claude rules with official docs; fixed double eye"],
  "v0.1.101": ["Site-wide SEO improvements"],
  "v0.1.100": ["Calibrated Haiku 5.5 cache threshold & effort check"],
  "v0.1.99": ["Added Kimi KVV official compliance check"],
  "v0.1.98": ["Upgraded signature freshness to protobuf timestamp check"],
  "v0.1.97": ["Added live today & total audit counters"],
  "v0.1.96": ["Added DeepSeek official API Key verification"],
  "v0.1.95": ["Fixed massive Claude prefix injection false negatives"],
  "v0.1.94": ["Added pre-submit token estimate & measured breakdown"],
  "v0.1.93": ["Added Token Inflation check & expanded Claude deep audit"],
  "v0.1.92": ["Added Vision & Reasoning-only quick mode"],
  "v0.1.91": ["Reused reasoning thinking signatures to speed up audits"],
  "v0.1.90": ["Added Russian UI (6 locales) & live question progress"],
  "v0.1.89": ["Fixed homepage model dropdown stacking overlap"],
  "v0.1.88": ["Added anti-memorization reasoning & Mono Light theme"],
  "v0.1.87": ["Launched anti-cheat enforcement against forged signatures"],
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
