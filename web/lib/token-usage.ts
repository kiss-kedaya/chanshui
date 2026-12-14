import { formatLocaleNumber, Lang } from "@/lib/i18n";

export type AuditPreset = "fast" | "standard" | "deep";
export type ModelPriceTier = "budget" | "standard" | "flagship";

export interface TokenRange {
  minK: number;
  maxK: number;
}

export interface PresetSpec {
  id: AuditPreset;
  title: string;
  badge?: string;
  duration: string;
  summary: string;
  tokens: TokenRange;
}

/**
 * Single calibrated source of truth for homepage preset cards, optional probes,
 * token ranges, and rough USD cost estimates.
 *
 * Math invariant (Claude deep preset):
 *   standard (60..120k) + conversation (25..45k) + claudeDeep (45..80k)
 *   + forceCache (20..35k) === 150..280k.
 */
export const AUDIT_PRESETS: readonly PresetSpec[] = [
  {
    id: "fast",
    title: "极速验真",
    badge: "推荐",
    duration: "约 30 秒",
    summary:
      "指纹归因 + 注入大小 + 思维链/现签 + 厂商原厂协议 + 工具调用（不跑 9 题重型推理与识图，最省钱快速验真假）",
    tokens: { minK: 15, maxK: 30 },
  },
  {
    id: "standard",
    title: "完整体检",
    duration: "约 2 分钟",
    summary: "含推理 9 题、20 根 K 线识图、联网检测、Token 膨胀守恒",
    tokens: { minK: 60, maxK: 120 },
  },
  {
    id: "deep",
    title: "深度取证",
    duration: "约 3–5 分钟",
    summary:
      "完整体检 + Claude 深度反劫持体检 + 缓存读写 + 强制缓存 + 多轮切池检测",
    tokens: { minK: 150, maxK: 280 },
  },
] as const;

export const EXTRA_OPTION_TOKENS = {
  iqVisionOnly: { minK: 20, maxK: 45 },
  cache: { minK: 15, maxK: 25 },
  conversation: { minK: 25, maxK: 45 },
  claudeDeep: { minK: 45, maxK: 80 },
  forceCache: { minK: 20, maxK: 35 },
  pelican: { minK: 10, maxK: 20 },
} as const;

export interface TokenEstimateInput {
  preset?: AuditPreset;
  model?: string;
  claude: boolean;
  iqVisionOnly: boolean;
  cache: boolean;
  conversation: boolean;
  claudeDeep: boolean;
  forceCache: boolean;
  pelican?: boolean;
}

export interface TokenEstimate {
  minK: number;
  maxK: number;
  minUSD: number;
  maxUSD: number;
  tier: ModelPriceTier;
}

function trimDecimal(num: number): string {
  const fixed = num.toFixed(1);
  return fixed.endsWith(".0") ? fixed.slice(0, -2) : fixed;
}

export function modelPriceTier(model?: string): ModelPriceTier {
  const m = (model || "").trim().toLowerCase();
  if (!m) return "standard";
  if (/(?:^|[-_/.])opus(?:$|[-_/.0-9])|(?:^|[-_/])(?:o1|o3|gpt-5(?:\.\d+)?)-pro\b/.test(m)) {
    return "flagship";
  }
  if (
    /deepseek|kimi|moonshot|qwen|glm|minimax|haiku|flash|(?:^|[-_/.])(?:mini|nano|lite)(?:$|[-_/.0-9])|doubao|ernie/.test(
      m,
    )
  ) {
    return "budget";
  }
  return "standard";
}

function roundUSD(value: number): number {
  if (!Number.isFinite(value) || value <= 0.01) return 0.01;
  if (value < 0.1) return Math.round(value * 100) / 100;
  if (value < 0.25) return Math.round(value * 20) / 20;
  return Math.round(value * 10) / 10;
}

function formatUSDValue(value: number): string {
  if (value < 0.1) return value.toFixed(2);
  if (value < 1) {
    const two = value.toFixed(2);
    return two.endsWith("0") ? value.toFixed(1) : two;
  }
  return value.toFixed(1);
}

