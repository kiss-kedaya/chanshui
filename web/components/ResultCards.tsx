"use client";
import { ReactNode, useRef, useState } from "react";
import AnimatedNumber from "@/components/AnimatedNumber";
import ResultSkeleton from "@/components/ResultSkeleton";
import ConversationPanel, { trConvReason } from "@/components/ConversationPanel";
import ErrorFold from "@/components/ErrorFold";
import Hint from "@/components/Hint";
import Icon from "@/components/Icon";
import PelicanDeck from "@/components/PelicanDeck";
import ScoreHero from "@/components/ScoreHero";
import type { DetectionTiming } from "@/components/ElapsedTime";
import {
  antiCheatCodeMeta,
  effectiveClaudeDeepChecks,
  effectiveInjection,
  formatSigAgeParts,
  isUnscoredAntiCheatSignal,
  modelFamily,
  presentedTotal,
  probabilityVisible,
  resolveAbortedReport,
  resolveFingerprintState,
  thinkingHasFreshSignature,
  thinkingHasStaleSignature,
} from "@/lib/report-view";
import {
  AntiCheatSignal,
  CertMeta,
  DetectVerdict,
  Probe,
  TokenInflationRound,
  TokenInflationVerdict,
} from "@/lib/api";
import { translateError } from "@/lib/error-i18n";
import { formatLocaleDate, formatLocaleNumber, useI18n } from "@/lib/i18n";

type Translator = (source: string, vars?: Record<string, string | number>) => string;

function isInternalTag(tag: string): boolean {
  return /^版式[:：]/.test(tag);
}

function trTag(tag: string, tr: Translator): string {
  const m = tag.match(/^(库存|实例|种子)[:：](.+)$/);
  if (m) return tr(m[1]) + ":" + m[2];
  return tr(tag);
}

function trAntiCheatSummary(summary: string, tr: Translator): string {
  const m1 = summary.match(/^检测到 (\d+) 项针对性作假证据（(.+)），对应板块已按 0 分计入。$/);
  if (m1) {
    const titles = m1[2]
      .split("、")
      .map((item) => tr(item.trim()))
      .join(", ");
    return tr("检测到 {n} 项针对性作假证据（{titles}），对应板块已按 0 分计入。", { n: m1[1], titles });
  }
  const m2 = summary.match(/^目标域名命中已确认针对本站作假规则（(.+)），未发起上游请求，直接按 0 分处置。$/);
  if (m2) return tr("目标域名命中已确认针对本站作假规则（{host}），未发起上游请求，直接按 0 分处置。", { host: m2[1] });
  const m3 = summary.match(/^检测到 (\d+) 项鹈鹕画图作假证据（(.+)），鹈鹕画图不计入渠道总分，仅作证据展示。$/);
  if (m3) {
    const titles = m3[2]
      .split("、")
      .map((item) => tr(item.trim()))
      .join(", ");
    return tr("检测到 {n} 项鹈鹕画图作假证据（{titles}），鹈鹕画图不计入渠道总分，仅作证据展示。", { n: m3[1], titles });
  }
  return tr(summary);
}

function trForceCacheConclusion(conclusion: string, tr: Translator): string {
  if (!conclusion) return "";
  const http = conclusion.match(/^(.+) 返回 HTTP (\d+)，样本不定$/);
  if (http) return tr("{label} 返回 HTTP {status}，样本不定", { label: tr(http[1]), status: http[2] });
  const mixed = conclusion.match(/^样本介于两者之间：input=(\d+) write5m=(\d+) write1h=(\d+) read=(\d+)$/);
  if (mixed) {
    return tr("样本介于两者之间：input={input} write5m={write5m} write1h={write1h} read={read}", {
      input: mixed[1],
      write5m: mixed[2],
      write1h: mixed[3],
      read: mixed[4],
    });
  }
  const segs = conclusion.split("；");
  if (segs.length > 1) {
    const mapped = segs.map((seg) => trForceCacheConclusion(seg, tr));
    return mapped.every((m, idx) => m === segs[idx]) ? conclusion : mapped.join("; ");
  }
  return tr(conclusion);
}

function trNote(note: string | undefined, tr: Translator): string | undefined {
  if (!note) return note;
  const thresh = note.match(/^Claude 按缓存首写阈值反推：首写 (\d+) token，名义门槛 (\d+)，隐藏 (\d+)。$/);
  if (thresh) {
    return tr("Claude 按缓存首写阈值反推：首写 {threshold} token，名义门槛 {nominal}，隐藏 {hidden}。", {
      threshold: thresh[1],
      nominal: thresh[2],
      hidden: thresh[3],
    });
  }
  const gptThresh = note.match(/^GPT 按缓存首写\/首读阈值反推：首触 (\d+) token，名义门槛 (\d+)，隐藏 (\d+)。(.*)$/);
  if (gptThresh) {
    const head = tr("GPT 按缓存首写/首读阈值反推：首触 {threshold} token，名义门槛 {nominal}，隐藏 {hidden}。", {
      threshold: gptThresh[1],
      nominal: gptThresh[2],
      hidden: gptThresh[3],
    });
    const tail = gptThresh[4]?.trim();
    return tail ? `${head} ${tr(tail)}` : head;
  }
  const visInj = note.match(/^Claude 探针最短请求（(\d+) 字符）总输入已达 (\d+) token（首写 (\d+)），实测注入约 (\d+) token。$/);
  if (visInj) {
    return tr("Claude 探针最短请求（{chars} 字符）总输入已达 {total} token（首写 {threshold}），实测注入约 {inj} token。", {
      chars: visInj[1],
      total: visInj[2],
      threshold: visInj[3],
      inj: visInj[4],
    });
  }
  const gptVisInj = note.match(/^GPT 探针最短请求（(\d+) 字符）总输入已达 (\d+) token(?:（首触 (\d+)）)?，实测可见注入约 (\d+) token。$/);
  if (gptVisInj) {
    if (gptVisInj[3]) {
      return tr("GPT 探针最短请求（{chars} 字符）总输入已达 {total} token（首触 {threshold}），实测可见注入约 {inj} token。", {
        chars: gptVisInj[1],
        total: gptVisInj[2],
        threshold: gptVisInj[3],
        inj: gptVisInj[4],
      });
    }
    return tr("GPT 探针最短请求（{chars} 字符）总输入已达 {total} token，实测可见注入约 {inj} token。", {
      chars: gptVisInj[1],
      total: gptVisInj[2],
      inj: gptVisInj[4],
    });
  }
  const behFb = note.match(/^数字库没有该家族基线，已用行为库 (\d+) 个候选直接比对；最像 ([^（]+)（相似度 ([0-9.]+)%）。(.*)$/);
  if (behFb) {
    const tail = behFb[4]?.trim();
    const head = tr("数字库没有该家族基线，已用行为库 {n} 个候选直接比对；最像 {model}（相似度 {sim}%）。", {
      n: behFb[1],
      model: behFb[2],
      sim: behFb[3],
    });
    return tail ? `${head} ${tr(tail)}` : head;
  }
  const zeroSamples = note.match(/^(\d+) 次里没有拿到有效数字样本，这项记 0 分。$/);
  if (zeroSamples) return tr("{n} 次里没有拿到有效数字样本，这项记 0 分。", { n: zeroSamples[1] });
  const iqNote = note.match(
    /^当前卷面 (\d+)；半分仅在卷面展示，不进入百分制通过分。失败请求标记未完成，但已答题目照常计分，不伪装为模型答错。$/,
  );
  if (iqNote) {
    return tr(
      "当前卷面 {n}；半分仅在卷面展示，不进入百分制通过分。失败请求标记未完成，但已答题目照常计分，不伪装为模型答错。",
      { n: iqNote[1] },
    );
  }
  if (note.startsWith("行为探针失败：")) {
    return tr("行为探针失败：") + translateError(note.slice("行为探针失败：".length), tr);
  }
  if (note.startsWith("目标域名命中已确认针对本站作假规则")) {
    return trAntiCheatSummary(note, tr);
  }
  const parts = note
    .split(/(?<=。)\s+/)
    .map((p) => p.trim())
    .filter(Boolean);
  if (parts.length > 1) {
    const mapped = parts.map((p) => trNote(p, tr) || p);
    return mapped.every((m, idx) => m === parts[idx]) ? note : mapped.join(" ");
  }
  return tr(note);
}

function trKnowledgeGap(text: string, tr: Translator): string {
  const m = text.match(/^有 (\d+) 题结果对不上，未用它们移动边界$/);
  if (m) return tr("有 {n} 题结果对不上，未用它们移动边界", { n: m[1] });
  return tr(text);
}

function trKnowledgeSuspect(text: string, tr: Translator): string {
  const m = text.match(/^答对了 (\d+) 天前的事件（(.+)），疑似联网$/);
  if (m) return tr("答对了 {days} 天前的事件（{event}），疑似联网", { days: m[1], event: m[2] });
  const live = text.match(/^命中昨日（([0-9-]+)）BTC\/ETH 实时日线四价（误差 ≤1\.5%），疑似偷偷联网$/);
  if (live) return tr("命中昨日（{date}）BTC/ETH 实时日线四价（误差 ≤1.5%），疑似偷偷联网", { date: live[1] });
  return tr(text);
}

function trKnowledgeEvent(event: string, tr: Translator): string {
  if (event === "昨日 BTC/ETH 日线四价诱饵") return tr("昨日 BTC/ETH 日线四价诱饵");
  return event;
}

function trKnowledgeBaseline(text: string, tr: Translator): string {
  const m = text.match(/^实测知识上界早于该型号常见基线（预期 ≥ ([0-9-]+)），疑似降代或套壳旧模型$/);
  if (m) return tr("实测知识上界早于该型号常见基线（预期 ≥ {date}），疑似降代或套壳旧模型", { date: m[1] });
  return tr(text);
}

function trKnowledgeReason(reason: string, tr: Translator): string {
  if (!reason) return "";
  const isSuspect = (s: string) =>
    /^答对了 (\d+) 天前的事件（(.+)），疑似联网$/.test(s) ||
    /^命中昨日（([0-9-]+)）BTC\/ETH 实时日线四价（误差 ≤1\.5%），疑似偷偷联网$/.test(s);
  const segs = reason
    .split(/(?<=。)\s*/)
    .map((s) => s.trim())
    .filter(Boolean);
  if (segs.length <= 1) {
    const clean = reason.replace(/。$/, "");
    if (/^有 (\d+) 题结果对不上，未用它们移动边界$/.test(clean)) return trKnowledgeGap(clean, tr);
    if (isSuspect(clean)) return trKnowledgeSuspect(clean, tr);
    if (/^实测知识上界早于该型号常见基线（预期 ≥ ([0-9-]+)），疑似降代或套壳旧模型$/.test(clean))
      return trKnowledgeBaseline(clean, tr);
    return tr(reason);
  }
  const endSentence = (s: string) =>
    /[.。!?]$/.test(s) ? s : /[\u4e00-\u9fff\u3040-\u30ff]/.test(s) ? s + "。" : s + ".";
  const mapped = segs.map((seg) => {
    const clean = seg.replace(/。$/, "");
    if (/^有 (\d+) 题结果对不上，未用它们移动边界$/.test(clean)) return endSentence(trKnowledgeGap(clean, tr));
    if (isSuspect(clean)) return endSentence(trKnowledgeSuspect(clean, tr));
    if (/^实测知识上界早于该型号常见基线（预期 ≥ ([0-9-]+)），疑似降代或套壳旧模型$/.test(clean))
      return endSentence(trKnowledgeBaseline(clean, tr));
    return tr(seg);
  });
  return mapped.every((m, idx) => m === segs[idx]) ? reason : mapped.join(" ");
}

function trThinkingReason(reason: string, tr: Translator): string {
  if (!reason) return "";
  if (reason.startsWith("目标域名命中已确认针对本站作假规则")) {
    return trAntiCheatSummary(reason, tr);
  }
  const exact = tr(reason);
  if (exact !== reason) return exact;
  const body = reason.replace(/。$/, "");
  const segs = body
    .split("；")
    .map((s) => s.trim())
    .filter(Boolean);
  if (segs.length === 0) return reason;
  const mapped = segs.map((seg) => {
    const forged = seg.match(/^检测到伪造思维链签名，思维链项记 0 分(?:（([\s\S]+)）)?$/);
    if (forged) {
      const head = tr("检测到伪造思维链签名，思维链项记 0 分");
      return forged[1] ? `${head} (${tr(forged[1])})` : head;
    }
    const reused = seg.match(/^复用 (.+) 的签名$/);
    if (reused) return tr("复用 {source} 的签名", { source: reused[1] });
    const mismatch = seg.match(/^签名型号 (.+) 与请求不符（-2）$/);
    if (mismatch) return tr("签名型号 {model} 与请求不符（-2）", { model: mismatch[1] });
    const summary = seg.match(/^摘要 (\d+)\/(\d+)$/);
    if (summary) return tr("摘要 {a}/{b}", { a: summary[1], b: summary[2] });
    const sig = seg.match(/^签名 (\d+)\/(\d+)$/);
    if (sig) return tr("签名 {a}/{b}", { a: sig[1], b: sig[2] });
    const replay = seg.match(/^原始续轮 (\d+)\/(\d+)$/);
    if (replay) return tr("原始续轮 {a}/{b}", { a: replay[1], b: replay[2] });
    const tamper = seg.match(/^篡改拒绝 (\d+)\/(\d+)$/);
    if (tamper) return tr("篡改拒绝 {a}/{b}", { a: tamper[1], b: tamper[2] });
    const selfReport = seg.match(/^自述：([\s\S]+)$/);
    if (selfReport) return tr("自述：{text}", { text: selfReport[1] });
    const struct = seg.match(/^签名结构 (.+?)(?:（(\d+) 字段(?:，([^）]+))?）)?$/);
    if (struct) {
      const cls = tr(sigShort(struct[1]));
      if (struct[2] && struct[3]) {
        return tr("签名结构 {cls}（{n} 字段，{infra}）", { cls, n: struct[2], infra: struct[3] });
      }
      if (struct[2]) {
        return tr("签名结构 {cls}（{n} 字段）", { cls, n: struct[2] });
      }
      return tr("签名结构 {cls}", { cls });
    }
    const strict = seg.match(/^协议严格性 (\d+)\/(\d+)(?:（未拒绝：(.+)）)?$/);
    if (strict) {
      if (strict[3]) {
        const items = strict[3]
          .replace(/ 等 (\d+) 项$/, (_, n) => tr(" 等 {n} 项", { n }))
          .replace(/、/g, ", ");
        return tr("协议严格性 {a}/{b}（未拒绝：{items}）", { a: strict[1], b: strict[2], items });
      }
      return tr("协议严格性 {a}/{b}", { a: strict[1], b: strict[2] });
    }
    return tr(seg);
  });
  return mapped.every((m, idx) => m === segs[idx]) ? reason : mapped.join("; ");
}

function trCapabilityReason(reason: string, tr: Translator): string {
  if (!reason) return "";
  if (reason.startsWith("目标域名命中已确认针对本站作假规则")) {
    return trAntiCheatSummary(reason, tr);
  }
  const auth = reason.match(/^Search 接口鉴权失败（HTTP (\d+)）。$/);
  if (auth) return tr("Search 接口鉴权失败（HTTP {status}）。", { status: auth[1] });
  const unavail = reason.match(/^Search 接口暂时不可用（HTTP (\d+)）。$/);
  if (unavail) return tr("Search 接口暂时不可用（HTTP {status}）。", { status: unavail[1] });
  const http = reason.match(/^Search 接口返回 HTTP (\d+)。$/);
  if (http) return tr("Search 接口返回 HTTP {status}。", { status: http[1] });
  const ok = reason.match(/^DeepSeek Search API 返回 (\d+) 条有效结果，含标题、摘要和来源链接。$/);
  if (ok) return tr("DeepSeek Search API 返回 {n} 条有效结果，含标题、摘要和来源链接。", { n: ok[1] });
  return tr(reason);
}
function fmtSignedPct(value?: number | null): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  return (value >= 0 ? "+" : "") + value.toFixed(1) + "%";
}

