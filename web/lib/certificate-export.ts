// Zero-dependency Official Appraisal Certificate PNG renderer & Forum Markdown Battle Report exporter.
// Pure section extraction + Markdown builder run cleanly in Node.js without DOM;
// Canvas rendering executes in browsers at 2x HiDPI with crisp vector seals and ISO-18004 QR codes.

import type { DetectVerdict } from "@/lib/api";
import { translateError } from "@/lib/error-i18n";
import { drawQRToCanvas } from "@/lib/qr";
import {
  channelChips,
  detectVisionHiddenCheat,
  detectVisionOCRInjection,
  effectiveClaudeDeepChecks,
  effectiveInjection,
  FingerprintState,
  formatSigAgeParts,
  presentedTotal,
  reportVerdict,
  thinkingHasFreshSignature,
  thinkingHasStaleSignature,
  VerdictLevel,
  hasDecisiveAntiCheat,
} from "@/lib/report-view";

export interface GPTOfficialCheck {
  name: string;
  title: string;
  pass: boolean;
  skipped?: boolean;
  soft?: boolean;
  status?: number;
  detail?: string;
}

export interface GPTOfficialVerdict {
  model?: string;
  status: "official" | "suspicious" | "unofficial" | "unknown" | string;
  channel_mode?: "official_api" | "official_codex" | "unknown" | string;
  service_tier?: string;
  softland_detected?: boolean;
  hard_passed: number;
  hard_total: number;
  legacy_total_score?: number;
  checks?: GPTOfficialCheck[];
  summary?: string;
  reason?: string;
  error?: string;
}

export type CertificateVerdict = DetectVerdict & {
  gpt_official?: GPTOfficialVerdict | null;
};

export interface CertificateCertMeta {
  cert_no: string;
  sig: string;
  verify_url: string;
  issued_at?: string;
  expires_at?: number;
  issuer?: string;
}

export interface CertificateSectionItem {
  key: string;
  title: string;
  status: "pass" | "warn" | "fail" | "info" | "skip";
  headline: string;
  detail: string;
  scoreLabel?: string;
}

export interface CertificateInput {
  reportId: string;
  model: string;
  createdAt?: string;
  verdict: CertificateVerdict;
  fp: FingerprintState;
  cert?: CertificateCertMeta | null;
  siteAlias?: string;
  theme?: "light" | "dark";
  accent?: string;
  lang?: string;
  tr?: (s: string, vars?: Record<string, string | number>) => string;
}

type TranslateFn = (s: string, vars?: Record<string, string | number>) => string;

const SOFT_DEEP_CHECKS = new Set([
  "thinking_binding",
  "thinking_text_binding",
  "sse_chunk_integrity",
  "context_compact",
  "context_management",
  "structured_output",
  "effort_scaling",
  "pdf_billing",
]);

function defaultTr(s: string, vars?: Record<string, string | number>): string {
  if (!vars) return s;
  return s.replace(/\{(\w+)\}/g, (_, k: string) => (k in vars ? String(vars[k]) : `{${k}}`));
}

function getTr(input: CertificateInput): TranslateFn {
  return input.tr ?? defaultTr;
}

function cleanInline(text: string): string {
  return text.replace(/[\r\n\t]+/g, " ").replace(/\s{2,}/g, " ").trim();
}

function clipText(text: string, maxLen: number): string {
  const s = cleanInline(text);
  return s.length > maxLen ? s.slice(0, maxLen) + "…" : s;
}

function safeFinite(n: unknown): number | null {
  return typeof n === "number" && Number.isFinite(n) ? n : null;
}

function formatPct(n: unknown): string {
  const v = safeFinite(n);
  if (v === null) return "—";
  return `${v >= 0 ? "+" : ""}${v.toFixed(1)}%`;
}

function formatProbPct(prob: unknown): string {
  const v = safeFinite(prob);
  if (v === null) return "—";
  return `${(v * 100).toFixed(1)}%`;
}

function formatNumber(n: unknown): string {
  const v = safeFinite(n);
  if (v === null) return "0";
  return Math.round(v).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
}

function formatCompactTokenSum(tokens: number, lang?: string): string {
  const safe = Number.isFinite(tokens) && tokens > 0 ? Math.round(tokens) : 0;
  const trim = (x: number) => {
    const s = x.toFixed(1);
    return s.endsWith(".0") ? s.slice(0, -2) : s;
  };
  if (safe < 10000) return `${formatNumber(safe)} token`;
  if (!lang || lang === "zh" || lang === "zh-Hant" || lang === "ja") {
    const unit = lang === "zh-Hant" ? "萬" : "万";
    return `${trim(safe / 10000)} ${unit} token`;
  }
  return `${trim(safe / 1000)}k tokens`;
}

function formatUTC8Date(raw?: string): string {
  if (!raw) return "—";
  const ms = Date.parse(raw);
  if (!Number.isFinite(ms)) return cleanInline(raw);
  const d = new Date(ms + 8 * 3600 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getUTCFullYear()}-${pad(d.getUTCMonth() + 1)}-${pad(d.getUTCDate())} ${pad(d.getUTCHours())}:${pad(d.getUTCMinutes())} UTC+8`;
}

function formatYYYYMMDDUTC8(raw?: string): string {
  if (!raw) return "";
  const ms = Date.parse(raw);
  if (!Number.isFinite(ms)) return "";
  const d = new Date(ms + 8 * 3600 * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getUTCFullYear()}${pad(d.getUTCMonth() + 1)}${pad(d.getUTCDate())}`;
}

interface ResolvedCertMeta {
  certNo: string;
  sig: string;
  verifyUrl: string;
  issuedAt: string;
  issuer: string;
  signed: boolean;
}

function resolveCertMeta(input: CertificateInput): ResolvedCertMeta {
  const reportId = (input.reportId || "").trim();
  const shortId = reportId.replace(/[^a-f0-9]/gi, "").slice(0, 8).toUpperCase() || "00000000";
  const issuedRaw = input.cert?.issued_at || input.createdAt || "";
  const ymd = formatYYYYMMDDUTC8(issuedRaw);
  const fallbackNo = ymd ? `CS-${ymd}-${shortId}` : `CS-LOCAL-${shortId}`;
  const sig = (input.cert?.sig || "").trim();
  const issuer = (input.cert?.issuer || "chanshui.dev").trim();
  const fallbackUrl = reportId
    ? `https://chanshui.dev/history?id=${encodeURIComponent(reportId)}${sig ? `&verify=${encodeURIComponent(sig)}` : ""}`
    : "https://chanshui.dev";

  return {
    certNo: (input.cert?.cert_no || "").trim() || fallbackNo,
    sig,
    verifyUrl: (input.cert?.verify_url || "").trim() || fallbackUrl,
    issuedAt: formatUTC8Date(issuedRaw),
    issuer,
    signed: Boolean(input.cert?.sig && input.cert?.cert_no),
  };
}

interface ResolvedCapability {
  score: number;
  max: number;
  iqScore?: number;
  visionRead?: number;
  visionReadMax: number;
  lowAlert: boolean;
}

function resolveCapability(verdict: CertificateVerdict): ResolvedCapability | null {
  const iqFallback =
    verdict.iq && !verdict.iq.error && safeFinite(verdict.iq.score) !== null
      ? Math.round(verdict.iq.score!)
      : undefined;
  const visFallbackScore =
    verdict.vision &&
    !verdict.vision.error &&
    !verdict.vision.skipped &&
    safeFinite(verdict.vision.score) !== null
      ? Math.round(verdict.vision.score!)
      : undefined;
  const visFallbackRead =
    verdict.vision &&
    !verdict.vision.error &&
    !verdict.vision.skipped &&
    safeFinite(verdict.vision.answer_score) !== null
      ? Math.round(verdict.vision.answer_score!)
      : undefined;
  const visReadMax = verdict.vision?.answer_max || 50;

  if (verdict.capability && safeFinite(verdict.capability.score) !== null) {
    const c = verdict.capability;
    return {
      score: Math.round(c.score),
      max: c.max || 100,
      iqScore: safeFinite(c.iq_score) !== null ? Math.round(c.iq_score!) : iqFallback,
      visionRead: safeFinite(c.vision_read) !== null ? Math.round(c.vision_read!) : visFallbackRead,
      visionReadMax: c.vision_read_max || visReadMax,
      lowAlert: Boolean(c.low_alert),
    };
  }
  if (iqFallback === undefined && visFallbackScore === undefined) return null;
  const score =
    iqFallback !== undefined && visFallbackScore !== undefined
      ? Math.round((iqFallback * 24 + visFallbackScore * 15) / 39)
      : iqFallback !== undefined
        ? iqFallback
        : visFallbackScore!;
  return {
    score,
    max: 100,
    iqScore: iqFallback,
    visionRead: visFallbackRead,
    visionReadMax: visReadMax,
    lowAlert: false,
  };
}

interface ResolvedSummary {
  score: number;
  max: number;
  isChannelMode: boolean;
  level: VerdictLevel;
  tone: "ok" | "ink" | "warn" | "bad" | "muted";
  cheated: boolean;
  headline: string;
  guidance: string;
  stampTitle: string;
  stampSub: string;
  findings: { tone: "bad" | "warn" | "note"; text: string }[];
  capability: ResolvedCapability | null;
}