/**
 * Estimates total token consumption (input + output + cache read/write) in
 * thousands of tokens plus rough USD cost for the selected preset/options.
 */
export function estimateAuditTokens(opts: TokenEstimateInput): TokenEstimate {
  const tier = modelPriceTier(opts.model);
  const preset: AuditPreset = opts.preset ?? "standard";
  let minK: number;
  let maxK: number;
  let lowPerK = 0.005;
  let highPerK = 0.01;

  if (opts.iqVisionOnly) {
    minK = EXTRA_OPTION_TOKENS.iqVisionOnly.minK;
    maxK = EXTRA_OPTION_TOKENS.iqVisionOnly.maxK;
  } else if (preset === "fast") {
    minK = AUDIT_PRESETS[0].tokens.minK;
    maxK = AUDIT_PRESETS[0].tokens.maxK;
    lowPerK = 0.003334;
    highPerK = 0.006667;
  } else if (preset === "deep") {
    minK = AUDIT_PRESETS[1].tokens.minK + EXTRA_OPTION_TOKENS.conversation.minK;
    maxK = AUDIT_PRESETS[1].tokens.maxK + EXTRA_OPTION_TOKENS.conversation.maxK;
    if (opts.claude) {
      minK += EXTRA_OPTION_TOKENS.claudeDeep.minK + EXTRA_OPTION_TOKENS.forceCache.minK;
      maxK += EXTRA_OPTION_TOKENS.claudeDeep.maxK + EXTRA_OPTION_TOKENS.forceCache.maxK;
      lowPerK = 0.006667;
      highPerK = 0.0125;
    }
  } else {
    minK = AUDIT_PRESETS[1].tokens.minK;
    maxK = AUDIT_PRESETS[1].tokens.maxK;
    if (opts.conversation) {
      minK += EXTRA_OPTION_TOKENS.conversation.minK;
      maxK += EXTRA_OPTION_TOKENS.conversation.maxK;
    } else if (opts.cache) {
      minK += EXTRA_OPTION_TOKENS.cache.minK;
      maxK += EXTRA_OPTION_TOKENS.cache.maxK;
    }
    if (opts.claude && opts.claudeDeep) {
      minK += EXTRA_OPTION_TOKENS.claudeDeep.minK;
      maxK += EXTRA_OPTION_TOKENS.claudeDeep.maxK;
    }
    if (opts.claude && opts.forceCache) {
      minK += EXTRA_OPTION_TOKENS.forceCache.minK;
      maxK += EXTRA_OPTION_TOKENS.forceCache.maxK;
    }
    if (minK >= 150) {
      lowPerK = 0.006667;
      highPerK = 0.0125;
    }
  }

  if (opts.pelican && !opts.iqVisionOnly) {
    minK += EXTRA_OPTION_TOKENS.pelican.minK;
    maxK += EXTRA_OPTION_TOKENS.pelican.maxK;
  }

  const tierScale = tier === "budget" ? 0.2 : tier === "flagship" ? 2.5 : 1;
  const minUSD = roundUSD(minK * lowPerK * tierScale);
  const maxUSD = Math.max(minUSD, roundUSD(maxK * highPerK * tierScale));
  return { minK, maxK, minUSD, maxUSD, tier };
}

export function estimateDurationKey(
  opts: Pick<TokenEstimateInput, "preset" | "iqVisionOnly" | "conversation" | "claudeDeep" | "claude">,
): string {
  if (opts.iqVisionOnly) return "约 1 分钟";
  const preset: AuditPreset = opts.preset ?? "standard";
  if (preset === "fast") return "约 30 秒";
  if (preset === "deep") return "约 3–5 分钟";
  if (opts.conversation || (opts.claude && opts.claudeDeep)) return "约 2–4 分钟";
  return "约 2 分钟";
}

export function formatTokenRange(minK: number, maxK: number, lang: Lang): string {
  const minWan = trimDecimal(minK / 10);
  const maxWan = trimDecimal(maxK / 10);
  switch (lang) {
    case "zh":
      return `≈ ${minWan}–${maxWan} 万 token`;
    case "zh-Hant":
      return `≈ ${minWan}–${maxWan} 萬 token`;
    case "ja":
      return `約 ${minWan}–${maxWan} 万 token`;
    case "ko":
      return `약 ${minWan}–${maxWan}만 토큰`;
    case "ru":
      return `≈ ${minK}k–${maxK}k токенов`;
    default:
      return `~${minK}k–${maxK}k tokens`;
  }
}

