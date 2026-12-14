import type { DetectVerdict } from "@/lib/api";

// Formatting only: scoring and fingerprint inference remain on the Go backend.
export function reportHost(base: string): string {
  try {
    return new URL(base).host;
  } catch {
    return "未知站点";
  }
}
export function reportPath(id: string): string {
  return "/history?id=" + encodeURIComponent(id);
}
export function parseReportID(value: string): string {
  let id = value.trim();
  try {
    const url = new URL(id);
    id = url.searchParams.get("id") || "";
  } catch {}
  return /^[a-f0-9]{32}$/i.test(id) ? id.toLowerCase() : "";
}

const SITE_ALIAS_STORAGE_KEY = "chanshui-site-aliases";

export function getAllSiteAliases(): Record<string, string> {
  if (typeof window === "undefined") return {};
  try {
    const raw = window.localStorage.getItem(SITE_ALIAS_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(parsed as Record<string, unknown>)) {
      if (typeof v === "string" && v.trim()) out[k.toLowerCase()] = v.trim().slice(0, 40);
    }
    return out;
  } catch {
    return {};
  }
}

export function getSiteAlias(reportId: string): string {
  const id = reportId.trim().toLowerCase();
  if (!id) return "";
  return getAllSiteAliases()[id] || "";
}

export function setSiteAlias(reportId: string, label: string): Record<string, string> {
  const id = reportId.trim().toLowerCase();
  const all = getAllSiteAliases();
  if (!id) return all;
  const clean = label.trim().slice(0, 40);
  if (clean) all[id] = clean;
  else delete all[id];
  if (typeof window !== "undefined") {
    try {
      const keys = Object.keys(all);
      if (keys.length > 200) {
        for (const old of keys.slice(0, keys.length - 200)) delete all[old];
      }
      window.localStorage.setItem(SITE_ALIAS_STORAGE_KEY, JSON.stringify(all));
    } catch {}
  }
  return all;
}
export function probabilityVisible(probability: number): boolean {
  return (
    Number.isFinite(probability) &&
    probability > 0 &&
    Number((probability * 100).toFixed(1)) > 0
  );
}

function unqualifiedModel(model: string): string {
  let m = model.trim().toLowerCase();
  while (m.startsWith("[")) {
    const end = m.indexOf("]");
    if (end <= 0 || end + 1 >= m.length) break;
    m = m.slice(end + 1).trim();
  }
  const slash = m.lastIndexOf("/");
  if (slash >= 0) m = m.slice(slash + 1);
  return m;
}

function stripRoutingVariantSuffix(model: string): string {
  for (const suffix of ["-nothinking", "-thinking"]) {
    if (model.endsWith(suffix) && model.length > suffix.length) {
      return model.slice(0, -suffix.length);
    }
  }
  return model;
}

export function modelFamily(model: string): string {
  const m = unqualifiedModel(model);
  if (m.startsWith("claude")) return "claude";
  if (m.startsWith("gpt") || m.startsWith("codex") || /^o[134](?:[.-]|$)/.test(m) || m.includes("chatgpt")) return "gpt";
  if (m.startsWith("gemini")) return "gemini";
  if (m.startsWith("deepseek")) return "deepseek";
  if (m.startsWith("grok")) return "grok";
  if (m.startsWith("kimi") || m.startsWith("moonshot-") || m.startsWith("moonshot.") || m === "moonshot") return "kimi";
  if (m.startsWith("glm") || m.startsWith("chatglm") || m.startsWith("zhipu")) return "glm";
  if (m.startsWith("qwen")) return "qwen";
  if (m.startsWith("minimax")) return "minimax";
  if (m.startsWith("mimo")) return "mimo";
  if (m.startsWith("hunyuan") || m.startsWith("hy4") || m.startsWith("hy-")) return "hunyuan";
  if (m.startsWith("muse")) return "muse";
  if (m.startsWith("seed") || m.startsWith("doubao")) return "seed";
  if (m.startsWith("openpangu") || m.startsWith("pangu")) return "openpangu";
  if (/^step(?:\d|[.-]|$)/.test(m)) return "step";
  if (/^swe(?:\d|[.-]|$)/.test(m)) return "swe";
  if (m.startsWith("ergo") || m.startsWith("amazon-ergo") || m.startsWith("amazon.ergo")) return "ergo";
  return "";
}
export function fingerprintFamily(family: string): string {
  const f = family.trim().toLowerCase();
  if (f === "openai" || f === "chatgpt" || f === "codex") return "gpt";
  if (f === "anthropic") return "claude";
  if (f === "xai" || f === "x-ai") return "grok";
  if (f === "zhipu" || f === "z-ai" || f === "zhipuai" || f === "chatglm") return "glm";
  if (f === "google") return "gemini";
  if (f === "moonshot" || f === "moonshotai" || f === "moonshot-ai") return "kimi";
  if (f === "amazon ergo" || f === "amazon-ergo" || f === "amazon_ergo") return "ergo";
  if (f === "doubao" || f === "bytedance") return "seed";
  if (f === "pangu") return "openpangu";
  if (f === "hy" || f === "hy4" || f === "tencent") return "hunyuan";
  if (f === "xiaomi") return "mimo";
  if (f === "stepfun") return "step";
  return f;
}
export function canonModel(model: string): string {
  let clean = stripRoutingVariantSuffix(unqualifiedModel(model));
  if (clean === "deepseek-flash") clean = "deepseek-v4.1-flash-1214";
  return clean.replace(/[^a-z0-9]+/g, "");
}