function resolveSummary(input: CertificateInput): ResolvedSummary {
  const tr = getTr(input);
  const v = input.verdict;
  const effInj = effectiveInjection(v.injection);
  const total = v.total;
  const presented = total
    ? presentedTotal(total.score, total.parts, input.fp, v.anticheat, effInj, {
        model: input.model,
        vision: v.vision,
        mode: total.mode,
      })
    : { score: 0, parts: [] };
  const score = total ? Math.max(0, Math.min(total.max || 100, Math.round(presented.score))) : 0;
  const max = total?.max || 100;
  const isChannelMode = total?.mode === "channel";

  const baseVerdict = reportVerdict(v, input.fp, input.model);
  const findings: { tone: "bad" | "warn" | "note"; text: string }[] = [];

  if (baseVerdict) {
    for (const f of baseVerdict.findings) {
      findings.push({ tone: f.tone, text: cleanInline(tr(f.text, f.vars)) });
    }
  }

  // Augment with gpt_official if present and not already reported by reportVerdict
  const gpt = v.gpt_official;
  let extraLevel: VerdictLevel | null = null;
  if (gpt && !gpt.error) {
    const alreadyHasGPT = findings.some((f) => f.text.includes("GPT 官方协议") || f.text.includes("GPT 原厂"));
    if (!alreadyHasGPT) {
      if (gpt.softland_detected) {
        findings.unshift({
          tone: "bad",
          text: tr("GPT 官方协议检测到非法参数 HTTP 200 软着陆，非官方通道"),
        });
        extraLevel = "caution";
      } else if (gpt.status === "unofficial") {
        findings.unshift({
          tone: "bad",
          text: tr("GPT 官方协议未通过（核心 {a}/{b}），判定为非官方通道", {
            a: gpt.hard_passed,
            b: gpt.hard_total,
          }),
        });
        extraLevel = "caution";
      } else if (gpt.status === "suspicious") {
        findings.push({
          tone: "warn",
          text: tr("GPT 官方协议存在异常（核心 {a}/{b}），疑似代理改写", {
            a: gpt.hard_passed,
            b: gpt.hard_total,
          }),
        });
        extraLevel = "caution";
      }
    }
  }

  const cheated = Boolean(
    hasDecisiveAntiCheat(v.anticheat) ||
      v.thinking?.sig_forged ||
      v.thinking?.replay_confessed ||
      detectVisionOCRInjection(v.vision) ||
      detectVisionHiddenCheat(v.vision),
  );

  let level: VerdictLevel = baseVerdict?.level ?? (cheated ? "fake" : total ? "ok" : "unknown");
  if (extraLevel === "caution" && level === "ok") {
    level = "caution";
  }

  const tone: ResolvedSummary["tone"] =
    level === "fake"
      ? "bad"
      : level === "unknown"
        ? "muted"
        : score < 60
          ? "bad"
          : level === "caution"
            ? "warn"
            : score >= 85
              ? "ok"
              : "ink";

  const realIssueCount = findings.filter((item) => item.tone !== "note").length;
  const headline = cheated
    ? tr("检测到针对性作假")
    : level === "fake"
      ? tr("疑似掺水")
      : level === "caution"
        ? tr("存在 {n} 处疑点", { n: Math.max(1, realIssueCount) })
        : level === "unknown"
          ? tr("证据不足")
          : tr("未发现掺水迹象");

  const guidance = cheated
    ? tr("探针原始证据命中回放、伪造签名或劫持特征，对应作假板块已清零，强烈不建议采购。")
    : level === "fake"
      ? tr("数字指纹以 99.9% 以上置信度指向其他模型，疑似货不对板，建议避雷或申请退款。")
      : level === "caution"
        ? tr("总分仅作加权参考，以下异常项建议结合实际使用场景复核后再决定是否主力采购。")
        : level === "unknown"
          ? tr("多项核心探针请求失败导致样本不完整，建议检查上游连通性后复测再下结论。")
          : tr("本轮指纹、注入与核心协议校验均未见异常，可作为主力候选通道（非绝对型号证明）。");

  const stampTitle =
    cheated || level === "fake"
      ? tr("实锤掺水")
      : level === "caution" || score < 60
        ? tr("建议复核")
        : level === "unknown"
          ? tr("证据不足")
          : tr("鉴定通过");

  const stampSub =
    cheated || level === "fake"
      ? "FAILED"
      : level === "caution" || score < 60
        ? "REVIEW"
        : level === "unknown"
          ? "INCOMPLETE"
          : "VERIFIED";

  return {
    score,
    max,
    isChannelMode,
    level,
    tone,
    cheated,
    headline,
    guidance,
    stampTitle,
    stampSub,
    findings,
    capability: resolveCapability(v),
  };
}

// ---- Pure All-Section Extractor (Node-safe, zero DOM) ---------------------

