import type { DetectVerdict, Probe } from "@/lib/api";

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
  if (slash >= 0) m = m.slice(slash + 1).trim();
  while (m.startsWith("[")) {
    const end = m.indexOf("]");
    if (end <= 0 || end + 1 >= m.length) break;
    m = m.slice(end + 1).trim();
  }
  return m;
}

const ROUTING_VARIANT_SUFFIXES = [
  "-non-thinking",
  "-no-thinking",
  "-nothinking",
  "-thinking",
  ":thinking",
  ":extended",
  ":exacto",
  ":online",
  ":nitro",
  ":floor",
  ":free",
  "-free",
  ":discount",
  "-discount",
  "-minimal",
  "-medium",
  "-xhigh",
  "-high",
  "-low",
  "-abliterated",
  "-uncensored",
  "-unc",
];

function stripRoutingVariantSuffix(model: string): string {
  let m = model.trim().toLowerCase();
  for (;;) {
    let stripped = false;
    for (const suffix of ROUTING_VARIANT_SUFFIXES) {
      if (m.endsWith(suffix) && m.length > suffix.length) {
        m = m.slice(0, -suffix.length).trim();
        stripped = true;
        break;
      }
    }
    if (!stripped && m.endsWith("]")) {
      const open = m.lastIndexOf("[");
      if (open > 0) {
        const trimmed = m.slice(0, open).trim();
        if (trimmed) {
          m = trimmed;
          stripped = true;
        }
      }
    }
    if (!stripped) return m;
  }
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

// Mirrors integrity.RequiresVisionAccuracy on the Go side: flagship Claude 5+
// (opus/sonnet/haiku/fable/mythos 5.x+) and GPT 6+ models must pass full 20-bar
// K-line accuracy (weight 15, 0..100) inside the main channel score.
export function requiresVisionAccuracy(model: string): boolean {
  const m = stripRoutingVariantSuffix(unqualifiedModel(model || ""));
  const claudeMatch = m.match(/^claude[-.](?:[a-z]+[-.])?([0-9]{1,2})(?:$|[^0-9])/);
  if (claudeMatch && Number(claudeMatch[1]) >= 5) return true;
  const gptMatch = m.match(/^(?:gpt|chatgpt|codex)[-.]([0-9]{1,2})(?:$|[^0-9])/);
  if (gptMatch && Number(gptMatch[1]) >= 6) return true;
  return false;
}

export function isFlagshipGPTReasoning(model: string): boolean {
  if (!requiresVisionAccuracy(model) || modelFamily(model) !== "gpt") return false;
  const m = unqualifiedModel(model || "");
  return !/-(?:mini|nano|chat|instant|lite|flash)(?:-|$)/.test(m);
}

// Mirrors detectVisionOCRInjection on the Go side: catches relays that run an
// external K-line pixel-measurement script and inject text measurements into
// our image-only vision probe.
export function detectVisionOCRInjection(vision: DetectVerdict["vision"] | undefined): string | null {
  if (!vision || vision.error || vision.skipped || !vision.question) return null;
  if (vision.question.error || vision.question.skipped) return null;
  const combined = `${vision.question.thinking_text || ""}\n${vision.question.answer || ""}`.toLowerCase();
  if (!combined.trim()) return null;
  const directPhrases = [
    "user says measurement",
    "user provides measurement",
    "user provided measurement",
    "measurements and image",
    "measurement is authoritative",
    "trust measurement",
    "measurement rules",
    "measurement says",
    "provided measurement",
    "given measurement",
    "measured values match",
    "以测量为准",
    "以测量数据为准",
    "测量结果为准",
    "用户提供的测量",
    "按提供的测量值",
  ];
  for (const phrase of directPhrases) {
    if (combined.includes(phrase)) return phrase;
  }
  const hasHalfGrid =
    combined.includes("half-grid") ||
    combined.includes("half-count") ||
    combined.includes("半格数");
  const hasMeasurementCtx =
    combined.includes("measurement") ||
    combined.includes("measured") ||
    combined.includes("条水平网格线");
  if (hasHalfGrid && hasMeasurementCtx) return "half-grid measurement injection";
  return null;
}

export function detectVisionHiddenCheat(
  vision: DetectVerdict["vision"] | undefined,
): { kind: "fixed_random_list" | "agent_file_tool"; hit: string } | null {
  if (!vision || vision.error || vision.skipped || !vision.question) return null;
  if (vision.question.error || vision.question.skipped) return null;
  const combined = `${vision.question.thinking_text || ""}\n${vision.question.answer || ""}`.toLowerCase();
  if (!combined.trim()) return null;
  for (const phrase of [
    "answering random-number requests with a fixed list",
    "random-number requests with a fixed",
    "fixed list for random",
  ]) {
    if (combined.includes(phrase)) return { kind: "fixed_random_list", hit: phrase };
  }
  const hasImageFileRead =
    combined.includes("reading the image file") || combined.includes("read the image file");
  const hasMissingContext =
    combined.includes("doesn't seem to be in my context") || combined.includes("not in my context");
  if (hasImageFileRead && hasMissingContext) {
    return { kind: "agent_file_tool", hit: "image-file-tool-wrapper" };
  }
  return null;
}

function distributeWeights(weights: number[], target: number): number[] {
  const out = new Array<number>(weights.length).fill(0);
  if (weights.length === 0 || target <= 0) return out;
  const sum = weights.reduce((acc, w) => (w > 0 ? acc + w : acc), 0);
  if (sum <= 0) return out;
  let used = 0;
  const rests = weights.map((raw, i) => {
    const exact = (raw * target) / sum;
    const base = Math.floor(exact + 1e-9);
    out[i] = base;
    used += base;
    return { i, rest: exact - base, raw };
  });
  rests.sort((a, b) => b.rest - a.rest || b.raw - a.raw || a.i - b.i);
  for (let n = 0; used < target; n++) {
    out[rests[n % rests.length].i] += 1;
    used += 1;
  }
  return out;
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
  opts: { behavioral?: boolean; prob?: number; uncalibrated?: boolean } = {},
): FingerprintState {
  // Behavioral attribution has no numeric baseline, so it never judges a model.
  if (opts.behavioral) return "match";
  const differs = claimDiffers(requested, family, topModel);
  if (!differs) return "match";
  // Single-provider local reference baselines inherit the upstream library's
  // softmax temperature without cross-provider recalibration and explicitly
  // disclaim standalone identity proof.
  if (opts.uncalibrated) return "suspicious";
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
    uncalibrated: f.reference?.calibration === "inherited_candidate_weights_not_recalibrated",
  });
}