export type FingerprintState = "match" | "suspicious" | "fake";

// Mirrors integrity.FingerprintState on the Go side. A different family or a
// different named Claude line is a confirmed substitution; any other name
// mismatch may just be a name the library does not carry, so it stays
// suspicious. Without a numeric baseline for the claimed model (behavioral
// fallback) there is no verdict at all, and a substitution only counts as
// confirmed at 99.9% or better.
export function fingerprintState(
  requested: string,
  family: string,
  topModel = "",
  opts: { behavioral?: boolean; prob?: number } = {},
): FingerprintState {
  // Behavioral attribution has no numeric baseline, so it never judges a model.
  if (opts.behavioral) return "match";
  const differs = claimDiffers(requested, family, topModel);
  if (!differs) return "match";
  return (opts.prob ?? 0) >= 0.999 ? "fake" : "suspicious";
}

export function resolveFingerprintState(
  model: string,
  f: DetectVerdict["fingerprint"] | undefined,
): FingerprintState {
  if (!f || f.error || f.low_confidence) return "match";
  return fingerprintState(model || "", f.family || "", f.top_model || "", {
    behavioral: f.basis === "behavioral",
    prob: f.top_prob,
  });
}

function claimDiffers(requested: string, family: string, topModel: string): boolean {
  const want = modelFamily(requested);
  const got = fingerprintFamily(family);
  if (want && got && got !== "unknown" && want !== got) return true;
  const line = (value: string) => ["opus", "sonnet", "haiku"].find((item) => value.toLowerCase().includes(item)) || "";
  const wantLine = line(requested);
  const gotLine = line(topModel);
  if (wantLine && gotLine && wantLine !== gotLine) return true;
  const claimed = canonModel(requested);
  const actual = canonModel(topModel);
  if (claimed && actual && claimed !== actual) {
    // A non-dated version claim is compatible with any dated baseline of the
    // same version; the report still shows which date matched.
    if (claimed === "deepseekv41flash" && actual.startsWith("deepseekv41flash")) return false;
    if (want === "claude") {
      if (claimed.startsWith(actual) && /^20\d{6}$/.test(claimed.slice(actual.length))) return false;
      if (actual.startsWith(claimed) && /^20\d{6}$/.test(actual.slice(claimed.length))) return false;
    }
    return true;
  }
  return false;
}

// Rebuilds the total against the current fingerprint rule so reports saved
// before it follow the same scoring. Never restores fingerprint points when
// anti-cheat explicitly penalized the fingerprint section.
export function presentedTotal<T extends { key: string; contribution: number; coefficient?: number; applicable?: boolean }>(
  score: number,
  parts: T[] | undefined,
  state: FingerprintState,
  anticheat?: DetectVerdict["anticheat"],
  effInj?: EffectiveInjection | null,
): { score: number; parts: T[] } {
  const rows = parts ? parts.map((item) => ({ ...item })) : [];
  let next = score;
  const penalizedSet = new Set<string>();
  if (anticheat?.detected) {
    for (const p of anticheat.penalized_parts ?? []) penalizedSet.add(p);
    for (const sig of anticheat.signals ?? []) {
      if (sig.section) penalizedSet.add(sig.section);
    }
  }
  for (const row of rows) {
    if (penalizedSet.has(row.key) && row.contribution !== 0) {
      next = Math.max(0, next - row.contribution);
      row.contribution = 0;
    }
  }
  const fingerprint = rows.find((item) => item.key === "fingerprint");
  if (fingerprint?.coefficient && fingerprint.coefficient > 0) {
    const fpPenalizedByAntiCheat = penalizedSet.has("fingerprint");
    const target = state === "fake" || fpPenalizedByAntiCheat ? 0 : fingerprint.coefficient;
    if (target !== fingerprint.contribution) {
      next = Math.max(0, next - fingerprint.contribution + target);
      fingerprint.contribution = target;
    }
  }
  if (effInj?.overridden && effInj.score != null && !penalizedSet.has("injection")) {
    const injRow = rows.find((item) => item.key === "injection");
    if (injRow?.coefficient && injRow.coefficient > 0) {
      const target = Math.round((injRow.coefficient * Math.max(0, Math.min(10, effInj.score))) / 10);
      if (target !== injRow.contribution) {
        next = Math.max(0, next - injRow.contribution + target);
        injRow.contribution = target;
      }
    }
  }
  return { score: next, parts: rows };
}

// ---- Report verdict -------------------------------------------------------
// The total is a weighted average, so one hard failure can hide behind many
// passes (a confirmed swap still scores 80+). The verdict is a separate layer
// over the same data: it never changes the number, it says how far to trust
// it. Pure and derived from the saved verdict, so old reports get it too.

