import { formatLocaleNumber, Lang } from "@/lib/i18n";

export interface TokenEstimateInput {
  claude: boolean;
  iqVisionOnly: boolean;
  cache: boolean;
  conversation: boolean;
  claudeDeep: boolean;
  forceCache: boolean;
}

export interface TokenEstimate {
  minK: number;
  maxK: number;
}

function trimDecimal(num: number): string {
  const fixed = num.toFixed(1);
  return fixed.endsWith(".0") ? fixed.slice(0, -2) : fixed;
}

/**
 * Estimates total token consumption (input + output + cache read/write) in
 * thousands of tokens for the currently selected audit options.
 */
export function estimateAuditTokens(opts: TokenEstimateInput): TokenEstimate {
  if (opts.iqVisionOnly) {
    return { minK: 12, maxK: 28 };
  }
  let minK = opts.claude ? 32 : 28;
  let maxK = opts.claude ? 75 : 65;
  if (opts.conversation) {
    minK += 25;
    maxK += 45;
  } else if (opts.cache) {
    minK += 15;
    maxK += 25;
  }
  if (opts.claude && opts.claudeDeep) {
    minK += 80;
    maxK += 110;
  }
  if (opts.claude && opts.forceCache) {
    minK += 45;
    maxK += 55;
  }
  return { minK, maxK };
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