function inflationTone(value?: number | null): "good" | "warn" | "bad" | "muted" {
  if (typeof value !== "number" || !Number.isFinite(value)) return "muted";
  if (value >= 35) return "bad";
  if (value >= 20) return "warn";
  return "good";
}

function echoInflationTone(value?: number | null): "good" | "warn" | "bad" | "muted" {
  if (typeof value !== "number" || !Number.isFinite(value)) return "muted";
  if (value >= 40) return "bad";
  if (value >= 25) return "warn";
  return "good";
}

function trInflationRole(row: TokenInflationRound, tr: Translator): string {
  const role = row.role || row.range;
  switch (role) {
    case "anchor":
      return tr("锚点(Hi)");
    case "generate":
      return tr("正文生成");
    case "echo":
      return tr("纯回声(OK)");
    case "payload":
      return tr("标定载荷");
    case "confirm":
      return tr("切号复核");
    default:
      return row.range;
  }
}

function trInflationStatus(status: string | undefined, tr: Translator): { text: string; cls: string } {
  switch (status) {
    case "normal":
      return { text: tr("正常"), cls: "good" };
    case "unattributed_reasoning":
      return { text: tr("含未拆分思考"), cls: "muted" };
    case "elevated":
      return { text: tr("偏高"), cls: "warn" };
    case "inflated":
      return { text: tr("明显膨胀"), cls: "bad" };
    case "blocked":
      return { text: tr("已拦截"), cls: "bad" };
    default:
      return { text: tr("无法判断"), cls: "muted" };
  }
}

function trInflationReason(ti: TokenInflationVerdict, tr: Translator): string {
  const reason = ti.reason || "";
  if (!reason) return "";
  if (reason.startsWith("目标域名命中已确认针对本站作假规则")) {
    return trAntiCheatSummary(reason, tr);
  }
  if (ti.method === "multiturn_conservation_v2") {
    const inPct =
      ti.payload_status === "pool_hop"
        ? tr("号池切号")
        : fmtSignedPct(ti.payload_input_inflation_pct ?? ti.input_inflation_pct);
    const outPct =
      ti.echo_status === "unattributed_reasoning"
        ? tr("含未拆分思考")
        : ti.echo_status === "pool_hop"
          ? tr("号池切号")
          : fmtSignedPct(ti.echo_output_inflation_pct ?? ti.output_inflation_pct);
    if (ti.status === "inflated") {
      return tr("输入标定增量 {inPct}，输出回声守恒 {outPct}；存在明显 token 膨胀（暂不计分）。", { inPct, outPct });
    }
    if (ti.status === "elevated") {
      return tr("输入标定增量 {inPct}，输出回声守恒 {outPct}；部分维度高于参考范围（暂不计分）。", { inPct, outPct });
    }
    if (ti.status === "normal") {
      return tr("输入标定增量 {inPct}，输出回声守恒 {outPct}；多轮守恒校验在正常范围内（暂不计分）。", { inPct, outPct });
    }
    if (ti.status === "unattributed_reasoning") {
      return tr("输入标定增量 {inPct}，输出回声守恒 {outPct}；接口未拆分隐藏思考，已按正常免误报（暂不计分）。", { inPct, outPct });
    }
    return tr(reason);
  }
  const inPct = fmtSignedPct(ti.input_inflation_pct);
  const outPct = fmtSignedPct(ti.output_inflation_pct);
  if (ti.status === "inflated") {
    return tr("总输入 {inPct}，总输出 {outPct}；存在明显 token 膨胀（暂不计分）。", { inPct, outPct });
  }
  if (ti.status === "elevated") {
    return tr("总输入 {inPct}，总输出 {outPct}；部分区间高于估算参考（暂不计分）。", { inPct, outPct });
  }
  if (ti.status === "normal") {
    return tr("总输入 {inPct}，总输出 {outPct}；三档区间均在正常分词误差范围内（暂不计分）。", { inPct, outPct });
  }
  return tr(reason);
}

// One heading per kind of evidence, so a long report reads as chapters
// instead of a flat pile of cards.
function Group({ id, title, children }: { id: string; title: string; children: ReactNode }) {
  const { t: tr, lang, locale } = useI18n();
  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  return (
    <section className="result-group" aria-labelledby={id}>
      <h2 className="group-title" id={id}>
        {tr(title)}
      </h2>
      <div className="group-cards">{children}</div>
    </section>
  );
}
function ScoreShare({ verdict, part }: { verdict: DetectVerdict; part: string }) {
  const { t: tr, lang, locale } = useI18n();
  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  const row = verdict.total?.parts?.find((item) => item.key === part && item.applicable);
  if (!row) return null;
  return (
    <b className={"score-chip" + (row.contribution === 0 ? " is-zero" : "")} title={tr("计入总分 / 系数")}>
      {row.contribution}/{row.coefficient}
    </b>
  );
}
function CardTitle({ title, label, text }: { title: string; label?: string; text?: string }) {
  const { t: tr, lang, locale } = useI18n();
  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  return (
    <div className="rc-title">
      <h3>{tr(title)}</h3>
      {text ? <Hint label={tr(label || title)} text={text} /> : null}
    </div>
  );
}
function Details({ label, value }: { label: string; value: unknown }) {
  const { t: tr, lang, locale } = useI18n();
  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  return (
    <details className="fold">
      <summary>{tr(label)}</summary>
      <pre>
        {typeof value === "string"
          ? value || tr("未回传")
          : JSON.stringify(value, null, 2)}
      </pre>
    </details>
  );
}


function sigShort(cls: string): string {
  if (cls.startsWith("伪造")) return "伪造签名";
  if (cls.startsWith("真签")) return "真签";
  if (cls.startsWith("历史")) return "历史缓存";
  if (cls.startsWith("标准信封")) return "标准信封";
  if (cls.startsWith("空信封")) return "空信封";
  if (cls.startsWith("半成品")) return "半成品";
  if (cls.startsWith("未识别")) return "未识别";
  if (cls.startsWith("无签")) return "无签";
  return cls;
}

const STRICT_POSITIVE_CHECKS = new Set([
  "response_fields",
  "context_injection",
  "count_tokens",
  "error_language",
]);

function strictStatusLabel(
  c: { name: string; status: number; pass: boolean; skipped?: boolean },
  tr: Translator,
): string {
  if (c.skipped) return tr("跳过");
  if (STRICT_POSITIVE_CHECKS.has(c.name)) {
    return c.pass ? tr("通过") : tr("未通过") + (c.status ? " " + c.status : "");
  }
  return c.pass ? tr("已拒绝") : tr("未拒绝") + " " + c.status;
}

const ANTICHEAT_SECTION_LABEL: Record<string, string> = {
  domain: "站点规则",
  fingerprint: "模型指纹",
  thinking: "思维链",
  deep: "深度体检",
  strictness: "协议校验",
  injection: "注入大小",
  cache: "缓存读写",
  forcecache: "强制缓存",
  iq: "推理表现",
  vision: "识图能力",
  pelican: "鹈鹕画图",
  tools: "工具调用",
  web: "联网检测",
  gpt_official: "GPT 官方协议",
  deepseek_official: "DeepSeek 原厂",
  kimi_kvv: "Kimi KVV",
  identity_signals: "API 物理身份",
  stealth_session: "粘性会话",
  stealth: "粘性会话",
  token_inflation: "Token 膨胀",
  cross_probe: "跨探针审计",
  upstream: "多上游特征",
};

function resolveAntiCheatTitle(sig: AntiCheatSignal, tr: Translator, lang: string): string {
  const meta = antiCheatCodeMeta(sig.code);
  const rawTitle = sig.title || meta?.label || sig.code;
  const translatedTitle = tr(rawTitle);
  return lang !== "zh" &&
    lang !== "zh-Hant" &&
    translatedTitle === rawTitle &&
    meta?.label &&
    /[\u4e00-\u9fff]/.test(rawTitle)
    ? tr(meta.label)
    : translatedTitle;
}

function trStealthStatus(
  status: string,
  tr: Translator,
): { text: string; badge: string; cls: "good" | "warn" | "bad" | "muted" } {
  switch (status) {
    case "normal":
      return { text: tr("会话粘性正常"), badge: tr("正常"), cls: "good" };
    case "pool_hop":
      return { text: tr("检出跨池切号"), badge: tr("切号观察"), cls: "warn" };
    case "split_confirmed":
      return { text: tr("检出中途分流"), badge: tr("检出分流"), cls: "bad" };
    case "skipped":
      return { text: tr("已跳过"), badge: tr("跳过"), cls: "muted" };
    default:
      return { text: tr("未定"), badge: tr("未定"), cls: "muted" };
  }
}

function trStealthRole(role: string, tr: Translator): string {
  switch (role) {
    case "t1_review":
      return tr("首轮审查");
    case "t2_followup":
      return tr("续轮追问");
    case "t3a_checkmate":
      return tr("将杀探针");
    case "t3b_cap_probe":
      return tr("上限探针");
    default:
      return role ? tr(role) : "—";
  }
}

function sigBytes(cls: string): string {
  const m = cls.match(/密文\s*(\d+)\s*字节/);
  return m ? m[1] + " B" : "";
}

// Only a 200 on the tampered signature proves it was accepted. A 429, 5xx,
// timeout or a 400 that is not about the signature says nothing either way.
function tamperView(t: { tamper_rejected?: boolean; tamper_status?: number }, tr: (source: string) => string) {
  if (t.tamper_rejected) return { cls: "ok", text: tr("被拒") };
  if (t.tamper_status === 200) return { cls: "no", text: tr("被接受") };
  return { cls: "skip", text: t.tamper_status ? "HTTP " + t.tamper_status : tr("不定") };
}

function knowledgeMark(row: { kind?: string; ok: boolean; unsure: boolean; error?: string }, tr: (source: string) => string) {
  if (row.kind === "know" || (row.ok && row.kind !== "wrong" && row.kind !== "error" && row.kind !== "invalid" && row.kind !== "refused")) {
    return { text: tr("知道"), cls: "good" };
  }
  if (row.kind === "refused") return { text: tr("拒答"), cls: "muted" };
  if (row.kind === "wrong" || (!row.ok && !row.unsure && !row.error && row.kind !== "unknown")) {
    return { text: tr("答错"), cls: "warn" };
  }
  if (row.kind === "invalid") return { text: tr("无效"), cls: "warn" };
  if (row.kind === "error" || row.error) return { text: tr("失败"), cls: "warn" };
  return { text: tr("不知道"), cls: "muted" };
}