export type VerdictLevel = "ok" | "caution" | "fake" | "unknown";
export type FindingTone = "bad" | "warn" | "note";
export interface Finding {
  tone: FindingTone;
  text: string; // Chinese source string; the caller translates it with vars.
  vars?: Record<string, string | number>;
}
export interface ReportVerdict {
  level: VerdictLevel;
  tone: "ok" | "ink" | "warn" | "bad" | "muted";
  findings: Finding[];
  failed: number;
  scored: number;
  applicable: number;
}

const clip = (text: string, n: number) => (text.length > n ? text.slice(0, n) + "…" : text);

export interface EffectiveInjection {
  inj: number;
  score: number | null;
  reliable: boolean;
  visible: boolean;
  overridden: boolean;
  slope?: number;
  minChars?: number;
  minTotal?: number;
}

function injectionScore(n: number): number {
  if (n < 50) return 10;
  if (n <= 1000) return 8;
  if (n <= 3000) return 6;
  if (n <= 6000) return 4;
  if (n <= 10000) return 2;
  return 0;
}

// Re-derives visible billed injection for both new visible_injection reports
// and saved cache_threshold reports whose threshold >> nominal was clamped to 0.
export function effectiveInjection(inj: DetectVerdict["injection"]): EffectiveInjection | null {
  if (!inj || inj.error) return null;
  const baseInj = Math.round(inj.inj || 0);
  const baseScore = typeof inj.score === "number" ? inj.score : null;
  const points = Array.isArray(inj.points) ? inj.points : [];
  if (inj.mode === "visible_injection") {
    const sorted = [...points].sort((a, b) => a.n - b.n);
    return {
      inj: baseInj,
      score: baseScore,
      reliable: inj.reliable !== false,
      visible: true,
      overridden: false,
      minChars: sorted[0]?.n,
      minTotal: sorted[0]?.total,
    };
  }
  if (inj.mode === "cache_threshold" && baseInj < 50 && points.length > 0) {
    const sorted = [...points].sort((a, b) => a.n - b.n);
    const pMin = sorted[0];
    const pMax = sorted[sorted.length - 1];
    let visible = 0;
    let fitted = false;
    if (sorted.length >= 2 && pMax.n > pMin.n) {
      const slope = (pMax.total - pMin.total) / (pMax.n - pMin.n);
      const intercept = Math.round(pMin.total - slope * pMin.n);
      if (slope > 0 && slope <= 1.2 && intercept > 0) {
        visible = intercept;
        fitted = true;
      }
    }
    if (!fitted) {
      const ests = sorted.map((p) => Math.round(p.total - (p.n * 0.27 + 20)));
      const minEst = Math.min(...ests);
      if (minEst > 0) visible = minEst;
    }
    if (visible >= 200) {
      return {
        inj: visible,
        score: injectionScore(visible),
        reliable: true,
        visible: true,
        overridden: true,
        minChars: pMin.n,
        minTotal: pMin.total,
      };
    }
  }
  // Legacy non-Claude DeepSeek reports where prompt_cache_miss_tokens filled
  // write and left input=0, tripping the old "input==0" guard despite clean fit.
  if (!inj.mode && !inj.reliable && baseScore == null && points.length === 2) {
    const [p0, p1] = points;
    if (
      p1.n !== p0.n &&
      p0.input === 0 &&
      p1.input === 0 &&
      (p0.write ?? 0) > 0 &&
      (p1.write ?? 0) > 0
    ) {
      const slope = (p1.total - p0.total) / (p1.n - p0.n);
      const raw = Math.round(p0.total - slope * p0.n);
      if (slope > 0 && slope <= 4 && raw >= 0 && raw <= 100000) {
        return {
          inj: raw,
          score: injectionScore(raw),
          reliable: true,
          visible: false,
          overridden: true,
          slope,
        };
      }
    }
  }
  return {
    inj: baseInj,
    score: baseScore,
    reliable: inj.reliable !== false,
    visible: false,
    overridden: false,
    slope: typeof inj.slope === "number" ? inj.slope : undefined,
  };
}
export function thinkingHasStaleSignature(t: DetectVerdict["thinking"]): boolean {
  if (!t || t.error || t.err) return false;
  if (t.sig_fresh === false) return true;
  if ((t.sig_class || "").startsWith("历史")) return true;
  if (
    typeof t.sig_timestamp === "number" &&
    t.sig_timestamp > 0 &&
    typeof t.sig_age_seconds === "number" &&
    Math.abs(t.sig_age_seconds) > 300
  ) {
    return true;
  }
  return false;
}

export function thinkingHasFreshSignature(t: DetectVerdict["thinking"]): boolean {
  if (!t || t.error || t.err || t.sig_forged) return false;
  if (thinkingHasStaleSignature(t)) return false;
  if (t.sig_fresh === true) return true;
  return Boolean(
    typeof t.sig_timestamp === "number" &&
      t.sig_timestamp > 0 &&
      (t.sig_class || "").startsWith("真签"),
  );
}