export function formatTokenRangeCompact(minK: number, maxK: number, lang: Lang): string {
  const minWan = trimDecimal(minK / 10);
  const maxWan = trimDecimal(maxK / 10);
  switch (lang) {
    case "zh":
      return `≈ ${minWan}–${maxWan} 万 tok`;
    case "zh-Hant":
      return `≈ ${minWan}–${maxWan} 萬 tok`;
    case "ja":
      return `約 ${minWan}–${maxWan} 万 tok`;
    case "ko":
      return `약 ${minWan}–${maxWan}만 tok`;
    case "ru":
      return `≈ ${minK}k–${maxK}k tok`;
    default:
      return `~${minK}k–${maxK}k tok`;
  }
}

export function formatTokenDelta(minK: number, maxK: number, lang: Lang): string {
  const minWan = trimDecimal(minK / 10);
  const maxWan = trimDecimal(maxK / 10);
  switch (lang) {
    case "zh":
      return `+${minWan}–${maxWan} 万`;
    case "zh-Hant":
      return `+${minWan}–${maxWan} 萬`;
    case "ja":
      return `+${minWan}–${maxWan} 万`;
    case "ko":
      return `+${minWan}–${maxWan}만`;
    default:
      return `+${minK}k–${maxK}k`;
  }
}

export function formatCostRange(minUSD: number, maxUSD: number, lang: Lang): string {
  const lo = formatUSDValue(minUSD);
  const hi = formatUSDValue(maxUSD);
  switch (lang) {
    case "zh":
      return `约 $${lo}–$${hi}`;
    case "zh-Hant":
      return `約 $${lo}–$${hi}`;
    case "ja":
      return `約 $${lo}–$${hi}`;
    case "ko":
      return `약 $${lo}–$${hi}`;
    case "ru":
      return `≈ $${lo}–$${hi}`;
    default:
      return `~$${lo}–$${hi}`;
  }
}

export function formatTokenCount(tokens: number, lang: Lang, locale?: string): string {
  const safe = Number.isFinite(tokens) && tokens > 0 ? Math.round(tokens) : 0;
  if (safe < 10000) {
    return formatLocaleNumber(safe, locale ?? lang, { maximumFractionDigits: 0 });
  }
  switch (lang) {
    case "zh":
      return `${trimDecimal(safe / 10000)} 万`;
    case "zh-Hant":
      return `${trimDecimal(safe / 10000)} 萬`;
    case "ja":
      return `${trimDecimal(safe / 10000)} 万`;
    case "ko":
      return `${trimDecimal(safe / 10000)}만`;
    default:
      return `${trimDecimal(safe / 1000)}k`;
  }
}

export function formatTokenTotal(tokens: number, lang: Lang, locale?: string): string {
  const count = formatTokenCount(tokens, lang, locale);
  switch (lang) {
    case "zh":
    case "zh-Hant":
    case "ja":
      return `${count} token`;
    case "ko":
      return `${count} 토큰`;
    case "ru":
      return `${count} токенов`;
    default:
      return `${count} tokens`;
  }
}

export function formatCompactTokens(tokens: number, lang: Lang): string {
  const safe = Number.isFinite(tokens) && tokens > 0 ? Math.round(tokens) : 0;
  if (safe >= 10000) {
    switch (lang) {
      case "zh":
        return `${trimDecimal(safe / 10000)}万 tok`;
      case "zh-Hant":
        return `${trimDecimal(safe / 10000)}萬 tok`;
      case "ja":
        return `${trimDecimal(safe / 10000)}万 tok`;
      case "ko":
        return `${trimDecimal(safe / 10000)}만 tok`;
      default:
        return `${trimDecimal(safe / 1000)}k tok`;
    }
  }
  if (safe >= 1000) {
    return `${trimDecimal(safe / 1000)}k tok`;
  }
  return `${safe} tok`;
}