export function extractCertificateSections(input: CertificateInput): CertificateSectionItem[] {
  const tr = getTr(input);
  const v = input.verdict;
  const effInj = effectiveInjection(v.injection);
  const isChannelMode = v.total?.mode === "channel";
  const presented = v.total
    ? presentedTotal(v.total.score, v.total.parts, input.fp, v.anticheat, effInj, {
        model: input.model,
        vision: v.vision,
        mode: v.total.mode,
      })
    : { score: 0, parts: [] };
  const partMap = new Map(presented.parts.map((p) => [p.key, p] as const));

  const partScore = (keys: string[], fallback?: string): string | undefined => {
    for (const k of keys) {
      const p = partMap.get(k);
      if (p && p.applicable && p.coefficient > 0) {
        return p.known ? `${p.contribution}/${p.coefficient}` : tr("未计分");
      }
    }
    return fallback;
  };

  const items: CertificateSectionItem[] = [];

  // 1. 模型指纹归因 (fingerprint)
  if (v.fingerprint) {
    const f = v.fingerprint;
    const scoreLabel = partScore(["fingerprint"], f.basis === "behavioral" ? tr("行为参考") : undefined);
    if (f.error) {
      items.push({
        key: "fingerprint",
        title: tr("模型指纹归因"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(f.error, 72),
        scoreLabel,
      });
    } else if (f.basis === "behavioral") {
      const topBeh = f.behavioral_top3?.[0];
      const topName = topBeh?.displayName || topBeh?.modelId || f.top_display || f.top_model || f.family_name || "?";
      const sim = safeFinite(topBeh?.similarity ?? f.top_similarity);
      const simStr = sim !== null ? `${(sim * 100).toFixed(1)}%` : "—";
      items.push({
        key: "fingerprint",
        title: tr("模型指纹归因"),
        status: "info",
        headline: tr("行为参考 · {model}", { model: topName }),
        detail: tr("行为相似度 {p}（{n} 样本），无数字基线不计扣分", { p: simStr, n: f.used_outputs || 0 }),
        scoreLabel: scoreLabel || tr("不计主分"),
      });
    } else {
      const topName = f.top_display || f.top_model || f.family_name || "?";
      const prob = formatProbPct(f.top_prob);
      const samples = f.used_outputs || 0;
      if (input.fp === "fake") {
        items.push({
          key: "fingerprint",
          title: tr("模型指纹归因"),
          status: "fail",
          headline: tr("疑似替换 · {model}", { model: topName }),
          detail: tr("数字基线 {p} 指向 {model}（{n} 样本）", { p: prob, model: topName, n: samples }),
          scoreLabel,
        });
      } else if (input.fp === "suspicious") {
        items.push({
          key: "fingerprint",
          title: tr("模型指纹归因"),
          status: "warn",
          headline: tr("存在差异 · {p}", { p: prob }),
          detail: tr("最接近 {model}，未达 99.9% 判假阈值（{n} 样本）", { model: topName, n: samples }),
          scoreLabel,
        });
      } else {
        items.push({
          key: "fingerprint",
          title: tr("模型指纹归因"),
          status: f.low_confidence ? "info" : "pass",
          headline: f.low_confidence
            ? tr("低置信一致 · {p}", { p: prob })
            : tr("一致 · {p}", { p: prob }),
          detail: tr("数字基线匹配 {model}（{n} 样本）", { model: topName, n: samples }),
          scoreLabel,
        });
      }
    }
  }

  // 2. 注入大小 (injection + hidden)
  if (v.injection || v.hidden) {
    const scoreLabel = partScore(["injection"]);
    if (v.injection?.error && !v.hidden) {
      items.push({
        key: "injection",
        title: tr("注入大小"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(v.injection.error, 72),
        scoreLabel,
      });
    } else if (effInj) {
      const hiddenTag =
        v.hidden && !v.hidden.error
          ? v.hidden.injected
            ? tr("自检承认存在隐藏指令")
            : v.hidden.status === "clean"
              ? tr("未检出隐藏系统指令")
              : ""
          : "";
      if (!effInj.reliable || effInj.score === null) {
        items.push({
          key: "injection",
          title: tr("注入大小"),
          status: v.hidden?.injected ? "warn" : "info",
          headline: tr("未定 · ≈ {n} token", { n: effInj.inj }),
          detail: clipText([v.injection?.note || tr("拟合度不足，暂不判扣"), hiddenTag].filter(Boolean).join(" · "), 76),
          scoreLabel,
        });
      } else {
        const score = effInj.score;
        const status: CertificateSectionItem["status"] =
          score <= 2 ? "fail" : score <= 6 || v.hidden?.injected ? "warn" : "pass";
        const kind = effInj.visible ? tr("显式计费注入") : tr("隐藏前缀估算");
        const baseDetail =
          effInj.inj < 50
            ? tr("{kind}接近 0 注入", { kind })
            : tr("{kind}约 {n} token", { kind, n: effInj.inj });
        items.push({
          key: "injection",
          title: tr("注入大小"),
          status,
          headline: tr("≈ {n} token · {s}/10", { n: effInj.inj, s: score }),
          detail: clipText([baseDetail, hiddenTag].filter(Boolean).join(" · "), 76),
          scoreLabel,
        });
      }
    } else if (v.hidden) {
      const h = v.hidden;
      const status: CertificateSectionItem["status"] =
        h.error || h.status === "error"
          ? "skip"
          : h.injected || h.status === "injected"
            ? "fail"
            : h.status === "suspect"
              ? "warn"
              : h.status === "clean"
                ? "pass"
                : "info";
      items.push({
        key: "injection",
        title: tr("注入大小"),
        status,
        headline:
          status === "pass"
            ? tr("未检出隐藏注入")
            : status === "fail"
              ? tr("检出隐藏指令注入")
              : status === "warn"
                ? tr("疑似存在隐藏指令")
                : tr("请求失败"),
        detail: clipText(h.error || h.reason || tr("隐藏系统提示自检完成"), 76),
        scoreLabel,
      });
    }
  }

  // 3. 思维链与现签 (thinking)
  if (v.thinking) {
    const t = v.thinking;
    const scoreLabel = partScore(["thinking"]);
    if (t.error || t.err) {
      items.push({
        key: "thinking",
        title: tr("思维链与现签"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(t.error || t.err || "", 72),
        scoreLabel,
      });
    } else {
      const fresh = thinkingHasFreshSignature(t);
      const stale = thinkingHasStaleSignature(t);
      const scoreText = safeFinite(t.score) !== null ? `${t.score}/${t.max_score || 12}` : "";
      let status: CertificateSectionItem["status"] = t.pass ? "pass" : "warn";
      let headline = t.pass ? tr("校验通过") : tr("存在异常");

      if (t.replay_confessed) {
        status = "fail";
        headline = tr("暴露本地回放服务");
      } else if (t.sig_forged) {
        status = "fail";
        headline = tr("伪造思维链签名");
      } else if (t.signature_present === false) {
        status = "warn";
        headline = tr("缺失思维链签名");
      } else if (t.original_replay === false) {
        status = "warn";
        headline = tr("原始签名无法续轮");
      } else if (t.signature_present && !t.tamper_rejected && t.tamper_status === 200) {
        status = "fail";
        headline = tr("篡改签名被放行");
      } else if (stale) {
        status = "warn";
        headline = tr("历史/缓存复签");
      } else if (fresh && t.pass) {
        status = "pass";
        headline = tr("真签现签");
      }
      if (scoreText && !t.sig_forged && !t.replay_confessed) {
        headline = `${headline} · ${scoreText}`;
      }

      const bits: string[] = [];
      if (t.sig_forge_reason) bits.push(t.sig_forge_reason);
      else if (stale && typeof t.sig_age_seconds === "number") {
        const agePart = formatSigAgeParts(t.sig_age_seconds);
        bits.push(`ch.f21 ${tr(agePart.key, agePart.vars)}`);
      } else if (fresh && typeof t.sig_timestamp === "number" && t.sig_timestamp > 0) {
        bits.push(tr("ch.f21 现签有效"));
      }
      if (t.original_replay === true) bits.push(tr("原签续轮通过"));
      else if (t.original_replay === false) bits.push(tr("原签续轮失败"));
      if (t.tamper_rejected === true) bits.push(tr("篡改已拒收"));
      else if (t.tamper_status === 200 && t.tamper_rejected === false) bits.push(tr("篡改返回 HTTP 200"));
      if (bits.length === 0 && t.sig_class) bits.push(t.sig_class);
      if (bits.length === 0 && t.reason) bits.push(t.reason);

      items.push({
        key: "thinking",
        title: tr("思维链与现签"),
        status,
        headline,
        detail: clipText(bits.join(" · ") || tr("思维链结构与签名完整性校验"), 76),
        scoreLabel,
      });
    }
  }

  // 4a. GPT 官方协议 (gpt_official)
  if (v.gpt_official) {
    const g = v.gpt_official;
    const scoreLabel = partScore(["gpt_official"]);
    if (g.error) {
      items.push({
        key: "gpt_official",
        title: tr("GPT 官方协议"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(g.error, 72),
        scoreLabel,
      });
    } else {
      const hardLabel = g.hard_total > 0 ? `${g.hard_passed}/${g.hard_total}` : "—";
      let status: CertificateSectionItem["status"] = "info";
      let headline = tr("状态未定");
      if (g.softland_detected) {
        status = "fail";
        headline = tr("200 软着陆伪装");
      } else if (g.status === "official") {
        status = "pass";
        headline = tr("原厂官方 · {r}", { r: hardLabel });
      } else if (g.status === "unofficial") {
        status = "fail";
        headline = tr("非官方渠道 · {r}", { r: hardLabel });
      } else if (g.status === "suspicious") {
        status = "warn";
        headline = tr("疑似改写 · {r}", { r: hardLabel });
      }
      const bits: string[] = [];
      const modeLabel =
        g.channel_mode === "official_codex"
          ? tr("Codex OAuth / 官方网关")
          : g.channel_mode === "official_api"
            ? tr("OpenAI 1P 直连")
            : "";
      if (modeLabel) bits.push(modeLabel);
      if (g.service_tier) bits.push(`service_tier=${g.service_tier}`);
      if (g.summary || g.reason) bits.push(translateError(g.summary || g.reason || "", tr));
      else if (g.checks && g.checks.length > 0) {
        const passed = g.checks.filter((c) => !c.skipped && c.pass).length;
        const answered = g.checks.filter((c) => !c.skipped).length;
        bits.push(tr("Responses / 参数边界 / reasoning 校验 {a}/{b}", { a: passed, b: answered }));
      }
      items.push({
        key: "gpt_official",
        title: tr("GPT 官方协议"),
        status,
        headline,
        detail: clipText(bits.filter(Boolean).join(" · ") || tr("OpenAI Responses 原生协议保真校验"), 76),
        scoreLabel,
      });
    }
  }

  // 4b. DeepSeek 原厂鉴定 (deepseek_official)
  if (v.deepseek_official) {
    const d = v.deepseek_official;
    const scoreLabel = partScore(["deepseek_official"]);
    if (d.error) {
      items.push({
        key: "deepseek_official",
        title: tr("DeepSeek 原厂鉴定"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(d.error, 72),
        scoreLabel,
      });
    } else {
      const hardLabel = d.hard_total > 0 ? `${d.hard_passed}/${d.hard_total}` : "—";
      let status: CertificateSectionItem["status"] = "info";
      let headline = tr("状态未定");
      if (d.softland_detected) {
        status = "fail";
        headline = tr("200 软着陆伪装");
      } else if (d.status === "official") {
        status = "pass";
        headline = tr("原厂官方 · {r}", { r: hardLabel });
      } else if (d.status === "unofficial") {
        status = "fail";
        headline = tr("非官方渠道 · {r}", { r: hardLabel });
      } else if (d.status === "suspicious") {
        status = "warn";
        headline = tr("疑似改写 · {r}", { r: hardLabel });
      }
      const bits: string[] = [];
      if (d.system_fingerprint) bits.push(`fp=${d.system_fingerprint}`);
      if (d.reason) bits.push(d.reason);
      else if (d.note) bits.push(d.note);
      items.push({
        key: "deepseek_official",
        title: tr("DeepSeek 原厂鉴定"),
        status,
        headline,
        detail: clipText(bits.filter(Boolean).join(" · ") || tr("官方协议字段与参数边界核验"), 76),
        scoreLabel,
      });
    }
  }

  // 4c. Kimi KVV 原厂校验 (kimi_kvv)
  if (v.kimi_kvv) {
    const k = v.kimi_kvv;
    const scoreLabel = partScore(["kimi_kvv"]);
    if (k.error) {
      items.push({
        key: "kimi_kvv",
        title: tr("Kimi KVV 原厂校验"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(k.error, 72),
        scoreLabel,
      });
    } else {
      const hardLabel = k.hard_total > 0 ? `${k.hard_passed}/${k.hard_total}` : "—";
      let status: CertificateSectionItem["status"] = "info";
      let headline = tr("状态未定");
      if (k.softland_detected) {
        status = "fail";
        headline = tr("200 软着陆伪装");
      } else if (k.status === "verified") {
        status = "pass";
        headline = tr("KVV 通过 · {r}", { r: hardLabel });
      } else if (k.status === "failed") {
        status = "fail";
        headline = tr("KVV 未通过 · {r}", { r: hardLabel });
      } else if (k.status === "suspicious") {
        status = "warn";
        headline = tr("疑似偏离 · {r}", { r: hardLabel });
      }
      const modeStr =
        k.vendor_mode === "official_1p"
          ? tr("1P 官方")
          : k.vendor_mode === "opensource_3p"
            ? tr("开源 3P")
            : "";
      items.push({
        key: "kimi_kvv",
        title: tr("Kimi KVV 原厂校验"),
        status,
        headline,
        detail: clipText([modeStr, k.reason || k.note || ""].filter(Boolean).join(" · ") || tr("Kimi 协议规范与分词基准校验"), 76),
        scoreLabel,
      });
    }
  }

  // 4d. Claude 深度体检 (claude_deep)
  if (v.claude_deep) {
    const scoreLabel = partScore(["deep", "claude_deep"]);
    if (v.claude_deep.error) {
      items.push({
        key: "claude_deep",
        title: tr("Claude 深度体检"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(v.claude_deep.error, 72),
        scoreLabel,
      });
    } else {
      const checks = effectiveClaudeDeepChecks(v);
      const answered = checks.filter((c) => !c.skipped);
      const passed = answered.filter((c) => c.pass);
      const hardFailed = answered.filter((c) => !c.pass && !c.soft && !SOFT_DEEP_CHECKS.has(c.name));
      const hijackFailed = hardFailed.some((c) => c.name.includes("hijack"));
      const status: CertificateSectionItem["status"] =
        answered.length === 0
          ? "info"
          : hijackFailed
            ? "fail"
            : hardFailed.length > 0
              ? "warn"
              : "pass";
      const chips = channelChips(v)
        .filter((c) => c.key === "fresh" || c.key === "zero" || c.key === "ccmax")
        .map((c) => `${tr(c.label)}:${tr(c.value)}`);
      const detail =
        hardFailed.length > 0
          ? tr("异常项：{list}", { list: hardFailed.map((c) => c.title || c.name).join("、") })
          : chips.length > 0
            ? chips.join(" · ")
            : v.claude_deep.note || tr("深度反劫持与原厂协议项均正常");
      items.push({
        key: "claude_deep",
        title: tr("Claude 深度体检"),
        status,
        headline: answered.length > 0 ? tr("通过 {a}/{b} 项", { a: passed.length, b: answered.length }) : tr("未获得有效样本"),
        detail: clipText(detail, 76),
        scoreLabel,
      });
    }
  }

  // 4e. 协议严格性校验 (thinking.strictness)
  if (v.thinking?.strictness && v.thinking.strictness.length > 0) {
    const answered = v.thinking.strictness.filter((c) => !c.skipped);
    const passed = answered.filter((c) => c.pass);
    const failed = answered.filter((c) => !c.pass);
    const badImg = answered.find((c) => c.name === "bad_image" && !c.pass && c.status === 200);
    const randSig = answered.find((c) => c.name === "random_thinking_sig" && !c.pass && c.status === 200);
    const scoreLabel = partScore(["strictness"], tr("协议校验"));
    if (answered.length === 0) {
      items.push({
        key: "strictness",
        title: tr("协议严格性校验"),
        status: "skip",
        headline: tr("全部跳过"),
        detail: tr("上游限流或不支持该组非法参数探测"),
        scoreLabel,
      });
    } else {
      const lenient = Boolean(badImg || randSig || failed.length * 2 >= answered.length);
      items.push({
        key: "strictness",
        title: tr("协议严格性校验"),
        status: lenient ? "warn" : "pass",
        headline: lenient
          ? tr("通过 {a}/{b} · 偏宽松", { a: passed.length, b: answered.length })
          : tr("通过 {a}/{b} 项", { a: passed.length, b: answered.length }),
        detail: clipText(
          failed.length > 0
            ? tr("未拒收：{list}", { list: failed.map((c) => c.title || c.name).slice(0, 4).join("、") })
            : tr("坏图、非法参数与异常签名均按官方规范拒收"),
          76,
        ),
        scoreLabel,
      });
    }
  }

  // 5. 工具调用 (tools)
  if (v.tools) {
    const scoreLabel = partScore(["tools"]);
    if (v.tools.error) {
      items.push({
        key: "tools",
        title: tr("工具调用"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(v.tools.error, 72),
        scoreLabel,
      });
    } else {
      const status: CertificateSectionItem["status"] =
        v.tools.pass === true ? "pass" : v.tools.pass === false ? "fail" : "info";
      items.push({
        key: "tools",
        title: tr("工具调用"),
        status,
        headline:
          status === "pass"
            ? tr("调用正常")
            : status === "fail"
              ? tr("调用未通过")
              : tr("状态未知"),
        detail: clipText(
          v.tools.reason || (status === "pass" ? tr("Function Calling 触发与结果回填闭环通过") : tr("未能完成标准工具调用闭环")),
          76,
        ),
        scoreLabel,
      });
    }
  }

  // 6. 联网检测 (web)
  if (v.web) {
    const scoreLabel = partScore(["web"], tr("能力参考"));
    if (v.web.error) {
      items.push({
        key: "web",
        title: tr("联网检测"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(v.web.error, 72),
        scoreLabel,
      });
    } else {
      const status: CertificateSectionItem["status"] = v.web.pass === true ? "pass" : "info";
      items.push({
        key: "web",
        title: tr("联网检测"),
        status,
        headline:
          v.web.pass === true
            ? tr("支持实时联网")
            : v.web.pass === false
              ? tr("未检测到联网")
              : tr("未判定"),
        detail: clipText(
          v.web.reason || (v.web.pass === true ? tr("成功检索实时外网事实信息") : tr("未开启原生搜索或无外网检索能力")),
          76,
        ),
        scoreLabel,
      });
    }
  }

  // 7. 识图能力 (vision)
  if (v.vision) {
    const vis = v.vision;
    const scoreLabel = partScore(["vision"], tr("能力实测"));
    if (vis.error) {
      items.push({
        key: "vision",
        title: tr("识图能力"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(vis.error, 72),
        scoreLabel,
      });
    } else if (vis.skipped) {
      items.push({
        key: "vision",
        title: tr("识图能力"),
        status: "skip",
        headline: tr("已跳过"),
        detail: clipText(vis.note || tr("模型不支持多模态图像输入或本轮跳过"), 76),
        scoreLabel,
      });
    } else {
      const ans = safeFinite(vis.answer_score) ?? 0;
      const ansMax = vis.answer_max || 50;
      const chartTag = vis.chart_version === "v2-20bar-sum" ? tr("20 根柱图精读") : tr("40 根 K 线精读");
      const status: CertificateSectionItem["status"] = !vis.recognized
        ? "fail"
        : vis.correct || ans >= ansMax * 0.6
          ? "pass"
          : "warn";
      const headline = vis.recognized
        ? tr("连通 · 精读 {a}/{b}", { a: Math.round(ans), b: ansMax })
        : tr("未识别图像");
      const precisionNote = vis.correct
        ? tr("读数精确命中")
        : vis.half
          ? tr("读数落入半分区间")
          : vis.recognized
            ? tr("已接收图像，数值精读偏低")
            : tr("上游未传图或模型无法识别");
      items.push({
        key: "vision",
        title: tr("识图能力"),
        status,
        headline,
        detail: clipText([chartTag, precisionNote, vis.note || ""].filter(Boolean).join(" · "), 76),
        scoreLabel,
      });
    }
  }

  // 8. 推理表现 (iq)
  if (v.iq) {
    const iq = v.iq;
    const scoreLabel = isChannelMode ? tr("能力实测") : partScore(["iq"], tr("能力实测"));
    const qs = (iq.per_question ?? []).filter((q) => !q.skipped);
    const totalQ = iq.total_questions || qs.length;
    const errQ = qs.filter((q) => Boolean(q.error)).length;
    const passedQ = qs.filter((q) => !q.error && q.max > 0 && q.earned >= q.max).length;
    const halfQ = qs.filter((q) => !q.error && q.half).length;

    if (iq.error || (qs.length > 0 && errQ * 2 > qs.length)) {
      items.push({
        key: "iq",
        title: tr("推理表现"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(iq.error || tr("{a}/{b} 题请求失败", { a: errQ, b: qs.length }), 72),
        scoreLabel,
      });
    } else if (safeFinite(iq.score) !== null) {
      const s = Math.round(iq.score!);
      const maxS = iq.max || 100;
      const status: CertificateSectionItem["status"] = s >= 70 ? "pass" : s >= 40 ? "warn" : "fail";
      const headline =
        totalQ > 0
          ? tr("{s}/{m} · {p}/{t} 题全对", { s, m: maxS, p: passedQ, t: totalQ })
          : tr("{s}/{m}", { s, m: maxS });
      const parts: string[] = [];
      if (halfQ > 0) parts.push(tr("另 {n} 题半分", { n: halfQ }));
      parts.push(
        iq.complete
          ? tr("模型原生编码推理实测，不计入渠道总分")
          : tr("已答 {d}/{t} 题（未完整收卷）", { d: iq.done_count ?? qs.length - errQ, t: totalQ }),
      );
      items.push({
        key: "iq",
        title: tr("推理表现"),
        status,
        headline,
        detail: clipText(parts.join(" · "), 76),
        scoreLabel,
      });
    }
  }

  // 9a. 缓存读写 (cache)
  if (v.cache) {
    const c = v.cache;
    const scoreLabel = partScore(["cache"]);
    if (c.error) {
      items.push({
        key: "cache",
        title: tr("缓存读写"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(c.error, 72),
        scoreLabel,
      });
    } else {
      const status: CertificateSectionItem["status"] =
        c.pass === true ? "pass" : c.pass === false ? "fail" : "info";
      const readVal = safeFinite(c.actual_read) ?? 0;
      const headlineBase =
        status === "pass" ? tr("衔接通过") : status === "fail" ? tr("未命中衔接") : tr("状态未知");
      items.push({
        key: "cache",
        title: tr("缓存读写"),
        status,
        headline: readVal > 0 ? `${headlineBase} · 读 ${formatNumber(readVal)}` : headlineBase,
        detail: clipText(
          c.reason || tr("预期读取 {e} tok，实测读取 {a} tok", { e: formatNumber(c.expected_read), a: formatNumber(c.actual_read) }),
          76,
        ),
        scoreLabel,
      });
    }
  }

  // 9b. 强制缓存 (force_cache)
  if (v.force_cache) {
    const fc = v.force_cache;
    const scoreLabel = partScore(["forcecache", "force_cache"], tr("渠道特征"));
    if (fc.error) {
      items.push({
        key: "force_cache",
        title: tr("强制缓存检测"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(fc.error, 72),
        scoreLabel,
      });
    } else {
      const status: CertificateSectionItem["status"] =
        fc.forced === true ? "warn" : fc.forced === false ? "pass" : "info";
      items.push({
        key: "force_cache",
        title: tr("强制缓存检测"),
        status,
        headline:
          fc.forced === true
            ? tr("检测到强制缓存")
            : fc.forced === false
              ? tr("原生透传")
              : tr("未定"),
        detail: clipText(
          fc.conclusion ||
            fc.note ||
            (fc.forced === true ? tr("未传 cache_control 仍被记为缓存读写") : tr("未发现渠道强制注入缓存标记")),
          76,
        ),
        scoreLabel,
      });
    }
  }

  // 9c. 多轮对话缓存 (conversation)
  if (v.conversation) {
    const conv = v.conversation;
    const scoreLabel = partScore(["conversation"], tr("多轮实测"));
    const status: CertificateSectionItem["status"] =
      conv.pass === true ? "pass" : conv.pass === false ? "fail" : "info";
    items.push({
      key: "conversation",
      title: tr("多轮对话缓存"),
      status,
      headline: tr("{r} 轮 · 命中 {h} · 断链 {d}", {
        r: conv.rounds || 0,
        h: conv.hits || 0,
        d: conv.drops || 0,
      }),
      detail: clipText(
        conv.reason ||
          (conv.drops === 0 ? tr("多轮上下文缓存持续衔接，无切池断链") : tr("多轮对话期间发生 {d} 次缓存掉落", { d: conv.drops })),
        76,
      ),
      scoreLabel,
    });
  }

  // 10. Token 膨胀检测 (token_inflation)
  if (v.token_inflation) {
    const ti = v.token_inflation;
    const scoreLabel = tr("不计主分");
    if (ti.error) {
      items.push({
        key: "token_inflation",
        title: tr("Token 膨胀检测"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(ti.error, 72),
        scoreLabel,
      });
    } else {
      const inVal = ti.payload_input_inflation_pct ?? ti.delta_input_inflation_pct ?? ti.input_inflation_pct;
      const outVal = ti.echo_output_inflation_pct ?? ti.output_inflation_pct;
      const status: CertificateSectionItem["status"] =
        ti.status === "normal"
          ? "pass"
          : ti.status === "elevated"
            ? "warn"
            : ti.status === "inflated"
              ? "fail"
              : "info";
      const label =
        ti.status === "normal"
          ? tr("计量正常")
          : ti.status === "elevated"
            ? tr("轻微偏高")
            : ti.status === "inflated"
              ? tr("明显膨胀")
              : tr("未定");
      const overhead = safeFinite(ti.fixed_overhead);
      const bits: string[] = [];
      if (overhead !== null) bits.push(tr("固定开销 ≈ {n} tok", { n: Math.round(overhead) }));
      if (ti.pool_hop_detected) bits.push(tr("疑似多轮切池"));
      if (ti.reason) bits.push(ti.reason);
      items.push({
        key: "token_inflation",
        title: tr("Token 膨胀检测"),
        status,
        headline: `${label} · ${tr("入")} ${formatPct(inVal)} / ${tr("出")} ${formatPct(outVal)}`,
        detail: clipText(bits.filter(Boolean).join(" · ") || tr("多轮守恒计量符合预期"), 76),
        scoreLabel,
      });
    }
  }

  // 11. 知识截止日期 (knowledge)
  if (v.knowledge) {
    const k = v.knowledge;
    const scoreLabel = tr("仅展示");
    if (k.error) {
      items.push({
        key: "knowledge",
        title: tr("知识截止日期"),
        status: "skip",
        headline: tr("请求失败"),
        detail: clipText(k.error, 72),
        scoreLabel,
      });
    } else if (k.status === "refused") {
      items.push({
        key: "knowledge",
        title: tr("知识截止日期"),
        status: "skip",
        headline: tr("知识问答被拒（不计分）"),
        detail: clipText(
          tr("模型或通道策略拒绝了知识截止问答（常见于编程专用或严格风控模型，属正常行为，不计分）。"),
          76,
        ),
        scoreLabel,
      });
    } else {
      const cutoff = k.label || k.cutoff || tr("未判定");
      const status: CertificateSectionItem["status"] = k.web_suspect
        ? "warn"
        : k.label || k.cutoff
          ? "info"
          : "skip";
      const bits: string[] = [];
      if (typeof k.correct === "number" && typeof k.total === "number" && k.total > 0) {
        bits.push(tr("锚点命中 {a}/{b}", { a: k.correct, b: k.total }));
      }
      if (k.web_suspect) bits.push(tr("疑似暗开联网"));
      if (k.reason) bits.push(k.reason);
      items.push({
        key: "knowledge",
        title: tr("知识截止日期"),
        status,
        headline: cutoff,
        detail: clipText(bits.filter(Boolean).join(" · ") || tr("通过时间锚点事件探测知识边界"), 76),
        scoreLabel,
      });
    }
  }

  // 12. 反作弊审计 (anticheat)
  if (v.anticheat || v.total) {
    const ac = v.anticheat;
    const signals = ac?.signals ?? [];
    const warnings = ac?.warnings ?? [];
    const detected = Boolean(
      (ac?.detected && signals.length > 0) || v.thinking?.sig_forged || v.thinking?.replay_confessed,
    );
    if (!detected) {
      items.push({
        key: "anticheat",
        title: tr("反作弊审计"),
        status: "pass",
        headline:
          warnings.length > 0
            ? tr("0 实锤 · {n} 项待观察", { n: warnings.length })
            : tr("0 信号 · 清白"),
        detail:
          warnings.length > 0
            ? clipText(
                tr("未检出实锤作假，但记录到 {n} 项待观察软警示", { n: warnings.length }),
                76,
              )
            : tr("未检出回放、伪造签名、区间劫持或查表作假特征"),
        scoreLabel: tr("风控核验"),
      });
    } else {
      const count = Math.max(signals.length, ac?.confirmed_count ?? 0, 1);
      const summary =
        signals.length > 0
          ? signals.map((s) => `[${s.severity || "high"}] ${tr(s.title)}`).join("；")
          : ac?.summary || tr("探针原始证据命中针对性作假");
      items.push({
        key: "anticheat",
        title: tr("反作弊审计"),
        status: "fail",
        headline: tr("命中 {n} 项作假信号", { n: count }),
        detail: clipText(summary, 76),
        scoreLabel: tr("已触发零分"),
      });
    }
  }

  return items;
}

// ---- Luxury Appraisal Certificate Canvas Renderer (1200px @ 2x HiDPI) -----

interface ThemePalette {
  paper: string;
  paperTop: string;
  paperBottom: string;
  card: string;
  cardAlt: string;
  cardBorder: string;
  ink: string;
  inkSub: string;
  inkMuted: string;
  accent: string;
  accentLine: string;
  accentSoft: string;
  watermark: string;
  gaugeTrack: string;
  status: Record<
    CertificateSectionItem["status"],
    { fg: string; bg: string; border: string; bar: string }
  >;
}

type CertificateAccentId =
  | "mono"
  | "cobalt"
  | "mint"
  | "orange"
  | "brass"
  | "fjord"
  | "rosewood"
  | "indigo";

const CERTIFICATE_ACCENT_HEX: Record<CertificateAccentId, { light: string; dark: string }> = {
  mono: { light: "#3F4450", dark: "#C8CDD8" },
  cobalt: { light: "#1C54B8", dark: "#76ABFF" },
  mint: { light: "#0E6E64", dark: "#5ECBB9" },
  orange: { light: "#A63D16", dark: "#EF9464" },
  brass: { light: "#7C530E", dark: "#DEB862" },
  fjord: { light: "#0F6482", dark: "#66C2E0" },
  rosewood: { light: "#9E2954", dark: "#EB88AB" },
  indigo: { light: "#384699", dark: "#91A2F0" },
};

export function normalizeCertificateAccent(accent?: string): CertificateAccentId {
  const key = (accent || "").trim().toLowerCase();
  if (key in CERTIFICATE_ACCENT_HEX) {
    return key as CertificateAccentId;
  }
  return "brass";
}

function hexToRgba(hex: string, alpha: number): string {
  const clean = hex.replace(/^#/, "");
  const r = parseInt(clean.slice(0, 2), 16);
  const g = parseInt(clean.slice(2, 4), 16);
  const b = parseInt(clean.slice(4, 6), 16);
  return `rgba(${r}, ${g}, ${b}, ${alpha})`;
}

const LIGHT_THEME: ThemePalette = {
  paper: "#FAF8F3",
  paperTop: "#FCFBF7",
  paperBottom: "#F5F0E4",
  card: "#FFFFFF",
  cardAlt: "#F4EFE3",
  cardBorder: "#E5DCC8",
  ink: "#14171C",
  inkSub: "#414855",
  inkMuted: "#596170",
  accent: "#7C530E",
  accentLine: "rgba(124, 83, 14, 0.36)",
  accentSoft: "rgba(124, 83, 14, 0.09)",
  watermark: "rgba(124, 83, 14, 0.045)",
  gaugeTrack: "#E9E2D2",
  status: {
    pass: { fg: "#147A4E", bg: "#EBF7F1", border: "#B7E2CE", bar: "#178958" },
    warn: { fg: "#945005", bg: "#FDF4E6", border: "#EDD1A0", bar: "#D47B14" },
    fail: { fg: "#B82824", bg: "#FCECEC", border: "#EBB8B6", bar: "#CC312D" },
    info: { fg: "#235587", bg: "#ECF3FA", border: "#BDD4EB", bar: "#2E6AA5" },
    skip: { fg: "#555C69", bg: "#F2F3F5", border: "#D9DDE3", bar: "#9CA3AF" },
  },
};

const DARK_THEME: ThemePalette = {
  paper: "#0F1216",
  paperTop: "#13171E",
  paperBottom: "#0B0E12",
  card: "#161B23",
  cardAlt: "#1D232E",
  cardBorder: "#2A3240",
  ink: "#F2F4F8",
  inkSub: "#B8C1D0",
  inkMuted: "#8D98AA",
  accent: "#DEB862",
  accentLine: "rgba(222, 184, 98, 0.36)",
  accentSoft: "rgba(222, 184, 98, 0.13)",
  watermark: "rgba(222, 184, 98, 0.045)",
  gaugeTrack: "#242B37",
  status: {
    pass: { fg: "#34D399", bg: "rgba(52, 211, 153, 0.12)", border: "rgba(52, 211, 153, 0.32)", bar: "#34D399" },
    warn: { fg: "#FBBF24", bg: "rgba(251, 191, 36, 0.12)", border: "rgba(251, 191, 36, 0.32)", bar: "#FBBF24" },
    fail: { fg: "#F87171", bg: "rgba(248, 113, 113, 0.13)", border: "rgba(248, 113, 113, 0.34)", bar: "#F87171" },
    info: { fg: "#60A5FA", bg: "rgba(96, 165, 250, 0.12)", border: "rgba(96, 165, 250, 0.30)", bar: "#60A5FA" },
    skip: { fg: "#94A3B8", bg: "rgba(148, 163, 184, 0.10)", border: "rgba(148, 163, 184, 0.24)", bar: "#64748B" },
  },
};

export function resolveCertificatePalette(theme?: "light" | "dark", accent?: string): ThemePalette {
  const isDark = theme === "dark";
  const base = isDark ? DARK_THEME : LIGHT_THEME;
  const accentId = normalizeCertificateAccent(accent);
  const accentHex = isDark
    ? CERTIFICATE_ACCENT_HEX[accentId].dark
    : CERTIFICATE_ACCENT_HEX[accentId].light;
  return {
    ...base,
    accent: accentHex,
    accentLine: hexToRgba(accentHex, 0.36),
    accentSoft: hexToRgba(accentHex, isDark ? 0.13 : 0.09),
    watermark: hexToRgba(accentHex, 0.045),
  };
}

const FONT_SANS =
  '"PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", "Noto Sans SC", -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';
const FONT_SERIF =
  '"Songti SC", "Noto Serif SC", "STSong", "SimSun", Georgia, "Times New Roman", serif';
const FONT_MONO =
  '"JetBrains Mono", "SF Mono", "Cascadia Mono", Consolas, Menlo, monospace';

function roundedRectPath(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  r: number,
): void {
  const rad = Math.max(0, Math.min(r, w / 2, h / 2));
  ctx.beginPath();
  ctx.moveTo(x + rad, y);
  ctx.arcTo(x + w, y, x + w, y + h, rad);
  ctx.arcTo(x + w, y + h, x, y + h, rad);
  ctx.arcTo(x, y + h, x, y, rad);
  ctx.arcTo(x, y, x + w, y, rad);
  ctx.closePath();
}

function fitTextSingleLine(ctx: CanvasRenderingContext2D, text: string, maxWidth: number): string {
  const clean = cleanInline(text);
  if (ctx.measureText(clean).width <= maxWidth) return clean;
  const ellipsis = "…";
  const ellW = ctx.measureText(ellipsis).width;
  if (maxWidth <= ellW) return ellipsis;
  let lo = 0;
  let hi = clean.length;
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1;
    if (ctx.measureText(clean.slice(0, mid)).width + ellW <= maxWidth) lo = mid;
    else hi = mid - 1;
  }
  return clean.slice(0, lo) + ellipsis;
}

function wrapTextLines(
  ctx: CanvasRenderingContext2D,
  text: string,
  maxWidth: number,
  maxLines: number,
): string[] {
  const clean = cleanInline(text);
  if (!clean || maxLines <= 0) return [];
  const lines: string[] = [];
  let cursor = 0;

  while (cursor < clean.length && lines.length < maxLines) {
    if (lines.length === maxLines - 1) {
      lines.push(fitTextSingleLine(ctx, clean.slice(cursor), maxWidth));
      break;
    }
    let lo = 1;
    let hi = clean.length - cursor;
    while (lo < hi) {
      const mid = (lo + hi + 1) >> 1;
      if (ctx.measureText(clean.slice(cursor, cursor + mid)).width <= maxWidth) lo = mid;
      else hi = mid - 1;
    }
    let take = lo;
    // Prefer breaking at space if inside ASCII text and reasonably close to line end
    if (cursor + take < clean.length) {
      const slice = clean.slice(cursor, cursor + take);
      const lastSpace = slice.lastIndexOf(" ");
      if (lastSpace > Math.floor(take * 0.6)) {
        take = lastSpace;
      }
    }
    lines.push(clean.slice(cursor, cursor + take).trimEnd());
    cursor += take;
    while (cursor < clean.length && clean[cursor] === " ") cursor++;
  }
  return lines;
}

function drawPill(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  text: string,
  opts: {
    font: string;
    fg: string;
    bg: string;
    border?: string;
    px?: number;
    h?: number;
    maxWidth?: number;
    alignRight?: boolean;
  },
): number {
  const px = opts.px ?? 10;
  const h = opts.h ?? 24;
  ctx.save();
  ctx.font = opts.font;
  const innerMax = opts.maxWidth ? Math.max(24, opts.maxWidth - px * 2) : 9999;
  const label = fitTextSingleLine(ctx, text, innerMax);
  const w = Math.ceil(ctx.measureText(label).width + px * 2);
  const left = opts.alignRight ? x - w : x;

  roundedRectPath(ctx, left, y, w, h, h / 2);
  ctx.fillStyle = opts.bg;
  ctx.fill();
  if (opts.border) {
    ctx.strokeStyle = opts.border;
    ctx.lineWidth = 1;
    ctx.stroke();
  }
  ctx.fillStyle = opts.fg;
  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  ctx.fillText(label, left + px, y + h / 2 + 0.5);
  ctx.restore();
  return w;
}

function drawCrestEmblem(ctx: CanvasRenderingContext2D, x: number, y: number, size: number, pal: ThemePalette): void {
  ctx.save();
  const cx = x + size / 2;
  const cy = y + size / 2;

  // Outer heraldic shield
  ctx.beginPath();
  ctx.moveTo(cx, y + 2);
  ctx.lineTo(x + size - 4, y + 9);
  ctx.lineTo(x + size - 4, y + size * 0.54);
  ctx.quadraticCurveTo(x + size - 5, y + size - 9, cx, y + size - 2);
  ctx.quadraticCurveTo(x + 5, y + size - 9, x + 4, y + size * 0.54);
  ctx.lineTo(x + 4, y + 9);
  ctx.closePath();
  ctx.fillStyle = pal.accentSoft;
  ctx.fill();
  ctx.strokeStyle = pal.accent;
  ctx.lineWidth = 1.8;
  ctx.stroke();

  // Inner shield hairline
  ctx.beginPath();
  ctx.moveTo(cx, y + 7);
  ctx.lineTo(x + size - 9, y + 12.5);
  ctx.lineTo(x + size - 9, y + size * 0.52);
  ctx.quadraticCurveTo(x + size - 9.5, y + size - 13, cx, y + size - 7.5);
  ctx.quadraticCurveTo(x + 9.5, y + size - 13, x + 9, y + size * 0.52);
  ctx.lineTo(x + 9, y + 12.5);
  ctx.closePath();
  ctx.strokeStyle = pal.accentLine;
  ctx.lineWidth = 0.9;
  ctx.stroke();

  // Geometric droplet + check diamond inside shield
  ctx.beginPath();
  ctx.moveTo(cx, cy - 11);
  ctx.quadraticCurveTo(cx + 10, cy + 1, cx, cy + 10);
  ctx.quadraticCurveTo(cx - 10, cy + 1, cx, cy - 11);
  ctx.closePath();
  ctx.fillStyle = pal.accent;
  ctx.fill();

  ctx.beginPath();
  ctx.moveTo(cx, cy - 4.5);
  ctx.lineTo(cx + 3.5, cy + 1);
  ctx.lineTo(cx, cy + 5.5);
  ctx.lineTo(cx - 3.5, cy + 1);
  ctx.closePath();
  ctx.fillStyle = pal.paper;
  ctx.fill();

  ctx.restore();
}

function drawCornerOrnaments(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  w: number,
  h: number,
  pal: ThemePalette,
): void {
  const corners = [
    { cx: x, cy: y, sx: 1, sy: 1 },
    { cx: x + w, cy: y, sx: -1, sy: 1 },
    { cx: x, cy: y + h, sx: 1, sy: -1 },
    { cx: x + w, cy: y + h, sx: -1, sy: -1 },
  ];
  ctx.save();
  ctx.strokeStyle = pal.accent;
  ctx.fillStyle = pal.accent;
  ctx.lineWidth = 1.6;
  for (const c of corners) {
    ctx.beginPath();
    ctx.moveTo(c.cx, c.cy + c.sy * 18);
    ctx.lineTo(c.cx, c.cy);
    ctx.lineTo(c.cx + c.sx * 18, c.cy);
    ctx.stroke();

    // Small diamond accent inside each corner
    const dx = c.cx + c.sx * 7;
    const dy = c.cy + c.sy * 7;
    ctx.beginPath();
    ctx.moveTo(dx, dy - 2.6);
    ctx.lineTo(dx + 2.6, dy);
    ctx.lineTo(dx, dy + 2.6);
    ctx.lineTo(dx - 2.6, dy);
    ctx.closePath();
    ctx.fill();
  }
  ctx.restore();
}

function drawStar5(ctx: CanvasRenderingContext2D, cx: number, cy: number, outerR: number, innerR: number): void {
  ctx.beginPath();
  for (let i = 0; i < 10; i++) {
    const r = i % 2 === 0 ? outerR : innerR;
    const a = -Math.PI / 2 + (i * Math.PI) / 5;
    const px = cx + Math.cos(a) * r;
    const py = cy + Math.sin(a) * r;
    if (i === 0) ctx.moveTo(px, py);
    else ctx.lineTo(px, py);
  }
  ctx.closePath();
  ctx.fill();
}

function drawArcText(
  ctx: CanvasRenderingContext2D,
  text: string,
  radius: number,
  centerAngle: number,
  stepAngle: number,
  bottomArc: boolean,
): void {
  const chars = text.split("");
  const totalSpan = stepAngle * (chars.length - 1);
  const startAngle = bottomArc ? centerAngle + totalSpan / 2 : centerAngle - totalSpan / 2;

  for (let i = 0; i < chars.length; i++) {
    const angle = bottomArc ? startAngle - i * stepAngle : startAngle + i * stepAngle;
    ctx.save();
    ctx.rotate(angle);
    ctx.translate(0, bottomArc ? radius : -radius);
    ctx.fillText(chars[i], 0, 0);
    ctx.restore();
  }
}

function drawOfficialStampSeal(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  radius: number,
  title: string,
  sub: string,
  color: string,
): void {
  ctx.save();
  ctx.translate(cx, cy);
  ctx.rotate((-14 * Math.PI) / 180);
  ctx.globalAlpha = 0.88;
  ctx.strokeStyle = color;
  ctx.fillStyle = color;

  // Outer thick ring
  ctx.beginPath();
  ctx.arc(0, 0, radius, 0, Math.PI * 2);
  ctx.lineWidth = 3.2;
  ctx.stroke();

  // Outer inner hairline
  ctx.beginPath();
  ctx.arc(0, 0, radius - 5.5, 0, Math.PI * 2);
  ctx.lineWidth = 1;
  ctx.stroke();

  // Inner circle frame
  ctx.beginPath();
  ctx.arc(0, 0, radius - 26, 0, Math.PI * 2);
  ctx.lineWidth = 1.2;
  ctx.stroke();

  // Curved top and bottom legend
  ctx.font = `700 9.5px ${FONT_MONO}`;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  drawArcText(ctx, "CHANSHUI.DEV", radius - 15.5, 0, 0.135, false);
  drawArcText(ctx, "OFFICIAL APPRAISAL", radius - 15.5, 0, 0.102, true);

  // Side stars at 9 o'clock and 3 o'clock
  drawStar5(ctx, -(radius - 15.5), 0, 4.4, 1.9);
  drawStar5(ctx, radius - 15.5, 0, 4.4, 1.9);

  // Center seal text
  ctx.font = `700 18.5px ${FONT_SERIF}`;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  const fittedTitle = fitTextSingleLine(ctx, title, (radius - 29) * 1.92);
  ctx.fillText(fittedTitle, 0, -5);

  ctx.font = `700 8.5px ${FONT_MONO}`;
  ctx.fillText(sub, 0, 14);

  ctx.restore();
}

function drawGauge(
  ctx: CanvasRenderingContext2D,
  cx: number,
  cy: number,
  r: number,
  score: number,
  max: number,
  label: string,
  color: string,
  pal: ThemePalette,
): void {
  const startAngle = (135 * Math.PI) / 180;
  const sweep = (270 * Math.PI) / 180;
  const ratio = Math.min(1, Math.max(0, max > 0 ? score / max : 0));

  ctx.save();
  // Track arc
  ctx.beginPath();
  ctx.arc(cx, cy, r, startAngle, startAngle + sweep);
  ctx.strokeStyle = pal.gaugeTrack;
  ctx.lineWidth = 10;
  ctx.lineCap = "round";
  ctx.stroke();

  // Subtle inner dotted tick ring
  ctx.beginPath();
  ctx.arc(cx, cy, r - 12, startAngle, startAngle + sweep);
  ctx.setLineDash([1.8, 6]);
  ctx.strokeStyle = pal.accentLine;
  ctx.lineWidth = 1.2;
  ctx.stroke();
  ctx.setLineDash([]);

  // Filled score arc
  if (ratio > 0) {
    ctx.beginPath();
    ctx.arc(cx, cy, r, startAngle, startAngle + sweep * ratio);
    ctx.strokeStyle = color;
    ctx.lineWidth = 10;
    ctx.lineCap = "round";
    ctx.stroke();
  }

  // Score numeral
  ctx.fillStyle = color;
  ctx.font = `700 40px ${FONT_MONO}`;
  ctx.textAlign = "center";
  ctx.textBaseline = "middle";
  ctx.fillText(String(score), cx, cy - 4);

  ctx.fillStyle = pal.inkMuted;
  ctx.font = `600 12px ${FONT_MONO}`;
  ctx.fillText(`/ ${max}`, cx, cy + 23);

  ctx.fillStyle = pal.inkSub;
  ctx.font = `600 12.5px ${FONT_SANS}`;
  ctx.fillText(label, cx, cy + r + 18);

  ctx.restore();
}

function drawShieldCheckIcon(
  ctx: CanvasRenderingContext2D,
  x: number,
  y: number,
  size: number,
  color: string,
): void {
  ctx.save();
  const cx = x + size / 2;
  ctx.beginPath();
  ctx.moveTo(cx, y + 1);
  ctx.lineTo(x + size - 2, y + 4.5);
  ctx.lineTo(x + size - 2, y + size * 0.56);
  ctx.quadraticCurveTo(x + size - 3, y + size - 4, cx, y + size - 1);
  ctx.quadraticCurveTo(x + 3, y + size - 4, x + 2, y + size * 0.56);
  ctx.lineTo(x + 2, y + 4.5);
  ctx.closePath();
  ctx.strokeStyle = color;
  ctx.lineWidth = 1.6;
  ctx.stroke();

  ctx.beginPath();
  ctx.moveTo(x + size * 0.3, y + size * 0.52);
  ctx.lineTo(x + size * 0.45, y + size * 0.67);
  ctx.lineTo(x + size * 0.72, y + size * 0.37);
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  ctx.stroke();
  ctx.restore();
}

export function renderCertificateCanvas(input: CertificateInput): HTMLCanvasElement {
  if (typeof document === "undefined") {
    throw new Error("renderCertificateCanvas requires a browser DOM environment");
  }
  const tr = getTr(input);
  const pal = resolveCertificatePalette(input.theme, input.accent);
  const cert = resolveCertMeta(input);
  const summary = resolveSummary(input);
  const sections = extractCertificateSections(input);

  const W = 1200;
  const SCALE = 2;
  const CX = 64;
  const CW = W - CX * 2; // 1072px

  const topFindings = summary.findings.slice(0, 3);
  const hasCap = Boolean(summary.capability);
  const hasUsage = Boolean(input.verdict.usage && input.verdict.usage.total_tokens > 0);

  // Dynamic Band 2 height so findings + capability + usage NEVER crowd or clip
  const band1Y = 62;
  const band1H = 112;
  const divider1Y = band1Y + band1H + 14;

  const band2Y = divider1Y + 18;
  let centerContentH = 38 + 42; // headline + 2-line guidance
  if (topFindings.length > 0) centerContentH += 10 + topFindings.length * 22;
  if (hasCap) centerContentH += 14 + 38;
  if (hasUsage) centerContentH += 10 + 20;
  const band2H = Math.max(216, centerContentH + 40);

  const band3HeaderY = band2Y + band2H + 26;
  const band3GridY = band3HeaderY + 34;
  const colGap = 16;
  const colW = (CW - colGap) / 2; // 528px
  const cardH = 88;
  const rowGap = 12;
  const rows = Math.max(1, Math.ceil(sections.length / 2));
  const band3GridH = sections.length > 0 ? rows * cardH + (rows - 1) * rowGap : 64;

  const band4Y = band3GridY + band3GridH + 26;
  const band4H = 208;
  const H = band4Y + band4H + 56;

  const canvas = document.createElement("canvas");
  canvas.width = W * SCALE;
  canvas.height = H * SCALE;
  const ctx = canvas.getContext("2d");
  if (!ctx) {
    throw new Error("Failed to acquire 2D canvas context");
  }
  ctx.scale(SCALE, SCALE);

  // 0. Paper background + subtle vertical archival tone
  const bgGrad = ctx.createLinearGradient(0, 0, 0, H);
  bgGrad.addColorStop(0, pal.paperTop);
  bgGrad.addColorStop(1, pal.paperBottom);
  ctx.fillStyle = bgGrad;
  ctx.fillRect(0, 0, W, H);

  // Security micro-watermark clipped inside inner certificate border
  ctx.save();
  ctx.beginPath();
  ctx.rect(38, 38, W - 76, H - 76);
  ctx.clip();
  ctx.translate(W / 2, H / 2);
  ctx.rotate((-24 * Math.PI) / 180);
  ctx.fillStyle = pal.watermark;
  ctx.font = `700 13px ${FONT_MONO}`;
  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  const wmLine = "CHANSHUI.DEV OFFICIAL CERTIFICATE   ·   ";
  const wmW = Math.max(240, ctx.measureText(wmLine).width);
  const diag = Math.hypot(W, H);
  for (let wy = -diag / 2; wy <= diag / 2; wy += 64) {
    const offset = ((Math.round(wy / 64) % 2) * wmW) / 2;
    for (let wx = -diag / 2 - wmW; wx <= diag / 2; wx += wmW) {
      ctx.fillText(wmLine, wx + offset, wy);
    }
  }
  ctx.restore();

  // Double certificate frame + corner ornaments
  ctx.strokeStyle = pal.accent;
  ctx.lineWidth = 1.6;
  ctx.strokeRect(28, 28, W - 56, H - 56);

  ctx.strokeStyle = pal.accentLine;
  ctx.lineWidth = 0.9;
  ctx.strokeRect(38, 38, W - 76, H - 76);
  drawCornerOrnaments(ctx, 38, 38, W - 76, H - 76, pal);

  // ---- Band 1: Official Masthead ------------------------------------------
  drawCrestEmblem(ctx, CX, band1Y + 4, 50, pal);

  ctx.fillStyle = pal.ink;
  ctx.font = `700 28px ${FONT_SERIF}`;
  ctx.textAlign = "left";
  ctx.textBaseline = "top";
  ctx.fillText(tr("模型通道真实度鉴定证书"), CX + 64, band1Y + 2);

  ctx.fillStyle = pal.accent;
  ctx.font = `700 11px ${FONT_MONO}`;
  ctx.fillText("CHANSHUI.DEV  ·  MODEL CHANNEL AUTHENTICITY CERTIFICATE", CX + 65, band1Y + 38);

  // Model capsule + optional site alias + protocol tag
  let pillX = CX + 64;
  const pillY = band1Y + 62;
  pillX +=
    drawPill(ctx, pillX, pillY, `${tr("目标模型")} · ${input.model || "—"}`, {
      font: `700 12.5px ${FONT_MONO}`,
      fg: pal.ink,
      bg: pal.card,
      border: pal.cardBorder,
      h: 28,
      px: 12,
      maxWidth: 420,
    }) + 8;

  if (input.siteAlias && input.siteAlias.trim()) {
    pillX +=
      drawPill(ctx, pillX, pillY, `${tr("站点标记")} · ${input.siteAlias.trim()}`, {
        font: `600 12px ${FONT_SANS}`,
        fg: pal.accent,
        bg: pal.accentSoft,
        border: pal.accentLine,
        h: 28,
        px: 11,
        maxWidth: 190,
      }) + 8;
  }

  if (input.verdict.protocol) {
    drawPill(ctx, pillX, pillY, input.verdict.protocol.toUpperCase(), {
      font: `600 11px ${FONT_MONO}`,
      fg: pal.inkMuted,
      bg: pal.cardAlt,
      border: pal.cardBorder,
      h: 28,
      px: 10,
      maxWidth: 120,
    });
  }

  // Right-aligned Certificate No. & Issued Timestamp
  const rightX = CX + CW;
  ctx.textAlign = "right";
  ctx.fillStyle = pal.inkMuted;
  ctx.font = `600 10px ${FONT_MONO}`;
  ctx.fillText("CERTIFICATE NO.", rightX, band1Y + 6);

  ctx.fillStyle = pal.ink;
  ctx.font = `700 17.5px ${FONT_MONO}`;
  ctx.fillText(cert.certNo, rightX, band1Y + 23);

  ctx.fillStyle = pal.inkSub;
  ctx.font = `500 12px ${FONT_SANS}`;
  ctx.fillText(`${tr("签发时间")} · ${cert.issuedAt}`, rightX, band1Y + 50);

  if (cert.signed) {
    drawPill(ctx, rightX, band1Y + 72, `${tr("官方签章")} · ${cert.sig.slice(0, 16)}`, {
      font: `600 11px ${FONT_MONO}`,
      fg: pal.status.pass.fg,
      bg: pal.status.pass.bg,
      border: pal.status.pass.border,
      h: 24,
      px: 10,
      alignRight: true,
    });
  }

  // Ornamental divider
  ctx.strokeStyle = pal.accentLine;
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(CX, divider1Y);
  ctx.lineTo(W / 2 - 14, divider1Y);
  ctx.moveTo(W / 2 + 14, divider1Y);
  ctx.lineTo(CX + CW, divider1Y);
  ctx.stroke();

  ctx.fillStyle = pal.accent;
  ctx.beginPath();
  ctx.moveTo(W / 2, divider1Y - 5);
  ctx.lineTo(W / 2 + 5, divider1Y);
  ctx.lineTo(W / 2, divider1Y + 5);
  ctx.lineTo(W / 2 - 5, divider1Y);
  ctx.closePath();
  ctx.fill();

  // ---- Band 2: Core Verdict, Gauge, Capability Bar & Official Stamp Seal --
  roundedRectPath(ctx, CX, band2Y, CW, band2H, 14);
  ctx.fillStyle = pal.card;
  ctx.fill();
  ctx.strokeStyle = pal.cardBorder;
  ctx.lineWidth = 1.2;
  ctx.stroke();

  const toneColor =
    summary.tone === "ok"
      ? pal.status.pass.fg
      : summary.tone === "warn"
        ? pal.status.warn.fg
        : summary.tone === "bad"
          ? pal.status.fail.fg
          : summary.tone === "muted"
            ? pal.status.skip.fg
            : pal.accent;

  // Left: 270° circular gauge
  const gaugeCx = CX + 108;
  const gaugeCy = band2Y + band2H / 2 - 8;
  drawGauge(
    ctx,
    gaugeCx,
    gaugeCy,
    62,
    summary.score,
    summary.max,
    summary.isChannelMode ? tr("渠道真实度") : tr("综合得分"),
    toneColor,
    pal,
  );

  // Subtle vertical separator between gauge and center text
  ctx.strokeStyle = pal.cardBorder;
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(CX + 212, band2Y + 22);
  ctx.lineTo(CX + 212, band2Y + band2H - 22);
  ctx.stroke();

  // Center: Verdict headline + buying guidance + top 3 findings + capability pill bar + usage
  const midX = CX + 236;
  const midW = 588;
  let curY = band2Y + 22;

  ctx.textAlign = "left";
  ctx.textBaseline = "top";
  ctx.fillStyle = toneColor;
  ctx.font = `700 25px ${FONT_SANS}`;
  ctx.fillText(fitTextSingleLine(ctx, summary.headline, midW), midX, curY);
  curY += 35;

  ctx.fillStyle = pal.inkSub;
  ctx.font = `500 13px ${FONT_SANS}`;
  const guideLines = wrapTextLines(ctx, summary.guidance, midW, 2);
  for (const line of guideLines) {
    ctx.fillText(line, midX, curY);
    curY += 19;
  }

  if (topFindings.length > 0) {
    curY += 8;
    for (const f of topFindings) {
      const dotColor =
        f.tone === "bad" ? pal.status.fail.fg : f.tone === "warn" ? pal.status.warn.fg : pal.status.info.fg;
      ctx.fillStyle = dotColor;
      ctx.beginPath();
      ctx.arc(midX + 5, curY + 7.5, 3.5, 0, Math.PI * 2);
      ctx.fill();

      ctx.fillStyle = pal.ink;
      ctx.font = `500 12.5px ${FONT_SANS}`;
      ctx.fillText(fitTextSingleLine(ctx, f.text, midW - 18), midX + 16, curY);
      curY += 22;
    }
  }

  if (summary.capability) {
    const cap = summary.capability;
    curY += 12;
    const capH = 36;
    roundedRectPath(ctx, midX, curY, midW, capH, 9);
    ctx.fillStyle = pal.cardAlt;
    ctx.fill();
    ctx.strokeStyle = cap.lowAlert ? pal.status.warn.border : pal.cardBorder;
    ctx.lineWidth = 1;
    ctx.stroke();

    const capParts: string[] = [tr("能力综合 {s}/{m}", { s: cap.score, m: cap.max })];
    if (cap.iqScore !== undefined) capParts.push(tr("推理 {n}/100", { n: cap.iqScore }));
    if (cap.visionRead !== undefined) {
      capParts.push(tr("识图精读 {a}/{b}", { a: cap.visionRead, b: cap.visionReadMax }));
    }

    ctx.textBaseline = "middle";
    ctx.fillStyle = pal.ink;
    ctx.font = `700 12px ${FONT_SANS}`;
    const capPrefix = `${tr("模型能力实测")} · `;
    ctx.fillText(capPrefix, midX + 12, curY + capH / 2 + 0.5);
    const prefixW = ctx.measureText(capPrefix).width;

    const badgeW = drawPill(ctx, midX + midW - 8, curY + 7, tr("不计入渠道总分"), {
      font: `600 10.5px ${FONT_SANS}`,
      fg: pal.inkMuted,
      bg: pal.card,
      border: pal.cardBorder,
      h: 22,
      px: 8,
      alignRight: true,
    });

    ctx.fillStyle = cap.lowAlert ? pal.status.warn.fg : pal.inkSub;
    ctx.font = `600 12px ${FONT_MONO}`;
    const metricMaxW = Math.max(80, midW - prefixW - badgeW - 32);
    ctx.fillText(
      fitTextSingleLine(ctx, capParts.join(" · "), metricMaxW),
      midX + 12 + prefixW,
      curY + capH / 2 + 0.5,
    );
    ctx.textBaseline = "top";
    curY += capH;
  }

  if (hasUsage && input.verdict.usage) {
    const u = input.verdict.usage;
    curY += 10;
    const usageLine = tr("实测消耗 · {total}（输入 {inTok} · 输出 {outTok} · {req} 次请求）", {
      total: formatCompactTokenSum(u.total_tokens, input.lang),
      inTok: formatNumber(u.input_tokens),
      outTok: formatNumber(u.output_tokens),
      req: u.requests || 0,
    });
    ctx.fillStyle = pal.inkMuted;
    ctx.font = `500 11.5px ${FONT_SANS}`;
    ctx.fillText(fitTextSingleLine(ctx, usageLine, midW), midX, curY);
  }

  // Right: Official Tilted Double-Ring Appraisal Stamp Seal
  const stampCx = CX + CW - 108;
  const stampCy = band2Y + band2H / 2;
  drawOfficialStampSeal(ctx, stampCx, stampCy, 76, summary.stampTitle, summary.stampSub, toneColor);

  // ---- Band 3: Complete All-Section Matrix (2-Column Grid) ----------------
  ctx.textAlign = "left";
  ctx.textBaseline = "alphabetic";
  ctx.fillStyle = pal.ink;
  ctx.font = `700 15px ${FONT_SANS}`;
  ctx.fillText(tr("全维度检测证据矩阵"), CX, band3HeaderY + 18);

  const hdrW = ctx.measureText(tr("全维度检测证据矩阵")).width;
  ctx.fillStyle = pal.accent;
  ctx.font = `700 10.5px ${FONT_MONO}`;
  ctx.fillText("ALL-SECTION AUDIT MATRIX", CX + hdrW + 12, band3HeaderY + 17);

  ctx.textAlign = "right";
  ctx.fillStyle = pal.inkMuted;
  ctx.font = `500 12px ${FONT_SANS}`;
  ctx.fillText(tr("共 {n} 项实测维度", { n: sections.length }), CX + CW, band3HeaderY + 18);

  const isOdd = sections.length % 2 === 1;
  for (let i = 0; i < sections.length; i++) {
    const item = sections[i];
    const row = Math.floor(i / 2);
    const col = i % 2;
    const spanFull = isOdd && i === sections.length - 1;
    const x = CX + (spanFull ? 0 : col * (colW + colGap));
    const y = band3GridY + row * (cardH + rowGap);
    const w = spanFull ? CW : colW;
    const st = pal.status[item.status];

    // Card surface
    roundedRectPath(ctx, x, y, w, cardH, 10);
    ctx.fillStyle = pal.card;
    ctx.fill();
    ctx.strokeStyle = pal.cardBorder;
    ctx.lineWidth = 1;
    ctx.stroke();

    // Left colored accent stripe clipped cleanly inside rounded card
    ctx.save();
    roundedRectPath(ctx, x, y, w, cardH, 10);
    ctx.clip();
    ctx.fillStyle = st.bar;
    ctx.fillRect(x, y, 4, cardH);
    ctx.restore();

    // Row 1: status dot + title + right scoreLabel pill
    ctx.fillStyle = st.bg;
    ctx.beginPath();
    ctx.arc(x + 20, y + 21, 7, 0, Math.PI * 2);
    ctx.fill();
    ctx.fillStyle = st.fg;
    ctx.beginPath();
    ctx.arc(x + 20, y + 21, 3.6, 0, Math.PI * 2);
    ctx.fill();

    let pillW = 0;
    if (item.scoreLabel) {
      pillW =
        drawPill(ctx, x + w - 14, y + 10, item.scoreLabel, {
          font: `600 10.5px ${FONT_MONO}`,
          fg: st.fg,
          bg: st.bg,
          border: st.border,
          h: 22,
          px: 8,
          maxWidth: 130,
          alignRight: true,
        }) + 10;
    }

    ctx.textAlign = "left";
    ctx.textBaseline = "middle";
    ctx.fillStyle = pal.inkSub;
    ctx.font = `700 13px ${FONT_SANS}`;
    ctx.fillText(fitTextSingleLine(ctx, item.title, w - 48 - pillW), x + 34, y + 21.5);

    // Row 2: bold primary headline
    ctx.fillStyle = item.status === "fail" || item.status === "warn" ? st.fg : pal.ink;
    ctx.font = `700 15.5px ${FONT_SANS}`;
    ctx.fillText(fitTextSingleLine(ctx, item.headline, w - 34), x + 18, y + 48);

    // Row 3: concise 1-line detail
    ctx.fillStyle = pal.inkMuted;
    ctx.font = `500 12px ${FONT_SANS}`;
    ctx.fillText(fitTextSingleLine(ctx, item.detail, w - 34), x + 18, y + 71);
  }

  // ---- Band 4: Cryptographic Provenance & Scannable QR Verification Footer -
  roundedRectPath(ctx, CX, band4Y, CW, band4H, 12);
  ctx.fillStyle = pal.card;
  ctx.fill();
  ctx.strokeStyle = pal.accentLine;
  ctx.lineWidth = 1.2;
  ctx.stroke();

  const qrBoxSize = 180;
  const qrSize = 168;
  const qrBoxX = CX + CW - qrBoxSize - 16;
  const qrBoxY = band4Y + Math.floor((band4H - qrBoxSize) / 2);

  // Left provenance column
  const provX = CX + 22;
  const provW = qrBoxX - provX - 24;

  drawShieldCheckIcon(ctx, provX, band4Y + 18, 22, pal.accent);

  ctx.textAlign = "left";
  ctx.textBaseline = "middle";
  ctx.fillStyle = pal.ink;
  ctx.font = `700 15px ${FONT_SANS}`;
  ctx.fillText(tr("官方防伪溯源验证"), provX + 30, band4Y + 29);

  const provTitleW = ctx.measureText(tr("官方防伪溯源验证")).width;
  ctx.fillStyle = pal.accent;
  ctx.font = `700 10px ${FONT_MONO}`;
  ctx.fillText("CRYPTOGRAPHIC PROVENANCE", provX + 30 + provTitleW + 10, band4Y + 29.5);

  const metaRows: { label: string; value: string; mono: boolean; wrap?: boolean }[] = [
    { label: tr("证书编号"), value: cert.certNo, mono: true },
    {
      label: tr("防伪签章"),
      value: cert.signed
        ? `HMAC-SHA256 · ${cert.sig}`
        : tr("本地快照（未附服务端 HMAC 签章）"),
      mono: cert.signed,
    },
    { label: tr("核验链接"), value: cert.verifyUrl, mono: true, wrap: true },
  ];

  let metaY = band4Y + 60;
  const labelW = 76;
  ctx.textBaseline = "top";
  for (const row of metaRows) {
    ctx.fillStyle = pal.inkMuted;
    ctx.font = `600 11.5px ${FONT_SANS}`;
    ctx.fillText(row.label, provX, metaY);

    ctx.fillStyle = row.mono ? pal.ink : pal.inkSub;
    ctx.font = row.mono ? `600 11.5px ${FONT_MONO}` : `500 11.5px ${FONT_SANS}`;
    if (row.wrap) {
      const urlLines = wrapTextLines(ctx, row.value, provW - labelW, 2);
      for (const ul of urlLines) {
        ctx.fillText(ul, provX + labelW, metaY);
        metaY += 16;
      }
      metaY += 6;
    } else {
      ctx.fillText(fitTextSingleLine(ctx, row.value, provW - labelW), provX + labelW, metaY);
      metaY += 23;
    }
  }

  // Retention + scan guidance line
  const scanNoteY = band4Y + band4H - 46;
  ctx.fillStyle = pal.inkSub;
  ctx.font = `600 12px ${FONT_SANS}`;
  ctx.fillText(
    fitTextSingleLine(
      ctx,
      tr("30 天内在线原样可验 · 微信 / 手机相机扫码核验是否为 chanshui.dev 官方出具"),
      provW,
    ),
    provX,
    scanNoteY,
  );

  ctx.fillStyle = pal.inkMuted;
  ctx.font = `500 10.5px ${FONT_MONO}`;
  ctx.fillText(
    fitTextSingleLine(
      ctx,
      `ISSUER: ${cert.issuer.toUpperCase()}  ·  REPORT: ${input.reportId || "LOCAL"}  ·  ISO-18004 QR VERIFIED`,
      provW,
    ),
    provX,
    scanNoteY + 20,
  );

  // Right: High-contrast pure white card backing + 168x168 crisp scannable QR
  roundedRectPath(ctx, qrBoxX, qrBoxY, qrBoxSize, qrBoxSize, 10);
  ctx.fillStyle = "#FFFFFF";
  ctx.fill();
  ctx.strokeStyle = pal.cardBorder;
  ctx.lineWidth = 1;
  ctx.stroke();

  const qrPad = Math.floor((qrBoxSize - qrSize) / 2);
  const qrOpts = { dark: "#111418", light: "#FFFFFF", quietModules: 4 };
  try {
    drawQRToCanvas(ctx, cert.verifyUrl, qrBoxX + qrPad, qrBoxY + qrPad, qrSize, qrOpts);
  } catch {
    const fallbackQrUrl = input.reportId
      ? `https://chanshui.dev/history?id=${encodeURIComponent(input.reportId)}`
      : "https://chanshui.dev";
    drawQRToCanvas(ctx, fallbackQrUrl, qrBoxX + qrPad, qrBoxY + qrPad, qrSize, qrOpts);
  }

  return canvas;
}

export async function renderCertificatePNG(input: CertificateInput): Promise<Blob> {
  const canvas = renderCertificateCanvas(input);
  return new Promise<Blob>((resolve, reject) => {
    canvas.toBlob((blob) => {
      if (blob) resolve(blob);
      else reject(new Error("Canvas failed to encode PNG blob"));
    }, "image/png");
  });
}

function safeFileSlug(s: string): string {
  return s.toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 40) || "model";
}

export async function downloadCertificatePNG(input: CertificateInput): Promise<void> {
  if (typeof document === "undefined" || typeof URL === "undefined") {
    throw new Error("downloadCertificatePNG requires a browser environment");
  }
  const blob = await renderCertificatePNG(input);
  const url = URL.createObjectURL(blob);
  const cert = resolveCertMeta(input);
  const filename = `chanshui-cert-${safeFileSlug(input.model)}-${cert.certNo}.png`;
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  link.rel = "noopener";
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export async function copyCertificatePNG(input: CertificateInput): Promise<boolean> {
  if (
    typeof navigator === "undefined" ||
    !navigator.clipboard ||
    typeof navigator.clipboard.write !== "function" ||
    typeof ClipboardItem === "undefined"
  ) {
    return false;
  }
  try {
    const blob = await renderCertificatePNG(input);
    await navigator.clipboard.write([new ClipboardItem({ "image/png": blob })]);
    return true;
  } catch {
    return false;
  }
}

// ---- Forum-Ready Markdown Battle Report Exporter --------------------------

function escapeMdCell(s: string): string {
  return cleanInline(s).replace(/\|/g, "\\|");
}

function statusText(status: CertificateSectionItem["status"], tr: TranslateFn): string {
  switch (status) {
    case "pass":
      return tr("通过");
    case "warn":
      return tr("注意");
    case "fail":
      return tr("异常");
    case "info":
      return tr("参考");
    case "skip":
      return tr("跳过");
  }
}

export function buildBattleReportMarkdown(input: CertificateInput): string {
  const tr = getTr(input);
  const cert = resolveCertMeta(input);
  const summary = resolveSummary(input);
  const sections = extractCertificateSections(input);

  const aliasSuffix = input.siteAlias?.trim() ? `（${cleanInline(input.siteAlias)}）` : "";
  const lines: string[] = [];

  lines.push(`### chanshui.dev ${tr("模型通道鉴定战报")} · \`${cleanInline(input.model || "unknown")}\`${aliasSuffix}`);
  lines.push("");

  const scoreLabel = summary.isChannelMode ? tr("渠道真实度") : tr("综合得分");
  lines.push(
    `- **${tr("鉴定结论")}**：${summary.headline}（${summary.stampTitle}） · **${scoreLabel}**：\`${summary.score} / ${summary.max}\``,
  );

  const certMetaParts = [`\`${cert.certNo}\``];
  if (cert.signed) certMetaParts.push(`${tr("签章")} \`${cert.sig}\``);
  if (cert.issuedAt !== "—") certMetaParts.push(cert.issuedAt);
  lines.push(`- **${tr("证书编号")}**：${certMetaParts.join(" · ")}`);

  if (summary.capability) {
    const cap = summary.capability;
    const capBits = [tr("能力综合 {s}/{m}", { s: cap.score, m: cap.max })];
    if (cap.iqScore !== undefined) capBits.push(tr("推理 {n}/100", { n: cap.iqScore }));
    if (cap.visionRead !== undefined) {
      capBits.push(tr("识图精读 {a}/{b}", { a: cap.visionRead, b: cap.visionReadMax }));
    }
    lines.push(`- **${tr("模型能力实测")}**：${capBits.join(" · ")}（${tr("不计入渠道总分")}）`);
  }

  if (input.verdict.usage && input.verdict.usage.total_tokens > 0) {
    const u = input.verdict.usage;
    lines.push(
      `- **${tr("实测消耗")}**：${formatCompactTokenSum(u.total_tokens, input.lang)}（${tr("输入")} ${formatNumber(u.input_tokens)} / ${tr("输出")} ${formatNumber(u.output_tokens)} / ${u.requests || 0} ${tr("次请求")}）`,
    );
  }

  if (summary.findings.length > 0) {
    lines.push("");
    lines.push(`**${tr("关键发现")}：**`);
    for (const f of summary.findings.slice(0, 5)) {
      const tag = f.tone === "bad" ? tr("严重") : f.tone === "warn" ? tr("注意") : tr("说明");
      lines.push(`- [${tag}] ${f.text}`);
    }
  }

  lines.push("");
  lines.push(
    `| ${tr("检测维度")} | ${tr("状态")} | ${tr("核心结论")} | ${tr("得分 / 口径")} | ${tr("详情")} |`,
  );
  lines.push("| --- | --- | --- | --- | --- |");

  for (const item of sections) {
    lines.push(
      `| ${escapeMdCell(item.title)} | ${escapeMdCell(statusText(item.status, tr))} | ${escapeMdCell(item.headline)} | ${escapeMdCell(item.scoreLabel || "—")} | ${escapeMdCell(item.detail)} |`,
    );
  }

  lines.push("");
  lines.push(`> ${tr("官方在线防伪核验（30 天内原样可验）")}：[${cert.verifyUrl}](${cert.verifyUrl})`);

  return lines.join("\n");
}