export function formatSigAgeParts(ageSeconds: number): { key: string; vars: Record<string, number> } {
  const abs = Math.abs(ageSeconds);
  const future = ageSeconds < 0;
  if (abs < 60) return { key: "偏 {n} 秒", vars: { n: Math.round(ageSeconds) } };
  if (abs < 3600) {
    return {
      key: future ? "超前约 {n} 分钟" : "约 {n} 分钟前",
      vars: { n: Math.max(1, Math.round(abs / 60)) },
    };
  }
  if (abs < 86400) {
    return {
      key: future ? "超前约 {n} 小时" : "约 {n} 小时前",
      vars: { n: Math.max(1, Math.round(abs / 3600)) },
    };
  }
  return {
    key: future ? "超前约 {n} 天" : "约 {n} 天前",
    vars: { n: Math.max(1, Math.round(abs / 86400)) },
  };
}

function formatUnixUTC8(ts: number): string {
  return new Date((ts + 8 * 3600) * 1000).toISOString().slice(0, 16).replace("T", " ") + " UTC+8";
}

function formatAgeZh(ageSeconds: number): string {
  const part = formatSigAgeParts(ageSeconds);
  return part.key.replace("{n}", String(part.vars.n));
}

// Reconciles claude_deep.checks against thinking's decoded ch.f21 timestamp so
// saved reports from older builds do not display "现签/复签: 通过" when thinking
// already decoded a historical/cached signature timestamp.
export function effectiveClaudeDeepChecks(v: DetectVerdict) {
  const raw = v.claude_deep?.checks ?? [];
  const t = v.thinking;
  const stale = thinkingHasStaleSignature(t);
  const forged = Boolean(t?.sig_forged);
  if (!stale && !forged) return raw;
  return raw.map((c) => {
    if (c.name !== "signature_fresh" || (!c.pass && !c.skipped)) return c;
    if (forged) {
      return {
        ...c,
        pass: false,
        skipped: false,
        detail: t?.sig_forge_reason ? `检测到伪造签名信封（${t.sig_forge_reason}）` : "检测到伪造签名信封",
      };
    }
    const ts = typeof t?.sig_timestamp === "number" && t.sig_timestamp > 0 ? t.sig_timestamp : 0;
    const age = typeof t?.sig_age_seconds === "number" ? t.sig_age_seconds : 0;
    const detail = ts > 0
      ? `历史/缓存复签（${formatUnixUTC8(ts)}，${formatAgeZh(age)}，ch.f21=${ts}）`
      : `签名结构为${t?.sig_class || "历史/缓存签"}，超过 5 分钟阈值，判定为历史/缓存复签`;
    return { ...c, pass: false, skipped: false, detail };
  });
}

const SIGNATURE_ODD = ["伪造", "空信封", "半成品", "未识别", "历史"];
const SOFT_DEEP_CHECKS = [
  "thinking_binding",
  "thinking_text_binding",
  "sse_chunk_integrity",
  "context_compact",
  "context_management",
  "structured_output",
  "effort_scaling",
  "pdf_billing",
]; // beta/advanced & Tier-A channel characteristics: note rather than model-swap dilution