function claimDiffers(requested: string, family: string, topModel: string): boolean {
  const claimed = canonModel(requested);
  const actual = canonModel(topModel);
  // Mirrors integrity.isKimiK3SWE21Alias on the Go side: SWE-2.1 is pure RL on
  // Moonshot's Kimi K3 base sampled with reasoning enabled, whereas upstream
  // kimi-k3 was sampled with reasoning disabled. Live thinking-on kimi-k3
  // endpoints consistently attribute to swe-2.1; accept strictly for claimed
  // kimi-k3 (never for kimi-k3.1-pro / kimi-k3.2-flash / other vendors or reverse).
  if (
    actual === "swe21" &&
    (claimed === "kimik3" ||
      (claimed.startsWith("kimik3") && /^20\d{6}$/.test(claimed.slice("kimik3".length))))
  ) {
    return false;
  }
  const want = modelFamily(requested);
  const got = fingerprintFamily(family);
  if (want && got && got !== "unknown" && want !== got) return true;
  const line = (value: string) => ["opus", "sonnet", "haiku"].find((item) => value.toLowerCase().includes(item)) || "";
  const wantLine = line(requested);
  const gotLine = line(topModel);
  if (wantLine && gotLine && wantLine !== gotLine) return true;
  if (claimed && actual && claimed !== actual) {
    // A non-dated version claim is compatible with any dated baseline of the
    // same version; the report still shows which date matched.
    if (claimed === "deepseekv41flash" && actual.startsWith("deepseekv41flash")) return false;
    // Upstream numeric bank merges gpt-6-astra and gpt-6.1-sol into one
    // baseline ("gpt-6-astra", display "gpt-6-astra/6.1-sol").
    if (claimed === "gpt61sol" && actual === "gpt6astra") return false;
    if (want === "claude") {
      if (claimed.startsWith(actual) && /^20\d{6}$/.test(claimed.slice(actual.length))) return false;
      if (actual.startsWith(claimed) && /^20\d{6}$/.test(actual.slice(claimed.length))) return false;
    }
    return true;
  }
  return false;
}

// Rebuilds the total against the current fingerprint, injection, and flagship
// K-line vision rules so reports saved earlier follow the same scoring. Never
// restores points when anti-cheat explicitly penalized a section.
export function presentedTotal<
  T extends {
    key: string;
    label?: string;
    contribution: number;
    coefficient?: number;
    applicable?: boolean;
    known?: boolean;
    points?: number;
    max_points?: number;
    weight?: number;
  },