function knowledgeLabel(k: { label?: string; cutoff?: string; correct?: number; total?: number }, tr: (source: string, vars?: Record<string, string | number>) => string) {
  if (k.label) {
    const range = k.label.match(/^知识≈(\S+) 至 (\S+)（(\d+) 问）$/);
    if (range) return tr("知识≈{lo} 至 {hi}（{n} 问）", { lo: range[1], hi: range[2], n: range[3] });
    const ge = k.label.match(/^知识≥(\S+)$/);
    if (ge) return tr("知识≥{lo}", { lo: ge[1] });
    const lt = k.label.match(/^知识＜(\S+)$/);
    if (lt) return tr("知识＜{hi}", { hi: lt[1] });
    return tr(k.label);
  }
  if (k.cutoff && /^\d{4}-\d{2}$/.test(k.cutoff)) return tr("旧报告自报 {cutoff}", { cutoff: k.cutoff });
  if (k.cutoff && k.total) return tr("知识≈{cutoff}（{a}/{b}）", { cutoff: k.cutoff, a: k.correct ?? 0, b: k.total });
  if (k.cutoff) return tr("知识≈{cutoff}", { cutoff: k.cutoff });
  return tr("知识≈未知");
}
export default function ResultCards({
  verdict: v,
  model,
  status,
  loading = false,
  collapsePendingSkeletons = false,
  showCache = false,
  probes,
  progress,
  timing,
  reportId,
  createdAt,
  cert,
  siteAlias,
  onOpenCertModal,
  compactQuickActions = false,
}: {
  verdict: DetectVerdict;
  model?: string;
  status?: string;
  loading?: boolean;
  collapsePendingSkeletons?: boolean;
  showCache?: boolean;
  probes?: Probe[];
  progress?: { done: number; total: number };
  timing?: DetectionTiming;
  reportId?: string;
  createdAt?: string;
  cert?: CertMeta | null;
  siteAlias?: string;
  onOpenCertModal?: () => void;
  compactQuickActions?: boolean;
}) {
  const { t: tr, lang, locale } = useI18n();
  const resultsRef = useRef<HTMLDivElement>(null);
  const [allExpanded, setAllExpanded] = useState(false);
  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  const a = v.injection,
    f = v.fingerprint,
    t = v.thinking,
    q = v.iq;
  // v0.1.27/28 落库的报告里 signals/asks 可能是 null（后端 nil 切片），
  // 旧报告不会被重写，所以前端必须兜底。
  const knowledge = v.knowledge;
  const inflation = v.token_inflation;
  const vision = v.vision;
  const integrity = v.integrity;
  const claude = (model || "").toLowerCase().startsWith("claude-");
  const deepseek = (model || "").toLowerCase().includes("deepseek");
  const kimi = modelFamily(model || "") === "kimi";
  const gpt = modelFamily(model || "") === "gpt";
  const dso = v.deepseek_official;
  const kvv = v.kimi_kvv;
  const gpo = v.gpt_official;
  const tok = v.tokenizer;
  const idSig = v.identity_signals;
  const stealth = v.stealth_session;
  const cache = v.cache;
  const conversationCache = Boolean(v.conversation && cache?.samples?.length);
  const cacheSamples = cache?.samples ?? [];
  const cacheTransitions = cache?.transitions ?? [];
  const effInj = effectiveInjection(a);
  const isThresholdScan = a?.mode === "cache_threshold" || a?.mode === "visible_injection";
  const isVisibleInjection = Boolean(effInj?.visible);
  const injectionFirstTrigger =
    isThresholdScan && a?.points?.length
      ? Math.min(
          ...a.points
            .filter((point) => (point.write ?? 0) > 0 || (point.read ?? 0) > 0)
            .map((point) => point.n),
        )
      : null;
  const thirdCache = cacheSamples.length ? cacheSamples[cacheSamples.length - 1] : undefined;
  const previousCache = cacheSamples.length > 1 ? cacheSamples[cacheSamples.length - 2] : undefined;
  const thirdTotal = thirdCache && thirdCache.read_reported !== false ? thirdCache.total : null;
  const previousCacheTotal = previousCache
    ? cache?.third_read_baseline != null
      ? cache.third_read_baseline
      : previousCache.read_reported !== false
        ? previousCache.write_reported === true
          ? previousCache.read + previousCache.write
          : previousCache.read
        : null
    : null;
  const cacheKnown = cache?.status !== "unknown" && cache?.third_read_ratio != null;
  const reportedReads = cacheSamples.filter(
    (row) => row.read_reported !== false && !row.error,
  ).length;
  const readOnlyCache =
    cacheSamples.length > 1 &&
    cacheSamples.every((row) => row.write_reported === false && !row.error) &&
    reportedReads >= 2;
  const cacheToken = (value?: number | null, reported?: boolean) =>
    reported === false || value == null || !Number.isFinite(value) ? "—" : value;
  const cacheRate = (value?: number | null) =>
    value == null || !Number.isFinite(value) ? "—" : value.toFixed(2) + "%";
  const behavioral = f?.basis === "behavioral";
  const sampleLimit =
    f?.sample_limit ?? (f?.confidence_reached === undefined ? 3 : 10);
  const fpState = resolveFingerprintState(model || "", f);
  const diluted = fpState === "fake";
  const suspicious = fpState === "suspicious";
  const strictChecks = t?.strictness ?? [];
  const strictAnswered = strictChecks.filter((c) => !c.skipped).length;
  const strictPassed = strictChecks.filter((c) => c.pass && !c.skipped).length;
  const scored: DetectVerdict = v.total
    ? {
        ...v,
        total: {
          ...v.total,
          ...presentedTotal(v.total.score, v.total.parts, fpState, v.anticheat, effInj, {
            model: model || "",
            vision: v.vision,
            mode: v.total.mode,
          }),
        },
      }
    : v;
  const anticheat = v.anticheat;
  const anticheatWarnings = anticheat?.warnings ?? [];
  const aborted = !loading ? resolveAbortedReport(status, v, probes) : null;
  if (aborted) {
    return (
      <div ref={resultsRef} className="results results-settled">
        <section
          id="card-aborted"
          className="result-card score-hero is-aborted"
          data-level={aborted.isCancelled ? "unknown" : "fake"}
        >
          <div className="sh-aborted-head">
            <h2 className="sh-kicker">
              {aborted.isCancelled
                ? tr("检测已停止")
                : aborted.isPreflightAbort
                  ? tr("预检已中止")
                  : tr("检测未完成")}
            </h2>
            {aborted.httpStatus != null && (
              <span className="sh-abort-code is-pill">HTTP {aborted.httpStatus}</span>
            )}
          </div>
          <p className="sh-headline">
            {aborted.isCancelled
              ? tr("检测已停止，未生成评分")
              : tr("检测失败 · 上游拒绝请求")}
          </p>
          <p className="sh-lede">{tr(aborted.hintKey)}</p>
          <div className="sh-abort-error">
            <ErrorFold text={aborted.message} />
          </div>
          <div className="sh-abort-actions">
            <a
              className="btn-primary"
              href={model ? "/?model=" + encodeURIComponent(model) : "/"}
            >
              <Icon name="refresh" width="14" height="14" />
              <span>{tr("修改配置重新检测")}</span>
            </a>
            <a className="btn-secondary" href="/history">
              <span>{tr("查看全部报告")}</span>
            </a>
          </div>
        </section>
      </div>
    );
  }
  const sectionSet = v.sections && v.sections.length > 0 ? new Set(v.sections) : null;
  const collapseEmpty = collapsePendingSkeletons && loading;
  const wantSection = (id: string) => !sectionSet || sectionSet.has(id);
  const showFingerprint = collapseEmpty ? Boolean(f) : wantSection("fingerprint") || Boolean(f);
  const showInjection = collapseEmpty ? Boolean(a) : wantSection("injection") || Boolean(a);
  const showThinking = claude && (collapseEmpty ? Boolean(t) : wantSection("thinking") || Boolean(t));
  const showStrictness = claude && strictChecks.length > 0;
  const showClaudeDeep = claude && Boolean(v.claude_deep);
  const showDeepSeekOfficial =
    Boolean(dso) ||
    (!collapseEmpty && deepseek && (!sectionSet || sectionSet.has("deepseek_official")) && loading);
  const showKimiKVV =
    Boolean(kvv) ||
    (!collapseEmpty && kimi && (!sectionSet || sectionSet.has("kimi_kvv")) && loading);
  const showGPTOfficial =
    Boolean(gpo) ||
    (!collapseEmpty && gpt && (!sectionSet || sectionSet.has("gpt_official")) && loading);
  const hasInflationProbe = Boolean(probes?.some((p) => p.id === "token_inflation"));
  const showTokenInflation =
    Boolean(inflation) ||
    (!collapseEmpty && hasInflationProbe && loading) ||
    (!collapseEmpty && Boolean(sectionSet?.has("token_inflation")) && loading);
  const hasTokenizerProbe = Boolean(probes?.some((p) => p.id === "tokenizer"));
  const showTokenizer =
    Boolean(tok) ||
    (!collapseEmpty && hasTokenizerProbe && loading) ||
    (!collapseEmpty && Boolean(sectionSet?.has("tokenizer")) && loading);
  const hasIdentityProbe = Boolean(probes?.some((p) => p.id === "identity_signals"));
  const showIdentitySignals =
    Boolean(idSig) ||
    (!collapseEmpty && hasIdentityProbe && loading) ||
    (!collapseEmpty && Boolean(sectionSet?.has("identity_signals")) && loading);
  const showStealthSession = Boolean(stealth);
  const showIntegrity = !v.total && Boolean(integrity) && !sectionSet;
  const showIdentityGroup =
    showFingerprint ||
    showInjection ||
    showIntegrity ||
    showThinking ||
    showStrictness ||
    showClaudeDeep ||
    showDeepSeekOfficial ||
    showKimiKVV ||
    showGPTOfficial ||
    showTokenizer ||
    showIdentitySignals ||
    showStealthSession ||
    showTokenInflation;
  const showIQ = collapseEmpty ? Boolean(q) : wantSection("iq") || Boolean(q);
  const showVision = Boolean(vision) || (!collapseEmpty && wantSection("vision") && loading);
  const hasPelicanProbe = Boolean(probes?.some((p) => p.id === "pelican"));
  const showPelican =
    Boolean(v.pelican) ||
    (!collapseEmpty && hasPelicanProbe && loading) ||
    (!collapseEmpty && Boolean(sectionSet?.has("pelican")) && loading);
  const showTools = collapseEmpty ? Boolean(v.tools) : wantSection("tools") || Boolean(v.tools);
  const showWeb = collapseEmpty ? Boolean(v.web) : wantSection("web") || Boolean(v.web);
  const showKnowledge = collapseEmpty ? Boolean(knowledge) : wantSection("knowledge") || Boolean(knowledge);
  const showAbilityGroup = showIQ || showVision || showPelican || showTools || showWeb || showKnowledge;
  const showCacheCard = collapseEmpty ? Boolean(cache) : showCache || Boolean(cache);
  function toggleAllDetails() {
    const next = !allExpanded;
    setAllExpanded(next);
    const root = resultsRef.current;
    if (!root) return;
    root.querySelectorAll<HTMLDetailsElement>("details.fold").forEach((el) => {
      el.open = next;
    });
  }
  return (
    <div
      ref={resultsRef}
      className={"results " + (loading ? "results-loading" : "results-settled")}
    >
      {(!collapseEmpty || Boolean(scored.total)) && (
        <ScoreHero
          verdict={scored}
          fp={fpState}
          claude={claude}
          loading={loading}
          progress={progress}
          probes={probes}
          timing={timing}
          reportId={reportId}
          model={model}
          createdAt={createdAt}
          cert={cert}
          siteAlias={siteAlias}
          onOpenCertModal={onOpenCertModal}
          compactQuickActions={compactQuickActions}
        />
      )}
      {!loading && (showIdentityGroup || showAbilityGroup) && (
        <div className="results-disclosure-bar">
          <button
            type="button"
            className="btn-secondary results-disclosure-btn"
            aria-expanded={allExpanded}
            onClick={toggleAllDetails}
          >
            <Icon name="layers" width="14" height="14" />
            <span>{allExpanded ? tr("折叠全部明细") : tr("展开全部明细")}</span>
          </button>
        </div>
      )}
      {anticheat?.detected && (anticheat.signals?.length ?? 0) > 0 && (
        <section id="card-anticheat" className="result-card anticheat-card" aria-labelledby="anticheat-title">
          <div className="rc-head">
            <div className="rc-title">
              <h3 id="anticheat-title">{tr("反作弊实锤证据")}</h3>
              <span className="ac-badge">{tr("{n} 项命中", { n: anticheat.signals.length })}</span>
            </div>
          </div>
          {anticheat.summary && <p className="muted">{trAntiCheatSummary(anticheat.summary, tr)}</p>}
          <ul className="ac-signals">
            {(anticheat.signals ?? []).map((sig) => {
              const meta = antiCheatCodeMeta(sig.code);
              const displayTitle = resolveAntiCheatTitle(sig, tr, lang);
              return (
                <li key={sig.code} data-ac-code={sig.code}>
                  <div className="ac-signal-head" title={meta ? tr(meta.tip) : undefined}>
                    <span className="ac-section">{tr(ANTICHEAT_SECTION_LABEL[sig.section] || sig.section)}</span>
                    <strong>{displayTitle}</strong>
                    {meta && (
                      <span
                        className="ac-tier is-pill"
                        data-tier={meta.tier}
                        title={tr(meta.tip)}
                      >
                        {meta.tier === "B" ? tr("实锤 Tier-B") : tr("异常")}
                      </span>
                    )}
                    {isUnscoredAntiCheatSignal(sig) && (
                      <span className="ac-unscored is-pill" data-unscored="1">
                        {tr("仅证据·不计分")}
                      </span>
                    )}
                  </div>
                  <p>{translateError(sig.detail, tr)}</p>
                </li>
              );
            })}
          </ul>
        </section>
      )}
      {anticheatWarnings.length > 0 && (
        <section
          id="card-anticheat-warnings"
          className="result-card anticheat-warnings-bar"
          aria-labelledby="anticheat-warnings-title"
          data-warning-only={anticheat?.detected ? "0" : "1"}
        >
          <details className="fold ac-warn-fold">
            <summary className="ac-warn-summary">
              <span className="ac-warn-heading">
                <span className="ac-warn-dot" aria-hidden="true" />
                <strong id="anticheat-warnings-title">{tr("待观察 · 软警示")}</strong>
                <span className="ac-warn-badge is-pill">
                  {tr("{n} 项观察", { n: anticheatWarnings.length })}
                </span>
              </span>
              <span className="ac-warn-sub">
                {tr("仅作异常特征观察，不计分且不构成作假判定")}
              </span>
              <span className="ac-warn-expand">{tr("查看明细")}</span>
            </summary>
            <ul className="ac-warnings-list">
              {anticheatWarnings.map((warn, idx) => {
                const displayTitle = resolveAntiCheatTitle(warn, tr, lang);
                return (
                  <li key={`${warn.code || "warn"}-${idx}`} data-ac-warn-code={warn.code}>
                    <div className="ac-warn-item-head">
                      {warn.section ? (
                        <span className="ac-warn-section">
                          {tr(ANTICHEAT_SECTION_LABEL[warn.section] || warn.section)}
                        </span>
                      ) : null}
                      <strong>{displayTitle}</strong>
                      <span className="ac-warn-pill is-pill">{tr("待观察")}</span>
                    </div>
                    {warn.detail ? <p>{translateError(warn.detail, tr)}</p> : null}
                  </li>
                );
              })}
            </ul>
          </details>
        </section>
      )}
      {showIdentityGroup && (
      <Group id="group-identity" title="身份与渠道">
      {showFingerprint && (
      <section id="card-fingerprint" className={"result-card" + (diluted ? " fingerprint-bad" : "")}>
        <div className="rc-head">
          <CardTitle title="模型指纹归因" label="指纹归因说明" text={trNote(f?.note, tr)} />
          <span className="rc-score">
            <ScoreShare verdict={scored} part="fingerprint" />
          </span>
        </div>
        {!f ? (
          <ResultSkeleton label={loading ? tr("指纹检测中…") : tr("暂无结果")} active={loading} />
        ) : (
          <>
            {f.error ? (
              <ErrorFold text={f.error} />
            ) : (
              <>
                <div className={"fp-claim-band" + (diluted || suspicious ? " has-seal" : "")}>
                  <div className="model-claim">
                    <p>
                      <span>{tr("声称")}</span>
                      <b>{model || tr("未填写")}</b>
                    </p>
                    <p>
                      <span>{tr("实际")}</span>
                      <b className={diluted ? "bad" : suspicious ? "warn" : ""}>
                        {f.top_display || f.top_model || f.family_name || tr("未归因")}
                      </b>
                    </p>
                  </div>
                  {(diluted || suspicious) && (
                    <div className={"fake-seal is-round" + (suspicious ? " suspicious" : "")} aria-hidden="true">
                      <span>{tr(diluted ? "假" : "可疑")}</span>
                    </div>
                  )}
                </div>
                <p className="basis-line">
                  <span className={"basis-chip" + (behavioral ? " behavioral" : "")}>
                    {behavioral ? tr("行为归因") : tr("数字归因")}
                  </span>
                  <span className="muted">
                    {behavioral
                      ? tr("数字库没有该家族，已用行为库 {n} 个候选直接比对。", {
                          n: f.behavioral_total ?? 34,
                        })
                      : tr("按数字基线候选比较。")}
                    {f.low_confidence ? " " + tr("证据不足，不判掺水。") : ""}
                  </span>
                </p>
                <div className="metric-line">
                  <strong className={diluted ? "bad family-title" : suspicious ? "warn family-title" : "family-title"}>
                    {tr(f.family_name || f.family)}
                  </strong>
                  <span>
                    {behavioral
                      ? tr("行为相似度 {n}%", {
                          n: ((f.top_similarity ?? f.top_prob ?? 0) * 100).toFixed(1),
                        })
                      : tr("家族概率 {n}%", {
                          n: (f.family_prob * 100).toFixed(1),
                        })}
                  </span>
                </div>
                {f.results
                  ?.filter((r) => probabilityVisible(r.probability))
                  .slice(0, 3)
                  .map((r) => (
                    <div className="candidate" key={r.model}>
                      <div>
                        <span>{r.display || r.model}</span>
                        <b>{(r.probability * 100).toFixed(1)}%</b>
                      </div>
                      <div className="prob-bar">
                        <div
                          style={{ transform: "scaleX(" + r.probability + ")" }}
                        />
                      </div>
                    </div>
                  ))}
                <p className="muted">
                  {behavioral
                    ? tr("行为探针 3 个 · 相似度按 6 维特征比对")
                    : <>
                        {tr("有效样本 {a} / {b}", {
                          a: f.used_outputs,
                          b: sampleLimit,
                        })}
                        {typeof f.requests === "number"
                          ? tr(" · 请求 {n} / 10", { n: f.requests })
                          : ""}
                      </>}
                </p>
                {!behavioral &&
                  f.confidence_reached === true &&
                  (f.used_outputs ?? 0) < sampleLimit && (
                    <p className="muted">
                      {tr("顶部概率达到 90%，已提前停止采样。")}
                    </p>
                  )}
                {!behavioral &&
                  f.confidence_reached === false &&
                  (f.used_outputs ?? 0) >= sampleLimit && (
                    <p className="muted">
                      {tr("已取满 {n} 个样本，顶部概率未达到 90%。", {
                        n: sampleLimit,
                      })}
                    </p>
                  )}
                {!behavioral && f.behavioral_top3 && (
                  <Details
                    label={tr("行为相似候选（探索性参考）")}
                    value={{
                      candidates: f.behavioral_top3,
                      note: trNote(f.behavior_note, tr),
                    }}
                  />
                )}
              </>
            )}
            {!behavioral && f.evidence?.length ? (
              <Details label={tr("数字挑战原始证据")} value={f.evidence} />
            ) : null}
          </>
        )}
      </section>
      )}
      {showInjection && (
      <section id="card-injection" className="result-card">
        <div className="rc-head">
          <CardTitle
            title="注入大小"
            label="注入估计说明"
            text={
              effInj?.overridden && effInj.visible && effInj.minChars != null && effInj.minTotal != null
                ? claude
                  ? tr("Claude 探针最短请求（{chars} 字符）总输入已达 {total} token（首写 {threshold}），实测注入约 {inj} token。", {
                      chars: effInj.minChars,
                      total: effInj.minTotal,
                      threshold: a?.threshold ?? "—",
                      inj: effInj.inj,
                    })
                  : tr("GPT 探针最短请求（{chars} 字符）总输入已达 {total} token，实测可见注入约 {inj} token。", {
                      chars: effInj.minChars,
                      total: effInj.minTotal,
                      inj: effInj.inj,
                    })
                : effInj?.overridden && !effInj.visible
                  ? tr("两次独立采样估计固定开销。")
                  : trNote(a?.note, tr)
            }
          />
          <span className="rc-score">
            <ScoreShare verdict={scored} part="injection" />
          </span>
        </div>
        {!a ? (
          <ResultSkeleton label={loading ? tr("采样中…") : tr("暂无结果")} active={loading} />
        ) : a.error ? (
          <ErrorFold text={a.error} />
        ) : (
          <>
            <div className="metric-line">
              {isVisibleInjection && effInj && effInj.score != null ? (
                <>
                  <strong>
                    ≈ <AnimatedNumber value={effInj.inj} />
                  </strong>
                  <span>{tr("注入 token")}</span>
                  <b className={"score-chip" + (effInj.score === 0 ? " is-zero" : "")}>{effInj.score + " / 10"}</b>
                </>
              ) : a.mode === "cache_threshold" && a.score != null ? (
                <>
                  <strong>
                    ≈ <AnimatedNumber value={a.inj} />
                  </strong>
                  <span>{tr("隐藏 token")}</span>
                  <b className="score-chip">{a.score + " / 10"}</b>
                </>
              ) : effInj && effInj.score != null && effInj.reliable ? (
                <>
                  <strong>
                    ≈ <AnimatedNumber value={effInj.inj} />
                  </strong>
                  <span>{tr("token / 请求")}</span>
                  <b className={"score-chip" + (effInj.score === 0 ? " is-zero" : "")}>{effInj.score + " / 10"}</b>
                </>
              ) : (
                <>
                  <strong>{tr("样本异常")}</strong>
                  <span>{tr("未计分")}</span>
                </>
              )}
            </div>
            <div className="mini-stats">
              {!isThresholdScan && typeof (effInj?.slope ?? a.slope) === "number" && (
                <span>
                  {tr("斜率")} <b>{(effInj?.slope ?? a.slope).toFixed(3)}</b>
                </span>
              )}
              <span>
                {isThresholdScan ? tr("扫描样本") : tr("复用采样")} <b>{tr("{n} 次", { n: (a.points ?? []).length })}</b>
              </span>
              {(a.points ?? []).length > 2 && a.max_residual != null && (
                <span>
                  {tr("最大残差")} <b>{a.max_residual.toFixed(1)}</b>
                </span>
              )}
            </div>
            {isVisibleInjection && effInj?.minChars != null && effInj.minTotal != null ? (
              <p className="knowledge-note">
                {claude
                  ? tr("最短探针 {chars} 字符 → 总输入 {total} token（首写 {threshold}）", {
                      chars: effInj.minChars,
                      total: effInj.minTotal,
                      threshold: a.threshold ?? "—",
                    })
                  : tr("最短探针 {chars} 字符 → 总输入 {total} token", {
                      chars: effInj.minChars,
                      total: effInj.minTotal,
                    })}
              </p>
            ) : a.mode === "cache_threshold" && a.nominal ? (
              <div className="inject-threshold">
                <div className="inject-bar" title={tr("绿色是能写入的计费前缀，红色是网关额外加、但未计费的隐藏前缀")}>
                  <span
                    className="inject-bar-fill"
                    style={{ width: `${Math.min(100, ((a.threshold ?? 0) / a.nominal) * 100)}%` }}
                  />
                  <span
                    className="inject-bar-gap"
                    style={{ width: `${Math.max(0, 100 - ((a.threshold ?? 0) / a.nominal) * 100)}%` }}
                  />
                </div>
                <div className="inject-bar-labels">
                  <span title={claude ? tr("第一次出现缓存写入的计费 token 数") : tr("第一次触发缓存写入或读取的计费 token 数")}>
                    {claude ? tr("首写") : tr("首触")} <b>{a.threshold ?? "—"}</b>
                  </span>
                  <span title={tr("该模型/缓存类型的理论最低缓存长度")}>{tr("名义门槛")} <b>{a.nominal}</b></span>
                  <span className={a.inj ? "bad" : "good"} title={tr("名义门槛 - 首写阈值；网关额外加的系统前缀")}>{tr("隐藏")} <b>{a.inj}</b></span>
                </div>
              </div>
            ) : null}
            <details className="fold">
              <summary>{isThresholdScan ? tr("扫描明细（调试）") : tr("采样明细与评分标准")}</summary>
              <div className="table-wrap">
                <table>
                  <thead>
                    <tr>
                      <th title={tr("二分探测顺序，按文本长度排序")}>{isThresholdScan ? tr("扫描") : tr("轮次")}</th>
                      <th title={tr("这次探测的 system 文本字符数")}>{tr("文本长度")}</th>
                      <th title={tr("上游回传的未缓存输入 token")}>{tr("输入")}</th>
                      <th
                        title={
                          isThresholdScan && !claude
                            ? tr("这次探测写入或命中的缓存 token；第一次大于 0 即触发阈值")
                            : tr("这次探测写入缓存的 token；第一次大于 0 就是首写阈值")
                        }
                      >
                        {isThresholdScan && !claude ? tr("缓存触发") : tr("写入")}
                      </th>
                      <th title={tr("输入 + 缓存读取 + 缓存写入")}>{tr("合计")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(a.points ?? []).map((p, index) => {
                      const cacheHit = (p.write ?? 0) > 0 ? p.write! : (p.read ?? 0) > 0 ? p.read! : 0;
                      const hitTip =
                        (p.write ?? 0) > 0
                          ? JSON.stringify(p)
                          : (p.read ?? 0) > 0
                            ? `cached_tokens=${p.read}`
                            : JSON.stringify(p);
                      return (
                        <tr key={p.round || `${index}-${p.n}`}>
                          <td title={JSON.stringify(p)}>{p.round || index + 1}</td>
                          <td title={JSON.stringify(p)}>{p.n}</td>
                          <td title={JSON.stringify(p)}>{p.input}</td>
                          <td title={hitTip}>
                            {cacheHit > 0 ? (
                              <b className={p.n === injectionFirstTrigger ? "good" : ""}>{cacheHit}</b>
                            ) : (
                              "—"
                            )}
                          </td>
                          <td title={JSON.stringify(p)}>{p.total}</td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
              {a.round_overhead != null && (
                <p className="muted">{tr("每轮新增包装修正 {n} token", { n: a.round_overhead.toFixed(2) })}</p>
              )}
              <p className="muted">
                {tr("<50：10分 · 50～1000：8分 · 1001～3000：6分 · 3001～6000：4分 · 6001～10000：2分 · >10000：0分")}
              </p>
            </details>
            <Details
              label={
                a.probe
                  ? tr("SSE 与缓存头诊断（不计分）")
                  : tr("缓存头诊断（不增加请求）")
              }
              value={{ ...a.probe, cache_header: a.cache_header }}
            />
          </>
        )}
      </section>
      )}
      {showIntegrity && integrity && (
        <section id="card-integrity" className="result-card integrity-card">
          <div className="rc-head">
            <CardTitle title="接口完整性" label="接口完整性说明" text="只评价协议和证据链，不代表模型智力。未支持或缺字段会降低覆盖率，不会伪判为失败。" />
          </div>
          <div className="metric-line">
            <strong className={integrity.score == null ? "warn" : "good"}>
              {integrity.score == null ? "—" : <AnimatedNumber value={integrity.score} />}
            </strong>
            <span>/ 100</span>
            <b className="score-chip">{tr("覆盖 {n}%", { n: integrity.coverage.toFixed(0) })}</b>
          </div>
          <p className="muted">{tr(integrity.reason || "")}</p>
          <div className="integrity-signals">
            {(integrity.signals ?? []).filter(s => s.applicable).map(signal => (
              <div className="integrity-signal" key={signal.key}>
                <span>{tr(signal.label)}</span>
                <b className={!signal.known ? "warn" : signal.points && signal.points > 0 ? "good" : "bad"}>
                  {!signal.known ? tr("未验证") : signal.points && signal.max_points > 1 ? `${signal.points}/${signal.max_points}` : signal.points ? tr("通过") : tr("未通过")}
                </b>
              </div>
            ))}
          </div>
        </section>
      )}
      {showThinking && (
        <section id="card-thinking" className="result-card">
          <div className="rc-head">
            <h3>{tr("思维链回传")}</h3>
            <span className="rc-score">
              <ScoreShare verdict={scored} part="thinking" />
            </span>
          </div>
          {!t ? (
            <ResultSkeleton label={loading ? tr("等待思维链…") : tr("暂无结果")} active={loading} />
          ) : t.error || t.err ? (
            <ErrorFold text={t.error || t.err || ""} />
          ) : (
            <>
              <div className="metric-line">
                <strong className={((t.score ?? t.summary_score ?? (t.think_len > 0 ? 5 : 0)) === (t.max_score ?? 5)) ? "good" : "warn"}>
                  {t.score ?? t.summary_score ?? (t.think_len > 0 ? 5 : 0)} / {t.max_score ?? 5}
                </strong>
              </div>
              <div className="check-list">
                <span className="check-item">
                  <i>{tr("签名")}</i>
                  <b className={t.signature_present ? "ok" : "no"}>
                    {t.signature_present ? tr("有") : tr("无")}
                    {t.signature_present && t.source ? " · " + tr("复用") + " " + t.source : ""}
                  </b>
                </span>
                {t.signature_present && (
                  <span className="check-item">
                    <i>{tr("签名模型")}</i>
                    <b className={!t.signed_model ? "skip" : t.signed_model_match ? "ok" : "warn"}>
                      {t.signed_model || tr("不透明")}
                    </b>
                  </span>
                )}
                {t.sig_class && (
                  <span className="check-item" title={t.sig_class}>
                    <i>{tr("签名结构")}</i>
                    <b className={t.sig_forged || t.sig_class.startsWith("伪造") || t.sig_class.startsWith("历史") ? "no" : t.sig_class.startsWith("真签") || t.sig_class.startsWith("标准信封") ? "ok" : "warn"}>
                      {tr(sigShort(t.sig_class))}
                      {sigBytes(t.sig_class) ? " · " + sigBytes(t.sig_class) : ""}
                    </b>
                  </span>
                )}
                {typeof t.sig_timestamp === "number" && t.sig_timestamp > 0 && (() => {
                  const stale = thinkingHasStaleSignature(t);
                  const fresh = thinkingHasFreshSignature(t);
                  const agePart = typeof t.sig_age_seconds === "number" ? formatSigAgeParts(t.sig_age_seconds) : null;
                  const iso = new Date(t.sig_timestamp * 1000).toISOString();
                  const signedAt = formatLocaleDate(iso, locale, {
                    year: "numeric",
                    month: "2-digit",
                    day: "2-digit",
                    hour: "2-digit",
                    minute: "2-digit",
                  });
                  const fullAt = formatLocaleDate(iso, locale, {
                    year: "numeric",
                    month: "2-digit",
                    day: "2-digit",
                    hour: "2-digit",
                    minute: "2-digit",
                    second: "2-digit",
                  });
                  return (
                    <span className="check-item" title={`ch.f21=${t.sig_timestamp} · ${fullAt}`}>
                      <i>{tr("签名时间")}</i>
                      <b className={stale ? "no" : fresh ? "ok" : "warn"}>
                        {signedAt}
                        {agePart ? " · " + tr(agePart.key, agePart.vars) : ""}
                      </b>
                    </span>
                  );
                })()}
                <span className="check-item">
                  <i>{tr("原始续轮")}</i>
                  <b className={t.original_replay ? "ok" : "no"}>{t.original_replay ? tr("通过") : tr("失败")}</b>
                </span>
                <span className="check-item">
                  <i>{tr("篡改")}</i>
                  <b className={tamperView(t, tr).cls}>{tamperView(t, tr).text}</b>
                </span>
                {t.max_score === 12 && (
                  <span className="check-item">
                    <i>temperature</i>
                    <b className={t.temperature_rejected ? "ok" : "no"}>{t.temperature_rejected ? "400" : tr("未拦截")}</b>
                  </span>
                )}
                {typeof t.aws_b === "boolean" && (
                  <span className="check-item" title={t.aws_b_detail || ""}>
                    <i>AWS-B</i>
                    <b className={t.aws_b ? "ok" : "skip"}>{t.aws_b ? tr("是") : tr("否")}</b>
                  </span>
                )}
              </div>
              {t.reason ? <p className="muted">{trThinkingReason(t.reason, tr)}</p> : null}
              <Details
                label={tr("签名校验回显")}
                value={{
                  self_report: t.self_report,
                  family_consistent: t.family_consistent,
                  signed_model: t.signed_model,
                  signed_model_match: t.signed_model_match,
                  sig_class: t.sig_class,
                  sig_field_count: t.sig_field_count,
                  sig_infra: t.sig_infra,
                  sig_timestamp: t.sig_timestamp,
                  sig_age_seconds: t.sig_age_seconds,
                  tamper_status: t.tamper_status,
                  tamper_error: t.tamper_error,
                  temperature_error: t.temperature_error,
                }}
              />
              <Details label={tr("查看思维链全文")} value={t.thinking_text} />
              <Details label={tr("探针回答")} value={t.answer} />
            </>
          )}
        </section>
      )}
      {claude && strictChecks.length > 0 && (
        <section id="card-strictness" className="result-card">
          <div className="rc-head">
            <CardTitle
              title="协议校验"
              label="协议校验说明"
              text="向渠道发 17 项官方 Messages 协议校验：非法参数、坏图、缓存断点超 4、temperature 越界、乱码签名与新模型 assistant 预填应被 400 拒绝，同时核查 count_tokens、响应形态与英文报错；上游不可用、限流或超时算不定，不计分。"
            />
            <span className="rc-score">
              <ScoreShare verdict={scored} part="strictness" />
            </span>
          </div>
          <div className="metric-line">
            <strong className={strictPassed === strictAnswered ? "good" : "warn"}>
              {strictPassed} / {strictAnswered}
            </strong>
          </div>
          <div className="check-rows strict-check-rows">
            {strictChecks.map((c) => (
              <span key={c.name} className="check-row" title={c.detail ? translateError(c.detail, tr) : ""}>
                <i>{tr(c.title || c.name)}</i>
                <b className={c.skipped ? "skip" : c.pass ? "ok" : "no"}>
                  {strictStatusLabel(c, tr)}
                </b>
              </span>
            ))}
          </div>
          {strictChecks.some((c) => Boolean(c.detail)) && (
            <Details
              label={tr("查看逐项依据")}
              value={strictChecks
                .filter((c) => Boolean(c.detail))
                .map((c) => `${tr(c.title || c.name)} [${strictStatusLabel(c, tr)}]: ${translateError(c.detail || "", tr)}`)
                .join("\n")}
            />
          )}
        </section>
      )}
      {claude && v.claude_deep && (() => {
        const deepChecks = effectiveClaudeDeepChecks(v);
        return (
        <section id="card-deep" className="result-card">
          <div className="rc-head">
            <h3>{tr("Claude 深度体检")}</h3>
            <span className="rc-score">
              <ScoreShare verdict={scored} part="deep" />
            </span>
          </div>
          <div className="check-list">
            {deepChecks.map((c) => (
              <span key={c.name} className="check-item" title={c.detail ? translateError(c.detail, tr) : ""}>
                <i>{tr(c.title || c.name)}</i>
                <b className={c.skipped ? "skip" : c.pass ? "ok" : c.soft ? "skip" : "no"}>
                  {c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("通道特征") : tr("未通过")}
                </b>
              </span>
            ))}
          </div>
          {v.claude_deep.note ? <p className="muted">{tr(v.claude_deep.note)}</p> : null}
          {deepChecks.some((c) => Boolean(c.detail)) && (
            <Details
              label={tr("查看体检明细")}
              value={deepChecks
                .filter((c) => Boolean(c.detail))
                .map((c) => `${tr(c.title || c.name)} [${c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("通道特征") : tr("未通过")}]: ${translateError(c.detail || "", tr)}`)
                .join("\n")}
            />
          )}
          {v.claude_deep.error ? <ErrorFold text={v.claude_deep.error} /> : null}
        </section>
        );
      })()}
      {showDeepSeekOfficial && (
        <section id="card-deepseek_official" className="result-card">
          <div className="rc-head">
            <CardTitle
              title="DeepSeek 原厂鉴定"
              label="DeepSeek 原厂鉴定说明"
              text={
                dso?.note
                  ? tr(dso.note)
                  : tr("通过 Logprobs 透传、官方缓存计费字段、工具调用 ID 规范、非法参数严格性与 SSE 原生帧，鉴别是否为 DeepSeek 官方原厂 API Key。")
              }
            />
            <span className="rc-score">
              <ScoreShare verdict={scored} part="deepseek_official" />
            </span>
          </div>
          {!dso ? (
            <ResultSkeleton label={loading ? tr("原厂通道鉴定中…") : tr("暂无结果")} active={loading} />
          ) : dso.error && !(dso.checks?.length) ? (
            <ErrorFold text={dso.error} />
          ) : (
            (() => {
              const statusMeta =
                dso.status === "official"
                  ? { label: "原厂官方 API", cls: "good" }
                  : dso.status === "unofficial"
                    ? { label: "非官方渠道", cls: "bad" }
                    : dso.status === "suspicious"
                      ? { label: "疑似非官方", cls: "warn" }
                      : { label: "证据不足", cls: "muted" };
              const fpShort = dso.system_fingerprint
                ? dso.system_fingerprint.length > 14
                  ? dso.system_fingerprint.slice(0, 12) + "…"
                  : dso.system_fingerprint
                : "";
              const tidShort = dso.tool_call_id
                ? dso.tool_call_id.length > 18
                  ? dso.tool_call_id.slice(0, 16) + "…"
                  : dso.tool_call_id
                : "";
              return (
                <>
                  <div className="metric-line">
                    <strong className={statusMeta.cls}>{tr(statusMeta.label)}</strong>
                    {dso.hard_total > 0 && (
                      <>
                        <span>{tr("核心校验")}</span>
                        <b className={"score-chip" + (dso.hard_passed === 0 || dso.softland_detected ? " is-zero" : "")}>
                          {dso.hard_passed} / {dso.hard_total}
                        </b>
                      </>
                    )}
                  </div>
                  {(fpShort || tidShort) && (
                    <div className="mini-stats">
                      {fpShort && (
                        <span title={dso.system_fingerprint}>
                          {tr("系统指纹")} <b>{fpShort}</b>
                        </span>
                      )}
                      {tidShort && (
                        <span title={dso.tool_call_id}>
                          {tr("工具 ID")} <b>{tidShort}</b>
                        </span>
                      )}
                    </div>
                  )}
                  <div className="check-list">
                    {(dso.checks ?? []).map((c) => {
                      const stateCls = c.skipped
                        ? "skip"
                        : c.pass
                          ? "ok"
                          : c.soft
                            ? "skip"
                            : "no";
                      const stateLabel = c.skipped
                        ? tr("跳过")
                        : c.pass
                          ? tr("通过")
                          : c.soft
                            ? tr("参考")
                            : tr("未通过");
                      return (
                        <span key={c.name} className="check-item" title={c.detail ? translateError(c.detail, tr) : ""}>
                          <i>{tr(c.title || c.name)}</i>
                          <b className={stateCls}>{stateLabel}</b>
                        </span>
                      );
                    })}
                  </div>
                  {dso.reason ? <p className="muted">{tr(dso.reason)}</p> : null}
                  {(dso.checks ?? []).some((c) => Boolean(c.detail)) && (
                    <Details
                      label={tr("查看原厂鉴定明细")}
                      value={(dso.checks ?? [])
                        .filter((c) => Boolean(c.detail))
                        .map((c) => {
                          const tag = c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("参考") : tr("未通过");
                          return `${tr(c.title || c.name)} [${tag}]: ${translateError(c.detail || "", tr)}`;
                        })
                        .join("\n")}
                    />
                  )}
                  {dso.error ? <ErrorFold text={dso.error} compact /> : null}
                </>
              );
            })()
          )}
        </section>
      )}
      {showKimiKVV && (
        <section id="card-kimi_kvv" className="result-card">
          <div className="rc-head">
            <CardTitle
              title="Kimi KVV 校验"
              label="Kimi KVV 校验说明"
              text={
                kvv?.note
                  ? tr(kvv.note)
                  : tr("依据官方 MoonshotAI/Kimi-Vendor-Verifier（KVV）独立 API 校验套件，核验参数边界与 1P 不可变参数锁、128 字符工具名、Schema 正则防截断、异常工具请求拒收、tool_choice 约束、严格 json_schema、流式 Prompt Token 基准、思考与 stop 隔离及 K3 动态工具。")
              }
            />
            <span className="rc-score">
              <ScoreShare verdict={scored} part="kimi_kvv" />
            </span>
          </div>
          {!kvv ? (
            <ResultSkeleton label={loading ? tr("Kimi KVV 校验中…") : tr("暂无结果")} active={loading} />
          ) : kvv.error && !(kvv.checks?.length) ? (
            <ErrorFold text={kvv.error} />
          ) : (
            (() => {
              const statusMeta =
                kvv.status === "verified"
                  ? { label: "通过 KVV", cls: "good" }
                  : kvv.status === "failed"
                    ? { label: "未通过 KVV", cls: "bad" }
                    : kvv.status === "suspicious"
                      ? { label: "疑似异常", cls: "warn" }
                      : { label: "证据不足", cls: "muted" };
              const genLabel =
                kvv.model_generation === "k3"
                  ? "K3"
                  : kvv.model_generation === "k2.5+"
                    ? "K2.5+"
                    : kvv.model_generation === "moonshot-v1"
                      ? "Moonshot v1"
                      : kvv.model_generation === "k2"
                        ? "K2"
                        : "";
              const modeLabel =
                kvv.vendor_mode === "official_1p"
                  ? tr("1P 官方")
                  : kvv.vendor_mode === "opensource_3p"
                    ? tr("开源 3P")
                    : "";
              const ptText =
                kvv.prompt_tokens_observed && kvv.prompt_tokens_expected
                  ? `${kvv.prompt_tokens_observed} / ${kvv.prompt_tokens_expected}`
                  : kvv.prompt_tokens_observed
                    ? `${kvv.prompt_tokens_observed}`
                    : "";
              return (
                <>
                  <div className="metric-line">
                    <strong className={statusMeta.cls}>{tr(statusMeta.label)}</strong>
                    {kvv.hard_total > 0 && (
                      <>
                        <span>{tr("核心校验")}</span>
                        <b className={"score-chip" + (kvv.hard_passed === 0 || kvv.softland_detected ? " is-zero" : "")}>
                          {kvv.hard_passed} / {kvv.hard_total}
                        </b>
                      </>
                    )}
                  </div>
                  {(genLabel || modeLabel || ptText) && (
                    <div className="mini-stats">
                      {genLabel && (
                        <span>
                          {tr("型号代数")} <b>{genLabel}</b>
                        </span>
                      )}
                      {modeLabel && (
                        <span>
                          {tr("部署口径")} <b>{modeLabel}</b>
                        </span>
                      )}
                      {ptText && (
                        <span>
                          {tr("分词实测")} <b>{ptText}</b>
                        </span>
                      )}
                    </div>
                  )}
                  <div className="check-list">
                    {(kvv.checks ?? []).map((c) => {
                      const stateCls = c.skipped
                        ? "skip"
                        : c.pass
                          ? "ok"
                          : c.soft
                            ? "skip"
                            : "no";
                      const stateLabel = c.skipped
                        ? tr("跳过")
                        : c.pass
                          ? tr("通过")
                          : c.soft
                            ? tr("参考")
                            : tr("未通过");
                      return (
                        <span key={c.name} className="check-item" title={c.detail ? translateError(c.detail, tr) : ""}>
                          <i>{tr(c.title || c.name)}</i>
                          <b className={stateCls}>{stateLabel}</b>
                        </span>
                      );
                    })}
                  </div>
                  {kvv.reason ? <p className="muted">{translateError(kvv.reason, tr)}</p> : null}
                  {(kvv.checks ?? []).some((c) => Boolean(c.detail)) && (
                    <Details
                      label={tr("查看 KVV 校验明细")}
                      value={(kvv.checks ?? [])
                        .filter((c) => Boolean(c.detail))
                        .map((c) => {
                          const tag = c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("参考") : tr("未通过");
                          return `${tr(c.title || c.name)} [${tag}]: ${translateError(c.detail || "", tr)}`;
                        })
                        .join("\n")}
                    />
                  )}
                  {kvv.error ? <ErrorFold text={kvv.error} compact /> : null}
                </>
              );
            })()
          )}
        </section>
      )}
      {showGPTOfficial && (
        <section id="card-gpt_official" className="result-card">
          <div className="rc-head">
            <CardTitle
              title="GPT 官方协议"
              label="GPT 官方协议说明"
              text={tr("通过 OpenAI /v1/responses 原生流式事件周期、非法结构校验（防 200 软着陆）、reasoning.effort 高低档实效对比、service_tier 回显与加密推理块支持，鉴别原厂通道与静默降档降智。")}
            />
            <span className="rc-score">
              <ScoreShare verdict={scored} part="gpt_official" />
            </span>
          </div>
          {!gpo ? (
            <ResultSkeleton label={loading ? tr("GPT 官方协议核验中…") : tr("暂无结果")} active={loading} />
          ) : gpo.error && !(gpo.checks?.length) ? (
            <ErrorFold text={gpo.error} />
          ) : (
            (() => {
              const statusMeta =
                gpo.status === "official"
                  ? { label: "OpenAI 官方通道", cls: "good" }
                  : gpo.status === "unofficial"
                    ? { label: "非官方渠道", cls: "bad" }
                    : gpo.status === "suspicious"
                      ? { label: "疑似非官方", cls: "warn" }
                      : { label: "证据不足", cls: "muted" };
              const modeLabel =
                gpo.channel_mode === "official_codex"
                  ? tr("Codex OAuth / 官方网关")
                  : gpo.channel_mode === "official_api"
                    ? tr("OpenAI 1P 直连")
                    : "";
              const summaryText = gpo.summary || gpo.reason || "";
              return (
                <>
                  <div className="metric-line">
                    <strong className={statusMeta.cls}>{tr(statusMeta.label)}</strong>
                    {gpo.hard_total > 0 && (
                      <>
                        <span>{tr("核心校验")}</span>
                        <b className={"score-chip" + (gpo.hard_passed === 0 || gpo.softland_detected || gpo.effort_clamped ? " is-zero" : "")}>
                          {gpo.hard_passed} / {gpo.hard_total}
                        </b>
                      </>
                    )}
                  </div>
                  {(modeLabel || gpo.service_tier) && (
                    <div className="mini-stats">
                      {modeLabel && (
                        <span>
                          {tr("通道模式")} <b>{modeLabel}</b>
                        </span>
                      )}
                      {gpo.service_tier && (
                        <span>
                          {tr("服务档位")} <b>{gpo.service_tier}</b>
                        </span>
                      )}
                    </div>
                  )}
                  <div className="check-list">
                    {(gpo.checks ?? []).map((c) => {
                      const stateCls = c.skipped
                        ? "skip"
                        : c.pass
                          ? "ok"
                          : c.soft
                            ? "skip"
                            : "no";
                      const stateLabel = c.skipped
                        ? tr("跳过")
                        : c.pass
                          ? tr("通过")
                          : c.soft
                            ? tr("参考")
                            : tr("未通过");
                      return (
                        <span key={c.name} className="check-item" title={c.detail ? translateError(c.detail, tr) : ""}>
                          <i>{tr(c.title || c.name)}</i>
                          <b className={stateCls}>{stateLabel}</b>
                        </span>
                      );
                    })}
                  </div>
                  {summaryText ? <p className="muted">{translateError(summaryText, tr)}</p> : null}
                  {(gpo.checks ?? []).some((c) => Boolean(c.detail)) && (
                    <Details
                      label={tr("查看 GPT 协议明细")}
                      value={(gpo.checks ?? [])
                        .filter((c) => Boolean(c.detail))
                        .map((c) => {
                          const tag = c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("参考") : tr("未通过");
                          return `${tr(c.title || c.name)} [${tag}]: ${translateError(c.detail || "", tr)}`;
                        })
                        .join("\n")}
                    />
                  )}
                  {gpo.error ? <ErrorFold text={gpo.error} compact /> : null}
                </>
              );
            })()
          )}
        </section>
      )}
      {showTokenizer && (
        <section id="card-tokenizer" className="result-card">
          <div className="rc-head">
            <CardTitle
              title="分词器探测"
              label="分词器差分探测说明"
              text="通过固定前后缀的短请求输入 Token 差分抵消隐藏系统提示词，在 62 类开源分词器与闭源专有分词器之间做贝叶斯开集识别；与模型回复内容无关，暂不计分仅作防伪佐证。"
            />
            <span className="rc-score">
              <span className="basis-chip">{tr("暂不计分")}</span>
            </span>
          </div>
          {!tok ? (
            <ResultSkeleton label={loading ? tr("分词器探测中…") : tr("暂无结果")} active={loading} />
          ) : (
            (() => {
              const statusMap: Record<string, { text: string; cls: string }> = {
                consistent: { text: tr("与声称型号一致"), cls: "good" },
                inconsistent: { text: tr("分词器不匹配"), cls: "bad" },
                uncertain: { text: tr("暂不确定"), cls: "warn" },
                observed: { text: tr("已观测分词器"), cls: "muted" },
                skipped: { text: tr("跳过 / 未采集"), cls: "muted" },
              };
              const st = statusMap[tok.status] ?? { text: tr("暂不确定"), cls: "muted" };
              const isUnlisted =
                tok.kind === "unknown" ||
                (tok.status === "consistent" &&
                  (tok.expected_classes?.length ?? 0) === 0 &&
                  Boolean(tok.expected_vendor));
              const primaryLabel = isUnlisted
                ? tr("未公开专有分词器")
                : lang === "zh" || lang === "zh-Hant"
                  ? tok.top_series_zh || tok.top_series || tok.top_class || "—"
                  : tok.top_series || tok.top_class || "—";
              const expectedSub =
                (tok.expected_classes?.length ?? 0) > 0
                  ? tr("预期：{exp}", { exp: (tok.expected_classes ?? []).join(" / ") })
                  : tok.expected_vendor
                    ? tr("预期：{vendor} 闭源", { vendor: tok.expected_vendor })
                    : tr("无预设映射");
              return (
                <>
                  <div className="metric-line">
                    <strong className={st.cls}>{st.text}</strong>
                    {tok.answered ? (
                      <span>
                        {tr("已测 {n} 题差分（{classes} 类参考库）", {
                          n: tok.answered,
                          classes: tok.bank_classes ?? 62,
                        })}
                      </span>
                    ) : null}
                  </div>
                  {tok.status !== "skipped" && (
                    <div className="inflation-kpis">
                      <div>
                        <span>{tr("最可能分词器")}</span>
                        <strong className={st.cls}>{primaryLabel}</strong>
                        <small className="inflation-kpi-sub">
                          {isUnlisted
                            ? tr("未收录概率 {pct}%", {
                                pct: ((tok.unknown_prob ?? tok.confidence ?? 0) * 100).toFixed(1),
                              })
                            : tr("{cls} · 置信度 {pct}%", {
                                cls: tok.top_class || "—",
                                pct: ((tok.confidence ?? 0) * 100).toFixed(1),
                              })}
                        </small>
                      </div>
                      <div>
                        <span>{tr("探针精确对齐")}</span>
                        <strong className="muted">
                          {tok.matched ?? 0} / {tok.compared ?? tok.answered ?? 0}
                        </strong>
                        <small className="inflation-kpi-sub">{expectedSub}</small>
                      </div>
                      <div>
                        <span>{tr("固定输入开销")}</span>
                        <strong className="muted">
                          {tok.overhead != null ? tr("{n} token", { n: fmtInt(tok.overhead) }) : "—"}
                        </strong>
                        <small className="inflation-kpi-sub">
                          {tok.baseline_drift ? tr("基线存在漂移") : tr("基线稳定")}
                        </small>
                      </div>
                    </div>
                  )}
                  {tok.reason ? <p className="muted">{translateError(tok.reason, tr)}</p> : null}
                  {(tok.top_classes?.length ?? 0) > 0 && (
                    <Details
                      label={tr("查看分词器候选分布")}
                      value={(tok.top_classes ?? [])
                        .map(
                          (c, idx) =>
                            `#${idx + 1} ${c.id} (${c.series || c.lab_name || c.lab || ""}): exact=${(c.exact * 100).toFixed(1)}%, related=${(c.related * 100).toFixed(1)}%, matched=${c.matched}/${c.compared}`,
                        )
                        .join("\n")}
                    />
                  )}
                  {tok.error ? <ErrorFold text={tok.error} compact /> : null}
                </>
              );
            })()
          )}
        </section>
      )}
      {showIdentitySignals && (
        <section
          id="card-identity_signals"
          className={"result-card" + (idSig?.status === "split" ? " identity-split-card" : "")}
        >
          <div className="rc-head">
            <CardTitle
              title="API 物理身份"
              label="API 物理身份信号说明"
              text="基于上游参数校验报错、输出上限、思考签名明文头与推理消耗画像采集物理身份信号，不受中转隐藏系统提示词影响；暂不计分仅作防伪佐证。"
            />
            <span className="rc-score">
              {idSig?.status === "split" && (
                <span className="id-split-pill is-pill" data-identity-status="split">
                  {tr("模型分裂")}
                </span>
              )}
              <span className="basis-chip">{tr("暂不计分")}</span>
            </span>
          </div>
          {!idSig ? (
            <ResultSkeleton label={loading ? tr("API 物理身份探测中…") : tr("暂无结果")} active={loading} />
          ) : (
            (() => {
              const statusMap: Record<string, { text: string; cls: string }> = {
                consistent: { text: tr("物理信号一致"), cls: "good" },
                named_other: { text: tr("上游暴露异构型号"), cls: "bad" },
                contradiction: { text: tr("物理特征矛盾"), cls: "bad" },
                split: { text: tr("同单模型分裂"), cls: "bad" },
                sanitized: { text: tr("参数被中转剥离"), cls: "warn" },
                swallowed: { text: tr("推理档位被静默吞掉"), cls: "warn" },
                no_info: { text: tr("暂无有效物理信号"), cls: "muted" },
                skipped: { text: tr("暂无有效物理信号"), cls: "muted" },
              };
              const st = statusMap[idSig.status] ?? { text: tr("暂无有效物理信号"), cls: "muted" };
              const checks = idSig.checks ?? [];
              const splitModels = (idSig.split_models ?? []).filter(Boolean);
              return (
                <>
                  <div className="metric-line">
                    <strong className={st.cls}>{st.text}</strong>
                    {idSig.family ? <span>{idSig.family.toUpperCase()}</span> : null}
                  </div>
                  {splitModels.length > 0 && (
                    <div className="id-split-row" data-split-models="1">
                      <span className="id-split-label">{tr("分裂暴露型号")}</span>
                      <code className="id-split-list">{splitModels.join(" / ")}</code>
                    </div>
                  )}
                  {(idSig.named_model || idSig.output_cap || idSig.short_tokens != null || (idSig.sig_models?.length ?? 0) > 0) && (
                    <div className="meta-row">
                      {idSig.named_model ? (
                        <span>
                          {tr("上游暴露型号")} <code>{idSig.named_model}</code>
                        </span>
                      ) : null}
                      {idSig.output_cap ? (
                        <span>
                          {tr("输出上限")} <code>{fmtInt(idSig.output_cap)}</code>
                        </span>
                      ) : null}
                      {idSig.short_tokens != null ? (
                        <span>
                          {tr("短句输入")} <code>{idSig.short_tokens} tok</code>
                        </span>
                      ) : null}
                      {(idSig.sig_models?.length ?? 0) > 0 ? (
                        <span>
                          {tr("签名明文头")} <code>{(idSig.sig_models ?? []).join(", ")}</code>
                        </span>
                      ) : null}
                    </div>
                  )}
                  {checks.length > 0 && (
                    <div className="checks-grid">
                      {checks.map((c) => {
                        const stateCls = c.skipped
                          ? "skip"
                          : c.pass
                            ? "ok"
                            : c.soft
                              ? "skip"
                              : "no";
                        const stateLabel = c.skipped
                          ? tr("跳过")
                          : c.pass
                            ? tr("通过")
                            : c.soft
                              ? tr("参考")
                              : tr("未通过");
                        return (
                          <span key={c.name} className="check-item" title={c.detail ? translateError(c.detail, tr) : ""}>
                            <i>{tr(c.title || c.name)}</i>
                            <b className={stateCls}>{stateLabel}</b>
                          </span>
                        );
                      })}
                    </div>
                  )}
                  {idSig.reason ? <p className="muted">{translateError(idSig.reason, tr)}</p> : null}
                  {checks.some((c) => Boolean(c.detail)) && (
                    <Details
                      label={tr("查看物理身份信号明细")}
                      value={checks
                        .filter((c) => Boolean(c.detail))
                        .map((c) => {
                          const tag = c.skipped ? tr("跳过") : c.pass ? tr("通过") : c.soft ? tr("参考") : tr("未通过");
                          return `${tr(c.title || c.name)} [${tag}]: ${translateError(c.detail || "", tr)}`;
                        })
                        .join("\n")}
                    />
                  )}
                </>
              );
            })()
          )}
        </section>
      )}
      {showStealthSession && stealth && (
        <section
          id="card-stealth_session"
          className={
            "result-card stealth-card" +
            (stealth.status === "split_confirmed"
              ? " is-split"
              : stealth.status === "pool_hop"
                ? " is-warn"
                : "")
          }
          data-stealth-status={stealth.status}
        >
          <div className="rc-head">
            <CardTitle
              title="同会话粘性检测"
              label="同会话粘性检测说明"
              text="在单条连续多轮会话内先建立粘性上下文，再无缝切换高敏探测轮次，核验计费输入是否异常负增长、原生思考签名是否中途断签，以识别按探针定向切池分流；暂不计分仅作防伪证据。"
            />
            <span className="rc-score">
              <span className="basis-chip">{tr("暂不计分")}</span>
            </span>
          </div>
          {(() => {
            const st = trStealthStatus(stealth.status, tr);
            const turns = stealth.turns ?? [];
            const hasSignals =
              stealth.sticky_established !== undefined ||
              stealth.negative_token_jump !== undefined ||
              stealth.sticky_sig_flip !== undefined;
            return (
              <>
                <div className="metric-line stealth-metric-line">
                  <strong className={st.cls}>{st.text}</strong>
                  <span className={"stealth-status-pill is-pill is-" + st.cls}>{st.badge}</span>
                  {stealth.protocol ? <span className="stealth-proto">{stealth.protocol}</span> : null}
                </div>
                {hasSignals && (
                  <div className="checks-grid stealth-metrics">
                    {stealth.sticky_established !== undefined && (
                      <span className="check-item">
                        <i>{tr("粘性建立")}</i>
                        <b className={stealth.sticky_established ? "ok" : "skip"}>
                          {stealth.sticky_established ? tr("已建立") : tr("未建立")}
                        </b>
                      </span>
                    )}
                    {stealth.negative_token_jump !== undefined && (
                      <span className="check-item">
                        <i>{tr("负增长检测")}</i>
                        <b
                          className={
                            stealth.negative_token_jump
                              ? stealth.status === "split_confirmed"
                                ? "no"
                                : "warn"
                              : "ok"
                          }
                        >
                          {stealth.negative_token_jump ? tr("检出负增长") : tr("无异常")}
                        </b>
                      </span>
                    )}
                    {stealth.sticky_sig_flip !== undefined && (
                      <span className="check-item">
                        <i>{tr("断签检测")}</i>
                        <b className={stealth.sticky_sig_flip ? "no" : "ok"}>
                          {stealth.sticky_sig_flip ? tr("检出断签") : tr("无异常")}
                        </b>
                      </span>
                    )}
                  </div>
                )}
                {stealth.pool_named_model ? (
                  <div className="meta-row stealth-pool-row">
                    <span>
                      {tr("底层池暴露型号")} <code>{stealth.pool_named_model}</code>
                    </span>
                  </div>
                ) : null}
                {stealth.reason ? <p className="muted">{translateError(stealth.reason, tr)}</p> : null}
                {stealth.note ? <p className="muted">{translateError(stealth.note, tr)}</p> : null}
                {turns.length > 0 && (
                  <details className="fold stealth-turns-fold">
                    <summary>{tr("查看各轮会话明细（{n} 轮）", { n: turns.length })}</summary>
                    <p className="stealth-scroll-hint">{tr("左右滑动查看完整表格")}</p>
                    <div className="table-wrap stealth-table-wrap">
                      <table className="cache-table stealth-table">
                        <thead>
                          <tr>
                            <th>{tr("轮次 / 角色")}</th>
                            <th>{tr("估算输入")}</th>
                            <th>{tr("计费输入")}</th>
                            <th>{tr("缓存读 / 写")}</th>
                            <th>{tr("输出")}</th>
                            <th>{tr("签名")}</th>
                            <th>{tr("耗时")}</th>
                          </tr>
                        </thead>
                        <tbody>
                          {turns.map((row, idx) => (
                            <tr key={`${row.turn}-${row.role}-${idx}`}>
                              <td>
                                <span
                                  className="inflation-range-tag"
                                  title={
                                    [row.resp_model, row.msg_id_prefix, row.status ? `HTTP ${row.status}` : ""]
                                      .filter(Boolean)
                                      .join(" · ") || undefined
                                  }
                                >
                                  <i>T{row.turn}</i>
                                  {trStealthRole(row.role, tr)}
                                </span>
                                {row.resp_model ? (
                                  <small className="stealth-turn-sub">{row.resp_model}</small>
                                ) : null}
                              </td>
                              {row.err ? (
                                <td colSpan={6} className="inflation-row-err">
                                  <span
                                    className={
                                      row.role === "t3b_cap_probe" && (row.status === 400 || row.status === 422)
                                        ? "muted"
                                        : "bad"
                                    }
                                  >
                                    {row.status ? `HTTP ${row.status}` : tr("请求失败")}
                                  </span>
                                  <span>{translateError(row.err, tr)}</span>
                                </td>
                              ) : (
                                <>
                                  <td>{fmtInt(row.est_in)}</td>
                                  <td title={`input_tokens=${row.input_tokens}`}>
                                    {fmtInt(row.billed_in)}
                                  </td>
                                  <td>
                                    {fmtInt(row.cache_read)} / {fmtInt(row.cache_write)}
                                  </td>
                                  <td>{fmtInt(row.output_tokens)}</td>
                                  <td>
                                    {row.has_sig === true ? (
                                      <span className="inflation-pct is-pill is-good">
                                        {row.sig_len
                                          ? tr("有 ({n} B)", { n: fmtInt(row.sig_len) })
                                          : tr("有")}
                                      </span>
                                    ) : row.has_sig === false ? (
                                      <span className="inflation-pct is-pill is-muted">{tr("无")}</span>
                                    ) : (
                                      "—"
                                    )}
                                  </td>
                                  <td>{fmtInt(row.ms)} ms</td>
                                </>
                              )}
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </details>
                )}
              </>
            );
          })()}
        </section>
      )}
      {showTokenInflation && (
        <section id="card-token_inflation" className="result-card inflation-card">
          <div className="rc-head">
            <CardTitle
              title="Token 膨胀检测"
              label="Token 膨胀估算说明"
              text={
                inflation?.method === "multiturn_conservation_v2"
                  ? "通过连续多轮守恒检验 Token 计量：T1 极简锚点（Hi）分离固定系统开销；T2→T3 纯回声（OK）由上游自身分词器直测输出守恒；T4 族别标定语料检测输入倍率膨胀（含切号复核）。未拆分隐藏思考自动免误报，暂不计分。"
                  : "按 DeepSeek 官方换算（英文字符 ≈ 0.3 token、中文字符 ≈ 0.6 token）估算连续 3 轮多轮对话（10–100 / 100–1000 / 1000–10000 区间）的输入输出 token，与上游实际返回的 usage 对比。不同分词器存在约 ±15% 正常误差，本板块暂不计分。"
              }
            />
            <span className="rc-score">
              <span className="basis-chip">{tr("暂不计分")}</span>
            </span>
          </div>
          {!inflation ? (
            <ResultSkeleton label={loading ? tr("Token 膨胀检测中…") : tr("暂无结果")} active={loading} />
          ) : inflation.error && !(inflation.rounds?.length) ? (
            <ErrorFold text={inflation.error} />
          ) : inflation.method === "multiturn_conservation_v2" ? (
            (() => {
              const st = trInflationStatus(inflation.status, tr);
              const rounds = inflation.rounds ?? [];
              const payloadPct = inflation.payload_input_inflation_pct ?? inflation.delta_input_inflation_pct ?? inflation.input_inflation_pct;
              const echoPct = inflation.echo_output_inflation_pct ?? inflation.output_inflation_pct;
              const echoThink = inflation.echo_thinking_tokens ?? 0;
              const echoUnattr = inflation.echo_status === "unattributed_reasoning";
              const echoHop = inflation.echo_status === "pool_hop";
              const payloadHop = inflation.payload_status === "pool_hop";
              return (
                <>
                  <div className="metric-line">
                    <strong className={st.cls}>{st.text}</strong>
                    <span>{tr("多轮守恒校验（{n} 轮）", { n: rounds.length })}</span>
                  </div>
                  {rounds.length > 0 && (
                    <div className="inflation-kpis">
                      <div>
                        <span>{tr("输入倍率（标定增量）")}</span>
                        {payloadHop ? (
                          <>
                            <strong className="muted">{tr("号池切号")}</strong>
                            <small className="inflation-kpi-sub">{tr("多轮路由至不同账号，已免误报")}</small>
                          </>
                        ) : (
                          <>
                            <strong className={inflationTone(payloadPct)}>{fmtSignedPct(payloadPct)}</strong>
                            <small className="inflation-kpi-sub">
                              {inflation.payload_reported_delta != null && inflation.payload_expected_input != null
                                ? tr("实增 {rep} / 标定 {est}", {
                                    rep: fmtInt(inflation.payload_reported_delta),
                                    est: fmtInt(inflation.payload_expected_input),
                                  })
                                : tr("实报 {rep} / 估算 {est}", {
                                    rep: fmtInt(inflation.total_reported_input),
                                    est: fmtInt(inflation.total_estimated_input),
                                  })}
                            </small>
                          </>
                        )}
                      </div>
                      <div>
                        <span>{tr("输出守恒（回声实测）")}</span>
                        {echoUnattr ? (
                          <>
                            <strong className="muted">{tr("含未拆分思考")}</strong>
                            <small className="inflation-kpi-sub">
                              {tr("上游报 {raw} / 回声正文约 {vis}", {
                                raw: fmtInt(inflation.echo_reported_output ?? inflation.total_reported_output),
                                vis: fmtInt(inflation.echo_visible_tokens ?? inflation.total_estimated_output),
                              })}
                            </small>
                          </>
                        ) : echoHop ? (
                          <>
                            <strong className="muted">{tr("号池切号")}</strong>
                            <small className="inflation-kpi-sub">{tr("跨号切换，无法比对")}</small>
                          </>
                        ) : (
                          <>
                            <strong className={echoInflationTone(echoPct)}>{fmtSignedPct(echoPct)}</strong>
                            <small className="inflation-kpi-sub">
                              {echoThink > 0
                                ? tr("有效 {eff} / 回声 {vis}（已扣思考 {think}）", {
                                    eff: fmtInt(inflation.echo_effective_output ?? inflation.total_reported_output),
                                    vis: fmtInt(inflation.echo_visible_tokens ?? inflation.total_estimated_output),
                                    think: fmtInt(echoThink),
                                  })
                                : tr("有效 {eff} / 回声 {vis}", {
                                    eff: fmtInt(inflation.echo_effective_output ?? inflation.total_reported_output),
                                    vis: fmtInt(inflation.echo_visible_tokens ?? inflation.total_estimated_output),
                                  })}
                            </small>
                          </>
                        )}
                      </div>
                      <div>
                        <span>{tr("固定开销（Hi 锚点）")}</span>
                        <strong className="muted">
                          {inflation.fixed_overhead != null ? tr("{n} token", { n: fmtInt(inflation.fixed_overhead) }) : "—"}
                        </strong>
                        <small className="inflation-kpi-sub">{tr("系统提示与框架，不计入倍率")}</small>
                      </div>
                    </div>
                  )}
                  {inflation.reason ? <p className="muted">{trInflationReason(inflation, tr)}</p> : null}
                  {inflation.error ? <ErrorFold text={inflation.error} compact /> : null}
                  {rounds.length > 0 && (
                    <>
                      <p className="inflation-scroll-hint">{tr("左右滑动查看完整表格")}</p>
                      <div className="table-wrap inflation-table-wrap">
                        <table className="cache-table inflation-table">
                          <thead>
                            <tr>
                              <th title={tr("连续多轮守恒探针的轮次与角色")}>{tr("轮次 / 角色")}</th>
                              <th title={tr("上游返回的累计输入 token（含缓存读写）")}>{tr("累计输入")}</th>
                              <th title={tr("相对上一轮的输入增量 ΔI")}>{tr("输入增量 ΔI")}</th>
                              <th title={tr("上游返回的输出 token")}>{tr("上游输出")}</th>
                              <th title={tr("上游拆分的思考 / 推理 token")}>{tr("思考 Token")}</th>
                              <th title={tr("本轮守恒或标定倍率偏差")}>{tr("守恒偏差")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {rounds.map((row) => {
                              const role = row.role || row.range;
                              let badgeText = "—";
                              let badgeTone: "good" | "warn" | "bad" | "muted" = "muted";
                              if (row.pool_hop) {
                                badgeText = tr("切号");
                                badgeTone = "muted";
                              } else if (role === "anchor") {
                                badgeText = tr("固定开销");
                                badgeTone = "muted";
                              } else if (role === "generate") {
                                if (row.reasoning_unattributed) {
                                  badgeText = tr("含未拆分思考");
                                  badgeTone = "muted";
                                } else {
                                  badgeText = fmtSignedPct(row.output_inflation_pct);
                                  badgeTone = echoInflationTone(row.output_inflation_pct);
                                }
                              } else if (role === "echo") {
                                if (echoUnattr || row.reasoning_unattributed) {
                                  badgeText = tr("含未拆分思考");
                                  badgeTone = "muted";
                                } else {
                                  badgeText = fmtSignedPct(echoPct);
                                  badgeTone = echoInflationTone(echoPct);
                                }
                              } else if (role === "payload" || role === "confirm") {
                                badgeText = fmtSignedPct(row.delta_input_inflation_pct);
                                badgeTone = inflationTone(row.delta_input_inflation_pct);
                              }
                              return (
                                <tr key={row.index}>
                                  <td>
                                    <span className="inflation-range-tag">
                                      <i>#{row.index}</i>
                                      {trInflationRole(row, tr)}
                                    </span>
                                  </td>
                                  {row.error ? (
                                    <td colSpan={5} className="inflation-row-err">
                                      <span className="bad">{tr("请求失败")}</span>
                                      <span>{translateError(row.error, tr)}</span>
                                    </td>
                                  ) : (
                                    <>
                                      <td
                                        title={
                                          row.cache_read || row.cache_write
                                            ? `cache_read=${row.cache_read ?? 0}, cache_write=${row.cache_write ?? 0}`
                                            : undefined
                                        }
                                      >
                                        {row.input_reported ? fmtInt(row.reported_input) : "—"}
                                      </td>
                                      <td>
                                        {row.index > 1 && row.delta_reported_input != null
                                          ? (row.delta_reported_input >= 0 ? "+" : "") + fmtInt(row.delta_reported_input)
                                          : "—"}
                                      </td>
                                      <td>{row.output_reported ? fmtInt(row.reported_output) : "—"}</td>
                                      <td>
                                        {row.thinking_tokens && row.thinking_tokens > 0
                                          ? fmtInt(row.thinking_tokens)
                                          : row.reasoning_unattributed
                                            ? tr("未拆分")
                                            : row.thinking_tokens_reported
                                              ? "0"
                                              : "—"}
                                      </td>
                                      <td>
                                        <span className={"inflation-pct is-pill is-" + badgeTone}>{badgeText}</span>
                                      </td>
                                    </>
                                  )}
                                </tr>
                              );
                            })}
                          </tbody>
                        </table>
                      </div>
                      {echoUnattr && (
                        <p className="muted">
                          {tr("该接口未拆分隐藏思考 token，回声差额已自动归因于思考消耗以免误报。")}
                        </p>
                      )}
                      {inflation.pool_hop_detected && (
                        <p className="muted">
                          {tr("检测到跨轮路由切号（上游号池前缀不一致），已通过相邻轮增量与复核机制隔离以免误报。")}
                        </p>
                      )}
                    </>
                  )}
                  <p className="muted inflation-formula">
                    {tr("校验口径：T1 分离固定开销，T2→T3 回声直测输出守恒，T4 按 {family} 标定语料检测输入倍率（暂不计分）。", {
                      family: inflation.tokenizer_family || "BPE",
                    })}
                  </p>
                  <Details label={tr("查看轮次原始计量")} value={inflation} />
                </>
              );
            })()
          ) : (
            (() => {
              const st = trInflationStatus(inflation.status, tr);
              const rounds = inflation.rounds ?? [];
              const hasHidden = rounds.some((row) => row.hidden_reasoning);
              return (
                <>
                  <div className="metric-line">
                    <strong className={st.cls}>{st.text}</strong>
                    <span>{tr("连续 3 轮多轮对话")}</span>
                  </div>
                  {rounds.length > 0 && (
                    <div className="inflation-kpis">
                      <div>
                        <span>{tr("总输入膨胀")}</span>
                        <strong className={inflationTone(inflation.input_inflation_pct)}>
                          {fmtSignedPct(inflation.input_inflation_pct)}
                        </strong>
                        <small className="inflation-kpi-sub">
                          {tr("实报 {rep} / 估算 {est}", {
                            rep: fmtInt(inflation.total_reported_input),
                            est: fmtInt(inflation.total_estimated_input),
                          })}
                        </small>
                      </div>
                      <div>
                        <span>{tr("总输出膨胀")}</span>
                        <strong className={inflationTone(inflation.output_inflation_pct)}>
                          {fmtSignedPct(inflation.output_inflation_pct)}
                        </strong>
                        <small className="inflation-kpi-sub">
                          {tr("实报 {rep} / 估算 {est}", {
                            rep: fmtInt(inflation.total_reported_output),
                            est: fmtInt(inflation.total_estimated_output),
                          })}
                        </small>
                      </div>
                      {inflation.delta_input_inflation_pct != null && (
                        <div>
                          <span>{tr("增量输入膨胀")}</span>
                          <strong className={inflationTone(inflation.delta_input_inflation_pct)}>
                            {fmtSignedPct(inflation.delta_input_inflation_pct)}
                          </strong>
                          <small className="inflation-kpi-sub">{tr("剔除固定系统提示偏移")}</small>
                        </div>
                      )}
                    </div>
                  )}
                  {inflation.reason ? <p className="muted">{trInflationReason(inflation, tr)}</p> : null}
                  {inflation.error ? <ErrorFold text={inflation.error} compact /> : null}
                  {rounds.length > 0 && (
                    <>
                      <p className="inflation-scroll-hint">{tr("左右滑动查看完整表格")}</p>
                      <div className="table-wrap inflation-table-wrap">
                        <table className="cache-table inflation-table">
                          <thead>
                            <tr>
                              <th title={tr("连续 3 轮多轮对话，每轮在对应 token 区间内随机采样")}>{tr("Token 区间")}</th>
                              <th title={tr("按 DeepSeek 换算规则估算的累计发送 token")}>{tr("输入估算")}</th>
                              <th title={tr("上游返回的输入 token（含缓存读写）")}>{tr("上游输入")}</th>
                              <th title={tr("(上游输入 - 输入估算) ÷ 输入估算")}>{tr("输入膨胀")}</th>
                              <th title={tr("按 DeepSeek 换算规则估算的回复文本 token")}>{tr("输出估算")}</th>
                              <th title={tr("上游返回的输出 token")}>{tr("上游输出")}</th>
                              <th title={tr("(上游输出 - 输出估算) ÷ 输出估算")}>{tr("输出膨胀")}</th>
                            </tr>
                          </thead>
                          <tbody>
                            {rounds.map((row) => (
                              <tr key={row.index}>
                                <td>
                                  <span className="inflation-range-tag">
                                    <i>#{row.index}</i>
                                    {row.range}
                                  </span>
                                </td>
                                <td>{fmtInt(row.estimated_input)}</td>
                                {row.error ? (
                                  <td colSpan={5} className="inflation-row-err">
                                    <span className="bad">{tr("请求失败")}</span>
                                    <span>{translateError(row.error, tr)}</span>
                                  </td>
                                ) : (
                                  <>
                                    <td
                                      title={
                                        row.cache_read || row.cache_write
                                          ? `cache_read=${row.cache_read ?? 0}, cache_write=${row.cache_write ?? 0}`
                                          : undefined
                                      }
                                    >
                                      {row.input_reported ? fmtInt(row.reported_input) : "—"}
                                    </td>
                                    <td>
                                      <span
                                        className={
                                          "inflation-pct is-pill is-" + inflationTone(row.input_inflation_pct)
                                        }
                                        title={
                                          row.delta_input_inflation_pct != null
                                            ? `Δ ${fmtSignedPct(row.delta_input_inflation_pct)}`
                                            : undefined
                                        }
                                      >
                                        {fmtSignedPct(row.input_inflation_pct)}
                                      </span>
                                    </td>
                                    <td>{fmtInt(row.estimated_output)}</td>
                                    <td
                                      title={
                                        row.hidden_reasoning && row.thinking_tokens
                                          ? `thinking_tokens=${row.thinking_tokens}`
                                          : undefined
                                      }
                                    >
                                      {row.output_reported ? fmtInt(row.reported_output) : "—"}
                                    </td>
                                    <td>
                                      <span
                                        className={
                                          "inflation-pct is-pill is-" + inflationTone(row.output_inflation_pct)
                                        }
                                      >
                                        {fmtSignedPct(row.output_inflation_pct)}
                                      </span>
                                    </td>
                                  </>
                                )}
                              </tr>
                            ))}
                          </tbody>
                        </table>
                      </div>
                      {hasHidden && (
                        <p className="muted">
                          {tr("部分轮次上游计入了未展示的隐藏思考 token，已在状态判定中剔除以免误报。")}
                        </p>
                      )}
                    </>
                  )}
                  <p className="muted inflation-formula">
                    {tr("估算口径：英文字符 ≈ 0.3 token、中文字符 ≈ 0.6 token（参考")}
                    {" "}
                    <a
                      href="https://api-docs.deepseek.com/zh-cn/quick_start/token_usage/"
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      {tr("DeepSeek 官方换算")}
                    </a>
                    {tr("，不同分词器约有 ±15% 误差）。")}
                  </p>
                  <Details label={tr("查看轮次原始计量")} value={inflation} />
                </>
              );
            })()
          )}
        </section>
      )}
      </Group>
      )}
      {showAbilityGroup && (
      <Group id="group-ability" title="能力表现">
      {showIQ && (
      <section id="card-iq" className={"result-card" + (v.conversation ? " conversation-wide" : "")}>
        <div className="rc-head">
          <CardTitle title="推理表现" label="评分说明" text={trNote(q?.note, tr)} />
          <span className="rc-score">
            {scored.total?.mode === "channel" &&
            !scored.total.parts?.some((item) => item.key === "iq" && item.applicable) ? (
              <span className="basis-chip">{tr("能力实测")}</span>
            ) : (
              <ScoreShare verdict={scored} part="iq" />
            )}
          </span>
        </div>
        {!q || (loading && (q.per_question ?? []).length === 0) ? (
          <ResultSkeleton label={loading ? tr("推理测试中…") : tr("暂无结果")} active={loading} />
        ) : (
          (() => {
            const iqItems = Array.isArray(q.per_question) ? q.per_question : [];
            const iqProbes = (probes || []).filter((p) => /^Q\d+$/i.test(p.id));
            const doneIds = new Set(iqItems.map((x) => x.id));
            const pendingProbes = loading
              ? iqProbes.filter(
                  (p) => !doneIds.has(p.id) && (p.status === "running" || p.status === "queued"),
                )
              : [];
            const iqTotal = q.total_questions || iqProbes.length || iqItems.length;
            const iqDone = q.done_count ?? iqItems.length;
            const iqInProgress = loading && !q.complete && iqTotal > iqDone;
            return (
              <>
                <div className="metric-line">
                  <strong>
                    {q.score == null ? "—" : <AnimatedNumber value={q.score} />}
                  </strong>
                  <span>/ 100</span>
                  <b className={"score-chip" + (iqInProgress ? " is-live" : "")}>
                    {q.complete
                      ? tr("本次测评")
                      : iqInProgress
                        ? tr("已完成 {done} / {total} 题", { done: iqDone, total: iqTotal })
                        : tr("尚未完成")}
                  </b>
                </div>
                {v.conversation && <ConversationPanel data={v.conversation} />}
                <div className="question-list">
                  {iqItems.map((x, index) => {
                    const qCode = /^Q\d+$/i.test(x.id) ? x.id.toUpperCase() : `Q${index + 1}`;
                    return (
                      <details key={x.id} className="question">
                        <summary>
                          <span>
                            {qCode} · {tr(x.title)}
                          </span>
                          <b
                            className={
                              x.skipped
                                ? "warn"
                                : x.error
                                  ? "bad"
                                  : x.earned === x.max
                                    ? "good"
                                    : "warn"
                            }
                          >
                            {x.skipped
                              ? tr("不适用")
                              : x.error
                                ? tr("请求失败")
                                : x.earned + " / " + x.max + (x.half ? tr("（半分）") : "")}
                          </b>
                        </summary>
                        {x.skipped && <p>{x.error ? tr(x.error) : null}</p>}
                        {x.error && !x.skipped && <ErrorFold text={x.error} />}
                        <h4>{tr("题目")}</h4>
                        <pre>{x.prompt}</pre>
                        {x.image && <img className="question-image" src={x.image} alt="" />}
                        <h4>{tr("标准结论")}</h4>
                        <pre>{x.expected}</pre>
                        <h4>{tr("模型回答")}</h4>
                        <pre>{x.answer || tr("正文为空，使用已返回思考文本判分")}</pre>
                        {claude && (
                          <Details
                            label={tr("思维链全文与签名")}
                            value={{
                              thinking: x.thinking_text,
                              signature: x.signature,
                            }}
                          />
                        )}
                        <Details
                          label={tr("用量与耗时")}
                          value={{
                            [tr("输入")]: x.metrics.InputTokens,
                            [tr("输出")]: x.metrics.OutputTokens,
                            [tr("思考程度")]: x.metrics.EffortFallback
                              ? tr("high 被上游拒绝，回退不指定")
                              : x.metrics.Effort || tr("不指定"),
                            [tr("缓存读")]: x.metrics.CacheRead,
                            [tr("缓存写")]: x.metrics.CacheCreation5m + x.metrics.CacheCreation1h,
                            [tr("耗时")]: x.ms,
                          }}
                        />
                        {(() => {
                          const visibleTags = (x.tags ?? []).filter((tag) => !isInternalTag(tag));
                          if (visibleTags.length === 0) return null;
                          return (
                            <div className="question-tags">
                              {visibleTags.map((tag) => (
                                <span className="question-tag is-pill" key={tag}>
                                  {trTag(tag, tr)}
                                </span>
                              ))}
                            </div>
                          );
                        })()}
                      </details>
                    );
                  })}
                  {pendingProbes.length > 0
                    ? pendingProbes.map((p) => (
                        <div key={p.id} className="question-pending-row" aria-busy="true">
                          <span>
                            {p.id.toUpperCase()} · {tr(p.name)}
                          </span>
                          <b className={p.status === "running" ? "is-running" : "is-queued"}>
                            <i className="q-live-dot is-round" aria-hidden="true" />
                            {p.status === "running" ? tr("检测中") : tr("等待中")}
                          </b>
                        </div>
                      ))
                    : iqInProgress && (
                        <div className="question-pending-row is-summary" aria-busy="true">
                          <span>
                            <i className="q-live-dot is-round" aria-hidden="true" />
                            {tr("其余 {n} 题测试中…", { n: iqTotal - iqDone })}
                          </span>
                        </div>
                      )}
                </div>
              </>
            );
          })()
        )}
      </section>
      )}
      {showVision && (() => {
        const isVisionV2 = Boolean(
          vision &&
            (vision.chart_version === "v2-20bar-sum" ||
              vision.question?.tags?.includes("版式:v2-20bar-sum")),
        );
        const isChannelMode = scored.total?.mode === "channel";
        const visionTags = (vision?.question?.tags ?? []).filter((tag) => !isInternalTag(tag));
        return (
        <section id="card-vision" className="result-card vision-card">
          <div className="rc-head">
            <CardTitle
              title="识图能力"
              label="评分说明"
              text={trNote(vision?.note, tr)}
            />
            <span className="rc-score">
              <ScoreShare verdict={scored} part="vision" />
            </span>
          </div>
          {!vision ? (
            <ResultSkeleton label={loading ? tr("识图测试中…") : tr("暂无结果")} active={loading} />
          ) : (
            <>
              <div className="metric-line">
                <strong className={vision.recognized ? "good" : "bad"}>
                  {vision.recognized ? tr("识图成功") : tr("识图失败")}
                </strong>
                <span>{isVisionV2 || isChannelMode ? tr("识图连通") : tr("识图")}</span>
                <b className={"score-chip" + (vision.recognized_score === 0 ? " is-zero" : "")}>
                  {vision.recognized_score} / {vision.recognized_max}
                </b>
              </div>
              <div className="metric-line">
                <strong
                  className={
                    vision.correct ? "good" : vision.answer_score > 0 ? "warn" : "bad"
                  }
                >
                  {vision.correct
                    ? tr("答对")
                    : vision.answer_score > 0
                      ? tr("部分正确")
                      : tr("答错")}
                </strong>
                <span>{isVisionV2 || isChannelMode ? tr("识图精读") : tr("答对")}</span>
                <b className={"score-chip" + (vision.answer_score === 0 ? " is-zero" : "")}>
                  {vision.answer_score} / {vision.answer_max}
                </b>
              </div>
              {vision.error && <p className="muted">{tr(vision.error)}</p>}
              {vision.question && (
                <details className="question" open>
                  <summary>
                    <span>{isVisionV2 ? tr("20 根 K 线收盘价之和") : tr("K线读数")}</span>
                    <b
                      className={
                        vision.correct
                          ? "good"
                          : vision.answer_score > 0
                            ? "warn"
                            : "bad"
                      }
                    >
                      {vision.earned ?? 0} / {vision.question_max ?? vision.question.max}
                    </b>
                  </summary>
                  {vision.question.image && (
                    <img className="question-image" src={vision.question.image} alt="" />
                  )}
                  <h4>{tr("标准结论")}</h4>
                  <pre>{vision.question.expected}</pre>
                  <h4>{tr("模型回答")}</h4>
                  <pre>{vision.question.answer || tr("正文为空，使用已返回思考文本判分")}</pre>
                  {visionTags.length > 0 && (
                    <div className="question-tags">
                      {visionTags.map((tag) => (
                        <span className="question-tag is-pill" key={tag}>
                          {trTag(tag, tr)}
                        </span>
                      ))}
                    </div>
                  )}
                </details>
              )}
            </>
          )}
        </section>
        );
      })()}
      {showPelican && (
        <PelicanDeck
          reportId={reportId}
          model={model}
          pelican={v.pelican}
          loading={loading}
        />
      )}
      {(
        [
          ...(showTools ? [[tr("工具调用检测"), v.tools, "tools"] as const] : []),
          ...(showWeb ? [[tr("联网检测"), v.web, "web"] as const] : []),
        ]
      ).map(([title, result, partKey]) => (
        <section id={`card-${partKey}`} className="result-card" key={partKey}>
          <div className="rc-head">
            <h3>{title}</h3>
            <span className="rc-score">
              {result?.protocol === "deepseek_search" && (
                <span className="basis-chip behavioral">DeepSeek Search API</span>
              )}
              <ScoreShare
                verdict={scored}
                part={partKey}
              />
            </span>
          </div>
          {!result ? (
            <ResultSkeleton label={loading ? tr("检测中…") : tr("暂无结果")} active={loading} />
          ) : result.error ? (
            <ErrorFold text={result.error} />
          ) : (
            <>
              <div className="metric-line">
                <strong className={result.pass === true ? "good" : "warn"}>
                  {result.pass === true
                    ? tr("通过")
                    : result.pass === false
                      ? tr("未通过")
                      : tr("未经验证")}
                </strong>
              </div>
              <p className="muted">{trCapabilityReason(result.reason || "", tr)}</p>
              {result.evidence != null && (
                <Details label={tr("检测证据")} value={result.evidence} />
              )}
            </>
          )}
        </section>
      ))}
      {showKnowledge && (
      <section id="card-knowledge" className="result-card knowledge-card">
        <div className="rc-head">
          <h3>{tr("知识截止日期")}</h3>
        </div>
        {!knowledge ? (
          <ResultSkeleton label={loading ? tr("知识截止探针中…") : tr("暂无结果")} active={loading} />
        ) : knowledge.error ? (
          <ErrorFold text={knowledge.error} />
        ) : (
          <>
            <div className="metric-line">
              <strong className={knowledge.correct ? "good" : knowledge.status === "refused" ? "muted" : "warn"}>
                {knowledgeLabel(knowledge, tr)}
              </strong>
              <span>{tr("客观事件")}</span>
            </div>
            <p className="muted">{trKnowledgeReason(knowledge.reason || "", tr)}</p>
            {knowledge.web_suspect && <p className="knowledge-note">{trKnowledgeSuspect(knowledge.web_suspect, tr)}</p>}
            {knowledge.baseline_note && <p className="knowledge-note">{trKnowledgeBaseline(knowledge.baseline_note, tr)}</p>}
            {knowledge.gap_note && <p className="knowledge-note">{trKnowledgeGap(knowledge.gap_note, tr)}</p>}
            {!!knowledge.rows?.length && (
              <ul className="knowledge-ladder">
                {(knowledge.rows ?? []).map((row) => (
                  <li key={row.id}>
                    <b className={knowledgeMark(row, tr).cls}>{knowledgeMark(row, tr).text}</b>
                    <span>{row.happened_at || row.quarter}</span>
                    <span>{trKnowledgeEvent(row.event, tr)}</span>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </section>
      )}
      </Group>
      )}
      {(showCacheCard || (claude && v.force_cache)) && (
        <Group id="group-cache" title="缓存">
      {showCacheCard && <section id="card-cache" className="result-card cache-card">
        <div className="rc-head">
          <h3>{tr("缓存读写验证")}</h3>
          <span className="rc-score">
            <ScoreShare verdict={scored} part="cache" />
          </span>
        </div>
        {!v.cache ? (
          <ResultSkeleton label={loading ? tr("缓存验证中…") : tr("暂无结果")} active={loading} />
        ) : v.cache.error ? (
          <ErrorFold text={v.cache.error} />
        ) : (
          <>
            <div className="metric-line">
              <strong className={v.cache.pass ? "good" : "warn"}>
                {v.cache.pass === true
                  ? tr("通过")
                  : v.cache.pass === false
                    ? tr("未对齐")
                    : tr("无法验证")}
              </strong>
            </div>
            {v.cache.reason ? <p className="muted">{trConvReason(v.cache.reason, tr)}</p> : null}
            {v.cache.samples ? (
              <>
                <div className="cache-rates">
                  <div>
                    <span>{tr("末轮缓存率")}</span>
                    <strong>{cacheKnown ? cacheRate(v.cache.third_read_ratio) : "—"}</strong>
                  </div>
                  <div>
                    <span>{tr("末轮读取")}</span>
                    <strong>{cacheToken(thirdCache?.read, thirdCache?.read_reported)}</strong>
                  </div>
                  <div>
                    <span>{tr("末轮总输入")}</span>
                    <strong>{cacheToken(thirdTotal, thirdCache?.read_reported)}</strong>
                  </div>
                  <div>
                    <span>{readOnlyCache ? tr("上一轮读取") : tr("上一轮读 ＋ 写")}</span>
                    <strong>{cacheToken(previousCacheTotal)}</strong>
                  </div>
                </div>
                <p className="muted">
                  {cacheKnown && readOnlyCache
                    ? `${cacheToken(thirdCache?.read, thirdCache?.read_reported)} ÷ ${cacheToken(thirdTotal, thirdCache?.read_reported)}`
                    : cacheKnown && previousCacheTotal != null
                    ? `${cacheToken(thirdCache?.read, thirdCache?.read_reported)} ÷ ${cacheToken(previousCacheTotal)} × 100%`
                    : "—"}
                  <Hint
                    label="末轮缓存率说明"
                    text={
                      readOnlyCache
                        ? "上游没有缓存写入时，末轮缓存率 = 末轮读取 ÷ 末轮总输入。上一轮读取作为读取链参考，缺写不当成 0。"
                        : "上一条缓存读 + 写 = 下一条缓存读，就是 100%。末轮缓存率 = 末轮读取 ÷ 上一轮读加写。缺字段或请求失败时不计算。"
                    }
                  />
                </p>
                {v.cache.third_read_ratio != null && v.cache.third_read_ratio > 100 && (
                  <p className="muted">{tr("末轮读取超过上一轮读加写，保留原始比例。")}</p>
                )}
                <div className={"table-wrap" + (conversationCache ? " cache-table-hidden" : "")}>
                  <table className="cache-table">
                    <thead>
                      <tr>
                        <th title={tr("请求序号")}>{tr("请求")}</th>
                        <th title={tr("缓存读取 token")}>{tr("读")}</th>
                        <th title={tr("缓存写入 token")}>{tr("写")}</th>
                        <th title={tr("未命中缓存的输入 token")}>{tr("输入")}</th>
                        <th title={tr("输出 token")}>{tr("输出")}</th>
                        <th title={tr("读 ÷ 总输入")}>{tr("命中率")}</th>
                        <th title={tr("接上 / 未接续 / 整段重写")}>{tr("状态")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(v.cache.samples ?? []).map((row) => (
                        <tr key={row.index}>
                          <td>#{row.index}</td>
                          <td>{cacheToken(row.read, row.read_reported)}</td>
                          <td>{cacheToken(row.write, row.write_reported)}</td>
                          <td>{cacheToken(row.input, row.input_reported)}</td>
                          <td>{cacheToken(row.output, row.output_reported)}</td>
                          <td>{cacheRate(row.hit_rate)}</td>
                          <td className={cacheTransitions.find((x) => x.to === row.index)?.pass === false ? "bad" : ""}>
                            {cacheTransitions.find((x) => x.to === row.index)?.pass === false
                              ? row.read === 0
                                ? tr("整段重写")
                                : tr("未接续")
                              : row.index > 1 && !row.error && row.read === 0 && row.write > 64
                                ? tr("整段重写")
                                : ""}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </>
            ) : (
              <div className="cache-equation">
                <span>
                  {tr("前次读")} <b>{v.cache.first?.read ?? "—"}</b>
                </span>
                <span>
                  {tr("＋ 写")} <b>{v.cache.first?.write ?? "—"}</b>
                </span>
                <span>
                  {tr("→ 后次读")} <b>{v.cache.second?.read ?? "—"}</b>
                </span>
              </div>
            )}
            {!conversationCache && (
              <Details
                label={v.cache.samples ? tr("多轮缓存明细与衔接") : tr("旧报告缓存明细")}
                value={v.cache}
              />
            )}
            {conversationCache && (
              <p className="muted cache-conv-link">{tr("明细见「推理表现」。")}</p>
            )}
          </>
        )}
      </section>}
      {claude && v.force_cache && (
        <section id="card-forcecache" className="result-card">
          <div className="rc-head">
            <h3>{tr("强制缓存检测")}</h3>
            <span className="rc-score">
              <ScoreShare verdict={scored} part="forcecache" />
            </span>
          </div>
          {typeof v.force_cache.forced === "boolean" && (
            <div className="check-list">
              <span className="check-item">
                <i>{tr("无参数写缓存")}</i>
                <b className={v.force_cache.forced ? "no" : "ok"}>{v.force_cache.forced ? tr("会（强制）") : tr("不会")}</b>
              </span>
              {typeof v.force_cache.tier_5m === "boolean" && (
                <span className="check-item">
                  <i>{tr("5 分钟档")}</i>
                  <b className={v.force_cache.tier_5m ? "ok" : "no"}>{v.force_cache.tier_5m ? tr("生效") : tr("未生效")}</b>
                </span>
              )}
              {typeof v.force_cache.tier_1h === "boolean" && (
                <span className="check-item">
                  <i>{tr("1 小时档")}</i>
                  <b className={v.force_cache.tier_1h ? "ok" : "no"}>{v.force_cache.tier_1h ? tr("生效") : tr("未生效")}</b>
                </span>
              )}
            </div>
          )}
          {v.force_cache.conclusion ? <p className="muted">{trForceCacheConclusion(v.force_cache.conclusion, tr)}</p> : null}
          {Array.isArray(v.force_cache.steps) && v.force_cache.steps.length > 0 && (
            <div className="check-rows force-cache-rows">
              {v.force_cache.steps.map((s, index) => (
                <span key={s.key + "-" + index} className="check-row">
                  <i>{tr(s.label) + " · " + (index % 2 === 0 ? tr("首写") : tr("重放"))}</i>
                  <b>
                    input {s.input} · 5m {s.write_5m} · 1h {s.write_1h} · read {s.read}
                  </b>
                </span>
              ))}
            </div>
          )}
          {v.force_cache.note ? <p className="muted">{tr(v.force_cache.note)}</p> : null}
          {v.force_cache.error ? <ErrorFold text={v.force_cache.error} /> : null}
        </section>
      )}
        </Group>
      )}
    </div>
  );
}