export function reportVerdict(v: DetectVerdict, fp: FingerprintState): ReportVerdict | null {
  const total = v.total;
  if (!total) return null;
  const parts = (total.parts ?? []).filter((p) => p.applicable);
  const weight = parts.reduce((n, p) => n + (p.coefficient || 0), 0);
  const findings: Finding[] = [];
  const add = (tone: FindingTone, text: string, vars?: Finding["vars"]) => findings.push({ tone, text, vars });

  const ac = v.anticheat;
  const cheated = Boolean(ac?.detected && (ac.signals?.length ?? 0) > 0);
  if (cheated) {
    for (const sig of ac?.signals ?? []) {
      add("bad", "{title}：{detail}", { title: sig.title, detail: sig.detail || "" });
    }
  }

  const f = v.fingerprint;
  if (f && !f.error && fp !== "match") {
    const top = f.top_display || f.top_model || f.family_name || "?";
    if (fp === "fake") add("bad", "指纹显示实际是 {model}（{p}%）", { model: top, p: ((f.top_prob ?? 0) * 100).toFixed(1) });
    else add("warn", "指纹更像 {model}，证据不足以判假", { model: top });
  } else if (f && !f.error && f.basis === "behavioral") {
    add("note", "当前模型未覆盖数字指纹，仅作行为参考");
  }

  const inj = v.injection;
  const effInj = effectiveInjection(inj);
  if (effInj && effInj.reliable && effInj.score != null && effInj.score <= 6) {
    add(
      effInj.score <= 2 ? "bad" : "warn",
      effInj.visible ? "检测到注入前缀约 {n} token" : "隐藏注入约 {n} token",
      { n: effInj.inj },
    );
  }

  const t = v.thinking;
  if (t && !t.error && !t.err) {
    if (t.replay_confessed && !cheated) {
      add("bad", "自述暴露本地回放服务");
    } else if (t.sig_forged && !cheated) {
      add("bad", "检测到伪造思维链签名");
    } else if (t.signature_present === false) {
      add("warn", "没有拿到思维链签名");
    } else if (t.signature_present) {
      if (t.original_replay === false) add("warn", "原始签名无法续轮");
      else if (!t.tamper_rejected && t.tamper_status === 200) add("warn", "篡改过的签名被接受，渠道没校验签名");
      if (t.signed_model_match === false) add("warn", "签名里的模型名与声称不一致");
      const odd = SIGNATURE_ODD.find((name) => (t.sig_class || "").startsWith(name));
      if (odd && !(odd === "伪造" && cheated)) add(odd === "伪造" ? "bad" : "warn", "签名结构异常：{cls}", { cls: odd });
    }
    const checks = (t.strictness ?? []).filter((c) => !c.skipped);
    const badImage = checks.find((c) => c.name === "bad_image");
    if (badImage && !badImage.pass && badImage.status === 200) {
      add("warn", "坏图校验被放行（HTTP 200），渠道未校验图片结构");
    }
    const randomSig = checks.find((c) => c.name === "random_thinking_sig");
    const alreadyFlaggedTamper = Boolean(t.signature_present && t.original_replay !== false && !t.tamper_rejected && t.tamper_status === 200);
    if (randomSig && !randomSig.pass && randomSig.status === 200 && !alreadyFlaggedTamper) {
      add("warn", "随机乱码签名被接受（HTTP 200），渠道未校验 thinking 签名");
    }
    const missed = checks.filter((c) => !c.pass).length;
    if (checks.length > 0 && missed >= Math.ceil(checks.length / 2)) {
      add("note", "协议校验 {a}/{b}：渠道对非法请求偏宽松", { a: checks.length - missed, b: checks.length });
    }
  }

  const acCodes = new Set((ac?.signals ?? []).map((s) => s.code));
  const deepCheckToACCode: Record<string, string> = {
    canary_range_hijack: "claude_deep_range_hijack",
    tool_range_hijack: "claude_deep_tool_hijack",
  };
  for (const c of effectiveClaudeDeepChecks(v)) {
    if (c.skipped || c.pass) continue;
    const mappedCode = deepCheckToACCode[c.name];
    if (mappedCode && acCodes.has(mappedCode)) continue;
    add(c.soft || SOFT_DEEP_CHECKS.includes(c.name) ? "note" : "warn", "{title}：{detail}", {
      title: c.title || c.name,
      detail: c.detail || "",
    });
  }
  if (v.force_cache?.forced === true) add("warn", "没带 cache_control 也被记成缓存读写");

  if (v.tools && !v.tools.error && v.tools.pass === false) add("warn", "工具调用没通过");
  if (v.cache && !v.cache.error && v.cache.pass === false) add("warn", "缓存读写没有衔接");
  const dso = v.deepseek_official;
  if (dso && !dso.error) {
    if (dso.softland_detected) {
      add("bad", "检测到非法参数 HTTP 200 软着陆伪装，确认为非官方 DeepSeek 渠道");
    } else if (dso.status === "unofficial") {
      add("bad", "DeepSeek 原厂鉴定未通过（核心 {a}/{b}），判定为非官方渠道", {
        a: dso.hard_passed,
        b: dso.hard_total,
      });
    } else if (dso.status === "suspicious") {
      add("warn", "DeepSeek 原厂鉴定存在异常（核心 {a}/{b}），疑似代理改写或非官方通道", {
        a: dso.hard_passed,
        b: dso.hard_total,
      });
    }
  }
  const kvv = v.kimi_kvv;
  if (kvv && !kvv.error) {
    if (kvv.softland_detected) {
      add("bad", "检测到非法参数 HTTP 200 软着陆放行，未通过 Kimi KVV 校验");
    } else if (kvv.status === "failed") {
      add("bad", "Kimi KVV 校验未通过（核心 {a}/{b}），接口或模型偏离官方规范", {
        a: kvv.hard_passed,
        b: kvv.hard_total,
      });
    } else if (kvv.status === "suspicious") {
      add("warn", "Kimi KVV 校验存在异常（核心 {a}/{b}），疑似实现偏离或代理改写", {
        a: kvv.hard_passed,
        b: kvv.hard_total,
      });
    }
  }
  const gpo = v.gpt_official;
  if (gpo && !gpo.error) {
    if (gpo.softland_detected) {
      add("bad", "GPT 官方协议检测到非法参数 HTTP 200 软着陆伪装，疑似非官方 GPT 渠道");
    } else if (gpo.status === "unofficial") {
      add("bad", "GPT 官方协议未通过（核心 {a}/{b}），判定为非官方渠道", {
        a: gpo.hard_passed,
        b: gpo.hard_total,
      });
    } else if (gpo.status === "suspicious") {
      add("warn", "GPT 官方协议存在异常（核心 {a}/{b}），疑似代理改写", {
        a: gpo.hard_passed,
        b: gpo.hard_total,
      });
    }
  }
  const ti = v.token_inflation;
  if (ti && !ti.error && ti.status === "inflated") {
    const fmt = (n: number | null | undefined) =>
      typeof n === "number" && Number.isFinite(n) ? `${n >= 0 ? "+" : ""}${n.toFixed(1)}%` : "—";
    add("warn", "Token 计量明显膨胀（输入 {inPct} / 输出 {outPct}，暂不计分）", {
      inPct: fmt(ti.input_inflation_pct ?? ti.payload_input_inflation_pct),
      outPct: fmt(ti.output_inflation_pct ?? ti.echo_output_inflation_pct),
    });
  }
  if (v.client_mimic === "claude_code") {
    add("note", "上游限制官方 Claude Code，已自动启用兼容模拟完成检测");
  } else if (v.client_mimic === "codex_cli") {
    add("note", "上游限制官方 Codex 客户端，已自动启用请求头模拟完成检测");
  } else if (v.client_mimic) {
    add("note", "已自动启用官方客户端兼容模拟完成检测");
  }
  // A probe that errored is scored 0 by the backend, which reads as "bad" when
  // it only means "no answer". Count them so the score is not over-trusted.
  const iq = v.iq;
  const questions = (iq?.per_question ?? []).filter((q) => !q.skipped);
  const errored: Record<string, boolean> = {
    fingerprint: !!f?.error,
    injection: !!inj?.error,
    tools: !!v.tools?.error,
    web: !!v.web?.error,
    thinking: !!(t?.error || t?.err),
    vision: !!v.vision?.error,
    cache: !!v.cache?.error,
    deep: !!v.claude_deep?.error,
    forcecache: !!v.force_cache?.error,
    deepseek_official: !!v.deepseek_official?.error,
    kimi_kvv: !!v.kimi_kvv?.error,
    gpt_official: !!v.gpt_official?.error,
    iq: questions.length > 0 && questions.filter((q) => q.error).length * 2 > questions.length,
  };
  const isChannelMode = total.mode === "channel";
  const matchedNumeric = Boolean(
    f && !f.error && f.basis === "numeric" && !f.low_confidence && fp === "match",
  );
  if (iq && typeof iq.score === "number" && !errored.iq) {
    if (isChannelMode) {
      if (v.capability?.low_alert === true || (iq.score < 40 && !matchedNumeric)) {
        add("warn", "能力实测异常偏低：推理 {n}/100", { n: iq.score });
      }
    } else if (iq.score <= 60) {
      add("warn", "推理表现偏低：{n}/100", { n: iq.score });
    }
  }
  const failedParts = parts.filter((p) => errored[p.key]);
  const failedWeight = failedParts.reduce((n, p) => n + (p.coefficient || 0), 0);
  if (failedParts.length > 0) add("note", "{n} 项请求失败，按 0 分计入", { n: failedParts.length });

  const order: Record<FindingTone, number> = { bad: 0, warn: 1, note: 2 };
  findings.sort((a, b) => order[a.tone] - order[b.tone]);

  const level: VerdictLevel =
    cheated || fp === "fake" || Boolean(t?.sig_forged || t?.replay_confessed)
      ? "fake"
      : weight > 0 && failedWeight / weight >= 0.4
        ? "unknown"
        : fp === "suspicious" || findings.some((item) => item.tone !== "note")
          ? "caution"
          : "ok";
  const tone: ReportVerdict["tone"] =
    level === "fake"
      ? "bad"
      : level === "unknown"
        ? "muted"
        : total.score < 60
          ? "bad"
          : level === "caution"
            ? "warn"
            : total.score >= 85
              ? "ok"
              : "ink";
  return { level, tone, findings, failed: failedParts.length, scored: parts.length - failedParts.length, applicable: parts.length };
}