>(
  score: number,
  parts: T[] | undefined,
  state: FingerprintState,
  anticheat?: DetectVerdict["anticheat"],
  effInj?: EffectiveInjection | null,
  opts?: { model?: string; vision?: DetectVerdict["vision"]; mode?: string },
): { score: number; parts: T[] } {
  const rows = parts ? parts.map((item) => ({ ...item })) : [];
  let next = score;
  const penalizedSet = new Set<string>();
  if (anticheat?.detected) {
    for (const p of anticheat.penalized_parts ?? []) penalizedSet.add(p);
    for (const sig of anticheat.signals ?? []) {
      if (sig.section && !isUnscoredAntiCheatSignal(sig)) penalizedSet.add(sig.section);
    }
  }
  const visionOCRHit = detectVisionOCRInjection(opts?.vision);
  if (visionOCRHit) {
    penalizedSet.add("vision");
  }
  const visionHiddenCheat = detectVisionHiddenCheat(opts?.vision);
  if (visionHiddenCheat) {
    penalizedSet.add("vision");
    if (visionHiddenCheat.kind === "fixed_random_list") {
      penalizedSet.add("fingerprint");
    }
  }

  // Reconcile saved v11 channel-mode reports for flagship Claude 5+ / GPT 6+
  // models where vision was stored as connectivity-only (max_points=1, weight=8):
  // upgrade to full K-line vision accuracy (weight 15, 0..100) matching Go v12.
  const strictVision = Boolean(opts?.model && requiresVisionAccuracy(opts.model));
  const isChannel = opts?.mode === "channel";
  if (isChannel && strictVision && opts?.vision && !opts.vision.error) {
    const visRow = rows.find((item) => item.key === "vision");
    if (visRow && visRow.applicable !== false && visRow.max_points === 1 && (visRow.weight ?? 0) === 8) {
      const prevRecognized = Boolean(opts.vision.recognized && (visRow.points ?? 0) > 0);
      const visPts =
        penalizedSet.has("vision") || !prevRecognized || opts.vision.skipped
          ? 0
          : Math.max(0, Math.min(100, Math.round(opts.vision.score ?? 0)));
      visRow.label = "识图能力";
      visRow.weight = 15;
      visRow.max_points = 100;
      visRow.points = visPts;
      const appIdx: number[] = [];
      const appWeights: number[] = [];
      rows.forEach((row, idx) => {
        if (row.applicable === false) return;
        const w = row.weight && row.weight > 0 ? row.weight : row.coefficient ?? 0;
        if (w <= 0) return;
        appIdx.push(idx);
        appWeights.push(w);
      });
      const coeffs = distributeWeights(appWeights, 100);
      let recomputed = 0;
      for (let i = 0; i < appIdx.length; i++) {
        const row = rows[appIdx[i]];
        const oldCoeff = row.coefficient ?? 0;
        const coeff = coeffs[i];
        row.coefficient = coeff;
        if (penalizedSet.has(row.key) || row.known === false) {
          row.contribution = 0;
        } else if (typeof row.points === "number" && typeof row.max_points === "number" && row.max_points > 0) {
          row.contribution =
            row.points <= 0
              ? 0
              : row.points >= row.max_points
                ? coeff
                : Math.floor((coeff * row.points) / row.max_points);
        } else if (oldCoeff > 0) {
          row.contribution = Math.round((coeff * row.contribution) / oldCoeff);
        } else {
          row.contribution = 0;
        }
        recomputed += row.contribution;
      }
      next = recomputed;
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
  targetCard?: string;
}

export interface AntiCheatCodeMeta {
  code: string;
  tier: "A" | "B";
  label: string;
  tip: string;
}

const ANTICHEAT_CODE_TABLE: Record<string, Omit<AntiCheatCodeMeta, "code">> = {
  fp_dynamic_trap_ignored: {
    tier: "B",
    label: "数字指纹动态防重放陷阱未遵守",
    tip: "带动态锚点规则的 1..355 挑战被完全忽略，确认为静态题库回放或请求劫持。",
  },
  fp_dynamic_trap_mismatch: {
    tier: "B",
    label: "动态防重放探针暴露真实底层模型",
    tip: "常规 1..355 采样匹配声称型号，但动态锚点挑战暴露真实底层模型，疑似回放或定向路由。",
  },
  fp_dynamic_trap_tampered: {
    tier: "B",
    label: "数字指纹动态锚点遭篡改或错位",
    tip: "动态锚点被强行置首、置尾、大幅错位或回显未派生原串，确认为正则抓取伪造或劫持拼接。",
  },
  fp_dynamic_trap_splice: {
    tier: "B",
    label: "数字指纹动态陷阱流拼接劫持",
    tip: "动态锚点前后整数分布出现显著拼接断层，确认为廉价模型前缀拼入独立假指纹流。",
  },
  fp_static_replay: {
    tier: "B",
    label: "数字指纹跨样本静态数组回放",
    tip: "多次采样返回高度重复的连续整数序列，命中静态预置数组回放。",
  },
  fp_cyclic_wrap: {
    tier: "B",
    label: "数字指纹精确模回绕回放",
    tip: "采样尾部出现精确周期模回绕，属于静态环状缓冲拼接回放。",
  },
  fp_block_rotation: {
    tier: "B",
    label: "数字指纹切片旋转重排回放",
    tip: "不同样本由相同整数切片块旋转重排拼接而成。",
  },
  fp_impossible_speed: {
    tier: "B",
    label: "数字指纹返回耗时异常（查表/回放）",
    tip: "超长整数序列在低于模型物理极限的耗时内返回，疑似本地查表回放。",
  },
  fingerprint_replay_pool: {
    tier: "B",
    label: "数字指纹跨报告题库回放",
    tip: "样本整数序列与历史报告完全重合，命中跨报告静态回放池。",
  },
  claude_deep_range_hijack: {
    tier: "B",
    label: "Claude 深度探针 1..355 文本劫持",
    tip: "带金丝雀的 1..355 挑战被改写为无金丝雀的假指纹序列，命中请求劫持。",
  },
  claude_deep_tool_hijack: {
    tier: "B",
    label: "Claude 深度探针工具调用劫持",
    tip: "工具调用参数内的 1..355 区间采样被上游定向劫持替换。",
  },
  thinking_forged_sig: {
    tier: "B",
    label: "伪造思维链签名",
    tip: "思维链签名结构或前缀不合法，属于非官方伪造签名。",
  },
  thinking_replay_confession: {
    tier: "B",
    label: "自述暴露本地回放服务",
    tip: "续轮思考或回复直接暴露本地签名/回放服务特征。",
  },
  thinking_local_tamper: {
    tier: "B",
    label: "本地模拟篡改拒签报错",
    tip: "篡改签名报错文本命中本地模拟拦截规则特征。",
  },
  thinking_shim_forged_400: {
    tier: "B",
    label: "伪造篡改拒签垫片",
    tip: "篡改思维链签名后触发代理伪造的 HTTP 400 拒签垫片，非官方原生签名校验。",
  },
  jev_identity_model_split: {
    tier: "B",
    label: "同单物理身份模型分裂",
    tip: "同一次检测内不同物理探针暴露相互冲突的底层模型型号，确认为按探针定向分流或换芯。",
  },
  jev_sticky_token_drop: {
    tier: "B",
    label: "同会话输入 Token 异常负增长",
    tip: "同一多轮粘性会话追加上下文后上游计费输入 Token 反向减少，暴露中途切池或请求分流劫持。",
  },
  jev_sticky_sig_switch: {
    tier: "B",
    label: "粘性会话中途切池断签",
    tip: "同一粘性会话前序轮次具备原生思考签名，切换敏感探针后签名骤失，暴露中途切池分流。",
  },
  jev_selective_injection_split: {
    tier: "B",
    label: "跨探针选择性注入分流",
    tip: "同单内不同探针呈现系统性的隐藏注入/开销分叉，确认为针对特定探针的选择性分流。",
  },
  pelican_static_replay: {
    tier: "B",
    label: "鹈鹕画图静态模板本地回放",
    tip: "鹈鹕 SVG 动画命中零耗时/预置静态模板或克隆骨架回放。",
  },
  pelican_template_clone: {
    tier: "A",
    label: "鹈鹕画图复用历史 SVG 模板",
    tip: "鹈鹕 SVG 骨架与历史作品高度雷同，疑似复用静态模板；仅作证据展示，不计入总分。",
  },
  vision_ocr_injection: {
    tier: "B",
    label: "识图题外挂测量注入",
    tip: "识图探针暴露外部 OCR/K 线测量注入文本，非模型自主看图。",
  },
  vision_hidden_cheat_instruction: {
    tier: "B",
    label: "暗藏固定随机数作弊指令",
    tip: "探针思考暴露上游暗藏的固定随机数作弊提示词。",
  },
  vision_agent_file_tool: {
    tier: "B",
    label: "识图题工具读图壳伪装",
    tip: "探针思考暴露图片经外部文件工具绕过而非直接多模态输入。",
  },
  vision_zero_token_replay: {
    tier: "B",
    label: "识图题零 Token 瞬时回放",
    tip: "识图题在零/异常 token 与极短耗时下直接返回答案，疑似本地回放。",
  },
};

export function antiCheatCodeMeta(code: string | undefined): AntiCheatCodeMeta | null {
  if (!code) return null;
  const entry = ANTICHEAT_CODE_TABLE[code];
  if (!entry) return null;
  return { code, ...entry };
}

// Sections that are shown as evidence but never part of the channel total.
const UNSCORED_ANTICHEAT_SECTIONS = new Set(["pelican"]);
// Weak, evidence-only codes that must not flip the report headline to
// "targeted cheating" on their own (template similarity is not proof).
const NON_DECISIVE_ANTICHEAT_CODES = new Set(["pelican_template_clone"]);

export function isUnscoredAntiCheatSignal(sig: { section?: string } | null | undefined): boolean {
  return Boolean(sig?.section && UNSCORED_ANTICHEAT_SECTIONS.has(sig.section));
}

export function isDecisiveAntiCheatSignal(sig: { code?: string } | null | undefined): boolean {
  return Boolean(sig && !(sig.code && NON_DECISIVE_ANTICHEAT_CODES.has(sig.code)));
}

/** anticheat detected with at least one signal strong enough to brand the report as cheating */
export function hasDecisiveAntiCheat(ac: DetectVerdict["anticheat"]): boolean {
  return Boolean(ac?.detected && (ac.signals ?? []).some((sig) => isDecisiveAntiCheatSignal(sig)));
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
      if (slope > 0 && slope <= 1.2) {
        if (intercept > 0) visible = intercept;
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

export function reportVerdict(v: DetectVerdict, fp: FingerprintState, model?: string): ReportVerdict | null {
  const total = v.total;
  if (!total) return null;
  const parts = (total.parts ?? []).filter((p) => p.applicable);
  const weight = parts.reduce((n, p) => n + (p.coefficient || 0), 0);
  const findings: Finding[] = [];
  const add = (
    tone: FindingTone,
    text: string,
    vars?: Finding["vars"],
    targetCard?: string,
  ) => findings.push(targetCard ? { tone, text, vars, targetCard } : { tone, text, vars });

  const ac = v.anticheat;
  const cheated = hasDecisiveAntiCheat(ac);
  if (ac?.detected && (ac.signals?.length ?? 0) > 0) {
    for (const sig of ac?.signals ?? []) {
      const meta = antiCheatCodeMeta(sig.code);
      add(
        isDecisiveAntiCheatSignal(sig) ? "bad" : "warn",
        "{title}：{detail}",
        { title: sig.title || meta?.label || sig.code, detail: sig.detail || "" },
        "anticheat",
      );
    }
  }
  const acWarnings = ac?.warnings ?? [];
  if (acWarnings.length > 0) {
    add(
      "note",
      "反作弊待观察提示（{n} 项，不计分不判假）",
      { n: acWarnings.length },
      "anticheat-warnings",
    );
  }
  const visionOCRHit = detectVisionOCRInjection(v.vision);
  const hasVisionOCRSig = Boolean(ac?.signals?.some((s) => s.code === "vision_ocr_injection"));
  if (visionOCRHit && !hasVisionOCRSig) {
    add("bad", "识图题外挂测量注入：探针暴露外部 K 线测量文本（{hit}），非模型自主看图", { hit: visionOCRHit }, "vision");
  }
  const visionHiddenCheat = detectVisionHiddenCheat(v.vision);
  const hasHiddenCheatSig = Boolean(
    ac?.signals?.some((s) => s.code === "vision_hidden_cheat_instruction" || s.code === "vision_agent_file_tool"),
  );
  if (visionHiddenCheat && !hasHiddenCheatSig) {
    if (visionHiddenCheat.kind === "fixed_random_list") {
      add("bad", "暗藏固定随机数作弊指令：探针思考暴露上游隐藏伪造指纹指令（{hit}）", { hit: visionHiddenCheat.hit }, "vision");
    } else {
      add("bad", "识图题工具读图壳伪装：探针思考暴露图片经外部文件工具绕过（{hit}）", { hit: visionHiddenCheat.hit }, "vision");
    }
  }

  const f = v.fingerprint;
  if (f && !f.error && fp !== "match") {
    const top = f.top_display || f.top_model || f.family_name || "?";
    if (fp === "fake") add("bad", "指纹显示实际是 {model}（{p}%）", { model: top, p: ((f.top_prob ?? 0) * 100).toFixed(1) }, "fingerprint");
    else add("warn", "指纹更像 {model}，证据不足以判假", { model: top }, "fingerprint");
  } else if (f && !f.error && f.basis === "behavioral") {
    add("note", "当前模型未覆盖数字指纹，仅作行为参考", undefined, "fingerprint");
  }

  const inj = v.injection;
  const effInj = effectiveInjection(inj);
  if (effInj && effInj.reliable && effInj.score != null && effInj.score <= 6) {
    add(
      effInj.score <= 2 ? "bad" : "warn",
      effInj.visible ? "检测到注入前缀约 {n} token" : "隐藏注入约 {n} token",
      { n: effInj.inj },
      "injection",
    );
  }

  const t = v.thinking;
  if (t && !t.error && !t.err) {
    if (t.replay_confessed && !cheated) {
      add("bad", "自述暴露本地回放服务", undefined, "thinking");
    } else if (t.sig_forged && !cheated) {
      add("bad", "检测到伪造思维链签名", undefined, "thinking");
    } else if (t.signature_present === false) {
      add("warn", "没有拿到思维链签名", undefined, "thinking");
    } else if (t.signature_present) {
      if (t.original_replay === false) add("warn", "原始签名无法续轮", undefined, "thinking");
      else if (!t.tamper_rejected && t.tamper_status === 200) add("warn", "篡改过的签名被接受，渠道没校验签名", undefined, "thinking");
      if (t.signed_model_match === false) add("warn", "签名里的模型名与声称不一致", undefined, "thinking");
      const odd = SIGNATURE_ODD.find((name) => (t.sig_class || "").startsWith(name));
      if (odd && !(odd === "伪造" && cheated)) add(odd === "伪造" ? "bad" : "warn", "签名结构异常：{cls}", { cls: odd }, "thinking");
    }
    const checks = (t.strictness ?? []).filter((c) => !c.skipped);
    const badImage = checks.find((c) => c.name === "bad_image");
    if (badImage && !badImage.pass && badImage.status === 200) {
      add("warn", "坏图校验被放行（HTTP 200），渠道未校验图片结构", undefined, "strictness");
    }
    const randomSig = checks.find((c) => c.name === "random_thinking_sig");
    const alreadyFlaggedTamper = Boolean(t.signature_present && t.original_replay !== false && !t.tamper_rejected && t.tamper_status === 200);
    if (randomSig && !randomSig.pass && randomSig.status === 200 && !alreadyFlaggedTamper) {
      add("warn", "随机乱码签名被接受（HTTP 200），渠道未校验 thinking 签名", undefined, "strictness");
    }
    const missed = checks.filter((c) => !c.pass).length;
    if (checks.length > 0 && missed >= Math.ceil(checks.length / 2)) {
      add("note", "协议校验 {a}/{b}：渠道对非法请求偏宽松", { a: checks.length - missed, b: checks.length }, "strictness");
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
    add(
      c.soft || SOFT_DEEP_CHECKS.includes(c.name) ? "note" : "warn",
      "{title}：{detail}",
      {
        title: c.title || c.name,
        detail: c.detail || "",
      },
      "deep",
    );
  }
  if (v.force_cache?.forced === true) add("warn", "没带 cache_control 也被记成缓存读写", undefined, "forcecache");

  if (v.tools && !v.tools.error && v.tools.pass === false) add("warn", "工具调用没通过", undefined, "tools");
  if (v.cache && !v.cache.error && v.cache.pass === false) add("warn", "缓存读写没有衔接", undefined, "cache");
  const dso = v.deepseek_official;
  if (dso && !dso.error) {
    if (dso.softland_detected) {
      add("bad", "检测到非法参数 HTTP 200 软着陆伪装，确认为非官方 DeepSeek 渠道", undefined, "deepseek_official");
    } else if (dso.status === "unofficial") {
      add("bad", "DeepSeek 原厂鉴定未通过（核心 {a}/{b}），判定为非官方渠道", {
        a: dso.hard_passed,
        b: dso.hard_total,
      }, "deepseek_official");
    } else if (dso.status === "suspicious") {
      add("warn", "DeepSeek 原厂鉴定存在异常（核心 {a}/{b}），疑似代理改写或非官方通道", {
        a: dso.hard_passed,
        b: dso.hard_total,
      }, "deepseek_official");
    }
  }
  const kvv = v.kimi_kvv;
  if (kvv && !kvv.error) {
    if (kvv.softland_detected) {
      add("bad", "检测到非法参数 HTTP 200 软着陆放行，未通过 Kimi KVV 校验", undefined, "kimi_kvv");
    } else if (kvv.status === "failed") {
      add("bad", "Kimi KVV 校验未通过（核心 {a}/{b}），接口或模型偏离官方规范", {
        a: kvv.hard_passed,
        b: kvv.hard_total,
      }, "kimi_kvv");
    } else if (kvv.status === "suspicious") {
      add("warn", "Kimi KVV 校验存在异常（核心 {a}/{b}），疑似实现偏离或代理改写", {
        a: kvv.hard_passed,
        b: kvv.hard_total,
      }, "kimi_kvv");
    }
  }
  const gpo = v.gpt_official;
  if (gpo && !gpo.error) {
    const effScaleCheck = (gpo.checks ?? []).find((c) => c.name === "effort_scaling");
    if (gpo.softland_detected) {
      add("bad", "GPT 官方协议检测到非法参数 HTTP 200 软着陆伪装，疑似非官方 GPT 渠道", undefined, "gpt_official");
    } else if (gpo.effort_clamped) {
      add("bad", "GPT 推理档位遭静默降档或剥离推理，存在明显降智", undefined, "gpt_official");
    } else if (gpo.status === "unofficial") {
      add("bad", "GPT 官方协议未通过（核心 {a}/{b}），判定为非官方渠道", {
        a: gpo.hard_passed,
        b: gpo.hard_total,
      }, "gpt_official");
    } else if (effScaleCheck && !effScaleCheck.skipped && !effScaleCheck.pass) {
      add("warn", "GPT 高低档推理消耗未随 effort 提升，疑似锁低档降智", undefined, "gpt_official");
    } else if (gpo.status === "suspicious") {
      add("warn", "GPT 官方协议存在异常（核心 {a}/{b}），疑似代理改写", {
        a: gpo.hard_passed,
        b: gpo.hard_total,
      }, "gpt_official");
    }
  }
  const idSig = v.identity_signals;
  if (idSig && idSig.status === "split" && !acCodes.has("jev_identity_model_split")) {
    const models = (idSig.split_models ?? []).filter(Boolean).join(" / ");
    add(
      "bad",
      models ? "API 物理身份检出同单模型分裂（{models}）" : "API 物理身份检出同单模型分裂",
      models ? { models } : undefined,
      "identity_signals",
    );
  } else if (idSig && idSig.status === "named_other") {
    const named = (idSig.named_model || "").trim();
    add(
      "bad",
      named ? "API 物理身份直指实际模型 {model}，与声称不符" : "API 物理身份直指其他底层模型，与声称不符",
      named ? { model: named } : undefined,
      "identity_signals",
    );
  } else if (idSig && idSig.status === "swallowed") {
    add("warn", "中转静默吞掉 reasoning_effort 参数，存在降智风险", undefined, "identity_signals");
  }
  const stealth = v.stealth_session;
  if (
    stealth &&
    stealth.status === "split_confirmed" &&
    !acCodes.has("jev_sticky_token_drop") &&
    !acCodes.has("jev_sticky_sig_switch")
  ) {
    const poolModel = (stealth.pool_named_model || "").trim();
    add(
      "bad",
      poolModel ? "同会话粘性检测检出中途分流（底层池暴露 {model}）" : "同会话粘性检测检出中途分流",
      poolModel ? { model: poolModel } : undefined,
      "stealth_session",
    );
  }
  const ti = v.token_inflation;
  if (ti && !ti.error && ti.status === "inflated") {
    const fmt = (n: number | null | undefined) =>
      typeof n === "number" && Number.isFinite(n) ? `${n >= 0 ? "+" : ""}${n.toFixed(1)}%` : "—";
    add("warn", "Token 计量明显膨胀（输入 {inPct} / 输出 {outPct}，暂不计分）", {
      inPct: fmt(ti.input_inflation_pct ?? ti.payload_input_inflation_pct),
      outPct: fmt(ti.output_inflation_pct ?? ti.echo_output_inflation_pct),
    }, "token_inflation");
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
  const strictVision = Boolean(model && requiresVisionAccuracy(model));
  const flagshipGPT = Boolean(model && isFlagshipGPTReasoning(model));
  const matchedNumeric = Boolean(
    f && !f.error && f.basis === "numeric" && !f.low_confidence && fp === "match",
  );
  if (iq && typeof iq.score === "number" && !errored.iq) {
    if (isChannelMode) {
      const flagshipIQCollapse = flagshipGPT && iq.complete !== false && iq.score < 60;
      if (flagshipIQCollapse) {
        add("warn", "旗舰模型推理实测仅 {n}/100，明显低于同代基线，疑似降档降智", { n: iq.score }, "iq");
      } else if (v.capability?.low_alert === true || (iq.score < 40 && !matchedNumeric)) {
        add("warn", "能力实测异常偏低：推理 {n}/100", { n: iq.score }, "iq");
      }
    } else if (iq.score <= 60) {
      add("warn", "推理表现偏低：{n}/100", { n: iq.score }, "iq");
    }
  }
  const vis = v.vision;
  const hasVisionAntiCheat =
    Boolean(visionOCRHit) ||
    Boolean(visionHiddenCheat) ||
    acCodes.has("vision_ocr_injection") ||
    acCodes.has("vision_hidden_cheat_instruction") ||
    acCodes.has("vision_agent_file_tool") ||
    acCodes.has("vision_zero_token_replay");
  if (strictVision && vis && !vis.error && !vis.skipped && !hasVisionAntiCheat) {
    const visScore = typeof vis.score === "number" ? Math.round(vis.score) : 0;
    const ansMax = vis.answer_max || 50;
    const ansScore = typeof vis.answer_score === "number" ? vis.answer_score : 0;
    if (!vis.recognized) {
      add("warn", "旗舰模型识图未通过：未能从 K 线图读出有效整数", undefined, "vision");
    } else if (ansScore === 0) {
      add("warn", "旗舰模型 K 线精读未通过（{score}/100，期望 {expected}），疑似降智或识图链路异常", {
        score: visScore,
        expected: vis.question?.expected || "—",
      }, "vision");
    } else if (ansScore < ansMax) {
      add("note", "旗舰模型 K 线精读存在误差（{score}/100）", { score: visScore }, "vision");
    }
  }
  const failedParts = parts.filter((p) => errored[p.key]);
  const failedWeight = failedParts.reduce((n, p) => n + (p.coefficient || 0), 0);
  if (failedParts.length > 0) add("note", "{n} 项请求失败，按 0 分计入", { n: failedParts.length }, "probe-timeline");

  const order: Record<FindingTone, number> = { bad: 0, warn: 1, note: 2 };
  findings.sort((a, b) => order[a.tone] - order[b.tone]);

  const level: VerdictLevel =
    cheated || Boolean(visionOCRHit) || Boolean(visionHiddenCheat) || fp === "fake" || Boolean(t?.sig_forged || t?.replay_confessed)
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

export type ChipGroup = "claude" | "deepseek" | "kimi" | "gpt";

const CLAUDE_CHIP_TIPS: Record<string, string> = {
  fresh: "解析思维链签名 ch.f21 时间戳，核验是否为当次实时签发（复签表示来自历史旧签池）。",
  zero: "结合极简 hi 用量与行为探针，核验渠道是否暗中注入额外系统提示词。",
  ccmax: "检测上游是否通过 Claude Code Max / Agent SDK / claude.ai 网页逆向池转发请求。",
  awsb: "AWS Bedrock / 企业托管节点签名与错误响应特征，仅作底层来源参考。",
  system: "核验你发送的 system prompt 是否被原样透传给模型，而非被替换或丢弃。",
  force: "核验未传 cache_control 时，上游是否强制改写并按缓存计费。",
  mimic: "上游屏蔽默认探测头，已自动切换为兼容官方客户端请求头完成审计。",
};

const DEEPSEEK_CHIP_TIPS: Record<string, string> = {
  origin: "综合 DeepSeek 原厂协议与帧特征，区分官方直连、代理改写与非官方替代渠道。",
  logprobs: "核验接口是否完整透传官方 top_logprobs 概率字段。",
  cache_fields: "核验 usage 是否返回 DeepSeek 原生 prompt_cache_hit/miss_tokens 字段。",
  tool_id: "核验工具调用 ID 是否符合 DeepSeek 官方 call_00_ 前缀规范。",
  strict: "发送越界参数核验是否严格返回 400（200 软着陆表示被代理吞掉或伪装）。",
  sse: "核验流式 SSE 数据帧结构是否保持原厂形态而未被二次重打包。",
  search: "核验渠道是否支持 DeepSeek 原生 /v1/tools/search 联网接口。",
};

const KIMI_CHIP_TIPS: Record<string, string> = {
  kvv: "基于 Moonshot 官方 Kimi-Vendor-Verifier（KVV）套件核验接口与合约一致性。",
  mode: "区分 Moonshot 官方 1P 接口与第三方开源权重 3P 部署形态。",
  bounds: "核验越界采样参数是否被严格拒收，防止 HTTP 200 软着陆伪装。",
  tool128: "核验接口是否完整支持 128 字符长工具名而不截断或报错。",
  pattern: "核验工具参数 JSON Schema 正则约束是否被完整保真透传。",
  tokens: "对比官方分词基准，检查 prompt_tokens 计量是否存在异常偏移。",
  schema: "核验 strict json_schema 结构化输出是否严格遵守协议规范。",
};

const GPT_CHIP_TIPS: Record<string, string> = {
  origin: "综合 OpenAI /v1/responses 协议与流式事件特征，判断是否为官方原厂渠道。",
  mode: "区分 OpenAI 1P API 直连与 Codex OAuth 官方网关通道。",
  tier: "上游响应回显的 OpenAI service_tier 算力服务档位。",
  wire: "核验 OpenAI /v1/responses 原生 SSE 事件流与字段结构是否完整。",
  strictness: "核验非法 input 结构与协议枚举是否严格返回 HTTP 400 拒绝。",
  bounds: "核验越界采样参数边界（Codex/推理网关可能归一化剥离，作参考项）。",
  effort: "核验 reasoning.effort 推理档位参数校验与支持情况。",
  effort_scaling: "对比 reasoning.effort=low 与 high 在约束求解题上的实际推理消耗与回显档位，识别静默锁低档或剥离推理降智。",
  encrypted: "核验响应是否返回官方加密推理块（reasoning / encrypted_content）。",
};

export function channelChipTip(group: ChipGroup, key: string): string | undefined {
  switch (group) {
    case "claude":
      return CLAUDE_CHIP_TIPS[key];
    case "deepseek":
      return DEEPSEEK_CHIP_TIPS[key];
    case "kimi":
      return KIMI_CHIP_TIPS[key];
    case "gpt":
      return GPT_CHIP_TIPS[key];
  }
}

export function channelChips(v: DetectVerdict): Chip[] {
  const checks = new Map(effectiveClaudeDeepChecks(v).map((c) => [c.name, c] as const));
  const out: Chip[] = [];
  const push = (key: string, label: string, value: string, state: ChipState) =>
    out.push({ key, label, value, state });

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
  const push = (key: string, label: string, value: string, state: ChipState) =>
    out.push({ key, label, value, state });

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
  const push = (key: string, label: string, value: string, state: ChipState) =>
    out.push({ key, label, value, state });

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
  const push = (key: string, label: string, value: string, state: ChipState) =>
    out.push({ key, label, value, state });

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

  const effScale = checks.get("effort_scaling");
  if (effScale) {
    if (effScale.skipped) push("effort_scaling", "推理档位", "不定", "unsure");
    else if (gpo.effort_clamped) push("effort_scaling", "推理档位", "锁档降智", "no");
    else push("effort_scaling", "推理档位", effScale.pass ? "生效" : "未扩展", effScale.pass ? "ok" : "warn");
  }

  const enc = checks.get("encrypted_reasoning");
  if (enc) {
    if (enc.skipped) push("encrypted", "加密推理块", "不定", "unsure");
    else push("encrypted", "加密推理块", enc.pass ? "支持" : "无", enc.pass ? "ok" : "info");
  }

  return out;
}

export interface AbortedReportInfo {
  isPreflightAbort: boolean;
  isCancelled: boolean;
  message: string;
  hintKey: string;
  httpStatus: number | null;
}

function hasAnySectionData(v: DetectVerdict | null | undefined): boolean {
  if (!v) return false;
  return Boolean(
    v.fingerprint ||
      v.injection ||
      v.iq ||
      v.vision ||
      v.tools ||
      v.web ||
      v.thinking ||
      v.knowledge ||
      v.cache ||
      v.claude_deep ||
      v.force_cache ||
      v.deepseek_official ||
      v.kimi_kvv ||
      v.gpt_official ||
      v.tokenizer ||
      v.identity_signals ||
      v.stealth_session ||
      v.token_inflation ||
      v.pelican ||
      v.anticheat?.detected ||
      (v.anticheat?.warnings?.length ?? 0) > 0,
  );
}

function abortTroubleshootingHint(message: string, isCancelled: boolean): { hintKey: string; httpStatus: number | null } {
  if (isCancelled) {
    return {
      hintKey: "本次检测已被手动停止，未生成有效评分；可直接返回首页重新发起检测。",
      httpStatus: null,
    };
  }
  const m = message.match(/HTTP\s+(\d{3})/i);
  const httpStatus = m ? Number(m[1]) : null;
  const lower = message.toLowerCase();
  if (
    lower.includes("claude code") ||
    lower.includes("codex") ||
    lower.includes("仅允许官方")
  ) {
    return {
      hintKey: "上游分组限制仅允许官方客户端访问，自动兼容模拟仍被拒绝；请换用支持标准 API 的分组或直连通道。",
      httpStatus,
    };
  }
  if (
    httpStatus === 404 ||
    lower.includes("not configured") ||
    lower.includes("model not found") ||
    lower.includes("does not exist") ||
    lower.includes("不支持此模型")
  ) {
    return {
      hintKey: "上游网关未配置该模型名：请返回首页点击「从当前网关拉取」选择实际可用模型名，或核对中转站模型映射。",
      httpStatus,
    };
  }
  if (
    httpStatus === 401 ||
    httpStatus === 403 ||
    lower.includes("invalid token") ||
    lower.includes("unauthorized") ||
    lower.includes("insufficient") ||
    lower.includes("余额") ||
    lower.includes("额度") ||
    lower.includes("拒绝鉴权")
  ) {
    return {
      hintKey: "上游拒绝鉴权或余额不足：请检查 API Key 是否有效、分组权限是否放行该模型，以及账户余额是否充足。",
      httpStatus,
    };
  }
  if (
    httpStatus === 502 ||
    httpStatus === 503 ||
    httpStatus === 504 ||
    lower.includes("no such host") ||
    lower.includes("connection refused") ||
    lower.includes("connection reset") ||
    lower.includes("timeout") ||
    lower.includes("超时")
  ) {
    return {
      hintKey: "上游接口连接异常或临时不可用：请确认接口地址可公网访问、TLS 证书正常后稍后重试。",
      httpStatus,
    };
  }
  return {
    hintKey: "本次检测在预检阶段即遭上游拒绝，未能采集任何有效数据；请核对接口地址、密钥或模型名后重新检测。",
    httpStatus,
  };
}

// Detects a finished report that aborted completely with zero section data
// (both new reports carrying verdict.abort_error and historical preflight-aborted
// partial reports where 100% of probes failed and verdict.total is null).
export function resolveAbortedReport(
  status: string | undefined,
  verdict: DetectVerdict | null | undefined,
  probes: Probe[] | undefined,
): AbortedReportInfo | null {
  if (status === "queued" || status === "running") return null;
  if (verdict?.total) return null;

  const explicit = (verdict?.abort_error || "").trim();
  if (explicit) {
    const isCancelled = status === "cancelled";
    const { hintKey, httpStatus } = abortTroubleshootingHint(explicit, isCancelled);
    return {
      isPreflightAbort: true,
      isCancelled,
      message: explicit,
      hintKey,
      httpStatus,
    };
  }

  const list = probes ?? [];
  if (list.length === 0 || hasAnySectionData(verdict)) return null;
  const allTerminatedFailed = list.every(
    (p) => p.status === "error" || p.status === "cancelled",
  );
  if (!allTerminatedFailed) return null;

  const isCancelled =
    status === "cancelled" || list.every((p) => p.status === "cancelled");
  const firstErr = (list.find((p) => p.error?.trim())?.error || "").trim();
  const isPreflightAbort =
    !isCancelled &&
    (/^整单失败[:：]/.test(firstErr) ||
      (Boolean(firstErr) && list.every((p) => (p.error || "").trim() === firstErr)));
  const message =
    firstErr || (isCancelled ? "检测已停止" : "上游请求全部失败，未能采集有效数据");
  const { hintKey, httpStatus } = abortTroubleshootingHint(message, isCancelled);
  return {
    isPreflightAbort,
    isCancelled,
    message,
    hintKey,
    httpStatus,
  };
}