// ---- Claude channel summary ----------------------------------------------
// The channel-fingerprint spec ends in one line: fresh signature | zero
// injection | ccmax | AWS-B. These chips are that line, built from the checks
// that already ran; a check that did not run simply has no chip.

export type ChipState = "ok" | "no" | "warn" | "info" | "unsure";
export interface Chip {
  key: string;
  label: string;
  value: string; // Chinese source string
  state: ChipState;
}

export function channelChips(v: DetectVerdict): Chip[] {
  const checks = new Map(effectiveClaudeDeepChecks(v).map((c) => [c.name, c] as const));
  const out: Chip[] = [];
  const push = (key: string, label: string, value: string, state: ChipState) => out.push({ key, label, value, state });

  const fresh = checks.get("signature_fresh");
  const t = v.thinking;
  if (thinkingHasStaleSignature(t) || t?.sig_forged) {
    push("fresh", "现签", "复签", "no");
  } else if (fresh) {
    if (fresh.skipped) {
      if (thinkingHasFreshSignature(t)) push("fresh", "现签", "是", "ok");
      else push("fresh", "现签", "不定", "unsure");
    } else {
      push("fresh", "现签", fresh.pass ? "是" : "复签", fresh.pass ? "ok" : "no");
    }
  } else if (thinkingHasFreshSignature(t)) {
    push("fresh", "现签", "是", "ok");
  }

  const hi = checks.get("hi_usage");
  const inject = checks.get("injection");
  const effInj = effectiveInjection(v.injection);
  const measuredInjection = Boolean(effInj && effInj.reliable && effInj.inj >= 50);
  if (hi || inject || measuredInjection) {
    const seen = [hi, inject].filter((c): c is NonNullable<typeof c> => c !== undefined);
    if (seen.some((c) => !c.pass && !c.skipped) || measuredInjection || v.hidden?.injected) {
      push("zero", "0 注入", "否", "no");
    } else if (seen.length === 2 && seen.every((c) => c.pass)) {
      push("zero", "0 注入", "是", "ok");
    } else {
      push("zero", "0 注入", "不定", "unsure");
    }
  }

  if (inject) {
    const detail = inject.detail || "";
    if (inject.skipped) push("ccmax", "ccmax", "不定", "unsure");
    else if (detail.includes("ccmax")) push("ccmax", "ccmax", "是", "warn");
    else if (detail.includes("Agent SDK")) push("ccmax", "ccmax", "Agent SDK", "warn");
    else if (detail.includes("claude.ai")) push("ccmax", "ccmax", "claude.ai", "warn");
    else push("ccmax", "ccmax", "否", "info");
  }

  if (typeof t?.aws_b === "boolean") push("awsb", "AWS-B", t.aws_b ? "是" : "否", "info");
  else if (t?.tamper_status === 200) push("awsb", "AWS-B", "否", "info");

  const pass = checks.get("system_passthrough");
  if (pass) {
    if (pass.skipped) push("system", "system 透传", "不定", "unsure");
    else push("system", "system 透传", pass.pass ? "是" : "否", pass.pass ? "ok" : "no");
  }

  const force = v.force_cache;
  if (force) {
    if (force.forced === true) push("force", "强制缓存", "强制", "no");
    else if (force.forced === false) push("force", "强制缓存", "透传", "ok");
    else push("force", "强制缓存", "不定", "unsure");
  }
  if (v.client_mimic === "claude_code") {
    push("mimic", "兼容模拟", "Claude Code", "info");
  }
  return out;
}

export function deepseekChannelChips(v: DetectVerdict): Chip[] {
  const dso = v.deepseek_official;
  if (!dso || dso.error) return [];
  const checks = new Map((dso.checks ?? []).map((c) => [c.name, c] as const));
  const out: Chip[] = [];
  const push = (key: string, label: string, value: string, state: ChipState) => out.push({ key, label, value, state });

  if (dso.status === "official") push("origin", "原厂鉴定", "原厂官方", "ok");
  else if (dso.status === "unofficial") push("origin", "原厂鉴定", "非官方", "no");
  else if (dso.status === "suspicious") push("origin", "原厂鉴定", "疑似改写", "warn");
  else push("origin", "原厂鉴定", "不定", "unsure");

  const lp = checks.get("logprobs");
  if (lp) {
    if (lp.skipped) push("logprobs", "Logprobs", "不定", "unsure");
    else push("logprobs", "Logprobs", lp.pass ? "透传" : "缺失", lp.pass ? "ok" : "no");
  }

  const uc = checks.get("usage_cache_fields");
  if (uc) {
    if (uc.skipped) push("cache_fields", "缓存字段", "不定", "unsure");
    else push("cache_fields", "缓存字段", uc.pass ? "原生" : "缺失", uc.pass ? "ok" : "no");
  }

  const tid = checks.get("tool_call_id");
  if (tid) {
    if (tid.skipped) push("tool_id", "工具 ID", "不定", "unsure");
    else push("tool_id", "工具 ID", tid.pass ? "call_00" : "异构", tid.pass ? "ok" : "no");
  }

  const ps = checks.get("param_strictness");
  if (ps) {
    if (ps.skipped) push("strict", "参数校验", "不定", "unsure");
    else if (dso.softland_detected) push("strict", "参数校验", "200 软着陆", "no");
    else push("strict", "参数校验", ps.pass ? "严格" : "异常", ps.pass ? "ok" : "no");
  }

  const sse = checks.get("sse_wire");
  if (sse) {
    if (sse.skipped) push("sse", "SSE 帧", "不定", "unsure");
    else push("sse", "SSE 帧", sse.pass ? "原生" : "重打包", sse.pass ? "ok" : "no");
  }

  const ns = checks.get("native_search");
  if (ns) {
    if (ns.skipped) push("search", "原生搜索", "不定", "unsure");
    else push("search", "原生搜索", ns.pass ? "支持" : "无", ns.pass ? "ok" : "info");
  }
  return out;
}

export function kimiChannelChips(v: DetectVerdict): Chip[] {
  const kvv = v.kimi_kvv;
  if (!kvv || kvv.error) return [];
  const checks = new Map((kvv.checks ?? []).map((c) => [c.name, c] as const));
  const out: Chip[] = [];
  const push = (key: string, label: string, value: string, state: ChipState) => out.push({ key, label, value, state });

  if (kvv.status === "verified") push("kvv", "KVV 校验", "通过", "ok");
  else if (kvv.status === "failed") push("kvv", "KVV 校验", "未通过", "no");
  else if (kvv.status === "suspicious") push("kvv", "KVV 校验", "疑似异常", "warn");
  else push("kvv", "KVV 校验", "不定", "unsure");

  if (kvv.vendor_mode === "official_1p") push("mode", "部署口径", "1P 官方", "ok");
  else if (kvv.vendor_mode === "opensource_3p") push("mode", "部署口径", "开源 3P", "info");

  const pb = checks.get("param_bounds");
  if (pb) {
    if (pb.skipped) push("bounds", "参数边界", "不定", "unsure");
    else if (kvv.softland_detected) push("bounds", "参数边界", "200 软着陆", "no");
    else push("bounds", "参数边界", pb.pass ? "严格" : "异常", pb.pass ? "ok" : "no");
  }

  const t128 = checks.get("tool_name_128");
  if (t128) {
    if (t128.skipped) push("tool128", "128 字符工具名", "不定", "unsure");
    else push("tool128", "128 字符工具名", t128.pass ? "通过" : "受限", t128.pass ? "ok" : t128.soft ? "info" : "no");
  }

  const pat = checks.get("tool_schema_pattern");
  if (pat) {
    if (pat.skipped) push("pattern", "正则保真", "不定", "unsure");
    else push("pattern", "正则保真", pat.pass ? "完整" : "截断", pat.pass ? "ok" : "no");
  }

  const pt = checks.get("prompt_tokens");
  if (pt) {
    if (pt.skipped) push("tokens", "分词基准", "不定", "unsure");
    else push("tokens", "分词基准", pt.pass ? "命中" : "偏离", pt.pass ? "ok" : "no");
  }

  const rf = checks.get("response_format");
  if (rf) {
    if (rf.skipped) push("schema", "结构化输出", "不定", "unsure");
    else push("schema", "结构化输出", rf.pass ? "合规" : "异常", rf.pass ? "ok" : rf.soft ? "info" : "no");
  }

  return out;
}

export function gptChannelChips(v: DetectVerdict): Chip[] {
  const gpo = v.gpt_official;
  if (!gpo || gpo.error) return [];
  const checks = new Map((gpo.checks ?? []).map((c) => [c.name, c] as const));
  const out: Chip[] = [];
  const push = (key: string, label: string, value: string, state: ChipState) => out.push({ key, label, value, state });

  if (gpo.status === "official") push("origin", "GPT 官方协议", "原厂官方", "ok");
  else if (gpo.status === "unofficial") push("origin", "GPT 官方协议", "非官方", "no");
  else if (gpo.status === "suspicious") push("origin", "GPT 官方协议", "疑似异常", "warn");
  else push("origin", "GPT 官方协议", "不定", "unsure");

  if (gpo.channel_mode === "official_codex") push("mode", "通道模式", "Codex OAuth / 官方网关", "ok");
  else if (gpo.channel_mode === "official_api") push("mode", "通道模式", "OpenAI 1P 直连", "ok");

  if (gpo.service_tier) {
    push("tier", "服务档位", gpo.service_tier, "info");
  }

  const wire = checks.get("responses_wire");
  if (wire) {
    if (wire.skipped) push("wire", "Responses 原生", "不定", "unsure");
    else push("wire", "Responses 原生", wire.pass ? "通过" : "异常", wire.pass ? "ok" : "no");
  }

  const inp = checks.get("input_strictness");
  const pro = checks.get("protocol_strictness");
  if (inp || pro) {
    const pair = [inp, pro].filter((c): c is NonNullable<typeof c> => Boolean(c));
    if (pair.every((c) => c.skipped)) push("strictness", "结构校验", "不定", "unsure");
    else if (gpo.softland_detected) push("strictness", "结构校验", "200 软着陆", "no");
    else if (pair.every((c) => c.skipped || c.pass)) push("strictness", "结构校验", "严格", "ok");
    else push("strictness", "结构校验", "异常", "no");
  }

  const ps = checks.get("param_strictness");
  if (ps) {
    if (ps.skipped) push("bounds", "参数边界", "不定", "unsure");
    else if (gpo.softland_detected) push("bounds", "参数边界", "200 软着陆", "no");
    else if (ps.soft) push("bounds", "参数边界", ps.pass ? "严格" : "网关适配", ps.pass ? "ok" : "info");
    else push("bounds", "参数边界", ps.pass ? "严格" : "异常", ps.pass ? "ok" : "no");
  }

  const effort = checks.get("reasoning_effort");
  if (effort) {
    if (effort.skipped) push("effort", "推理参数", "不定", "unsure");
    else if (effort.soft) push("effort", "推理参数", effort.pass ? "支持" : "网关适配", effort.pass ? "ok" : "info");
    else push("effort", "推理参数", effort.pass ? "支持" : "异常", effort.pass ? "ok" : "no");
  }

  const enc = checks.get("encrypted_reasoning");
  if (enc) {
    if (enc.skipped) push("encrypted", "加密推理块", "不定", "unsure");
    else push("encrypted", "加密推理块", enc.pass ? "支持" : "无", enc.pass ? "ok" : "info");
  }

  return out;
}
