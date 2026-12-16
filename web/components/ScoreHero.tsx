"use client";
import { useEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";
import AnimatedNumber from "@/components/AnimatedNumber";
import ElapsedTime, { DetectionTiming } from "@/components/ElapsedTime";
import Hint from "@/components/Hint";
import Icon from "@/components/Icon";
import RescoreNotice from "@/components/RescoreNotice";
import ResultSkeleton from "@/components/ResultSkeleton";
import { CertMeta, DetectVerdict, Probe } from "@/lib/api";
import { buildBattleReportMarkdown, downloadCertificatePNG } from "@/lib/certificate-export";
import { translateError } from "@/lib/error-i18n";
import { channelChips, channelChipTip, deepseekChannelChips, detectVisionHiddenCheat, detectVisionOCRInjection, FingerprintState, gptChannelChips, hasDecisiveAntiCheat, isUnscoredAntiCheatSignal, kimiChannelChips, reportVerdict } from "@/lib/report-view";
import { formatLocaleNumber, useI18n } from "@/lib/i18n";
import { formatTokenTotal } from "@/lib/token-usage";

const HEADLINE = {
  ok: "未发现掺水迹象",
  caution: "存在 {n} 处疑点",
  fake: "疑似掺水",
  unknown: "证据不足",
} as const;
const LEDE = {
  ok: "本次范围内指纹、注入和工具都没有异常。这不是型号证明。",
  caution: "总分只是加权平均，下面这些发现值得你再看一眼。",
  fake: "指纹在 99.9% 以上置信度下指向另一个模型，总分已扣掉指纹分。",
  unknown: "多项请求失败，分数只反映拿到的部分，建议重新检测后再看结论。",
} as const;
const SHOWN = 4;

function clipText(text: string, n: number): string {
  return text.length > n ? text.slice(0, n) + "…" : text;
}

function translateFindingVars(
  vars: Record<string, string | number> | undefined,
  tr: (source: string, vars?: Record<string, string | number>) => string,
): Record<string, string | number> | undefined {
  if (!vars) return vars;
  const out: Record<string, string | number> = {};
  for (const [key, value] of Object.entries(vars)) {
    if (typeof value === "string" && key !== "model" && key !== "models") {
      out[key] = key === "detail" ? clipText(translateError(value, tr), 88) : tr(value);
    } else {
      out[key] = value;
    }
  }
  return out;
}

// Verdict first, number second, evidence third: the score is a weighted
// average, so the headline says how far to trust it and the rows show where
// the points went.
export default function ScoreHero({
  verdict,
  fp,
  claude,
  loading,
  progress,
  probes,
  timing,
  reportId,
  model,
  createdAt,
  cert,
  siteAlias,
  onOpenCertModal,
  compactQuickActions = false,
}: {
  verdict: DetectVerdict;
  fp: FingerprintState;
  claude: boolean;
  loading: boolean;
  progress?: { done: number; total: number };
  probes?: Probe[];
  timing?: DetectionTiming;
  reportId?: string;
  model?: string;
  createdAt?: string;
  cert?: CertMeta | null;
  siteAlias?: string;
  onOpenCertModal?: () => void;
  compactQuickActions?: boolean;
}) {
  const { t: tr, lang, locale } = useI18n();
  const [certBusy, setCertBusy] = useState(false);
  const [copiedMd, setCopiedMd] = useState(false);
  const [showAllFindings, setShowAllFindings] = useState(false);
  const mdTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const highlightTimersRef = useRef<Map<HTMLElement, ReturnType<typeof setTimeout>>>(new Map());
  useEffect(() => {
    const timers = highlightTimersRef.current;
    return () => {
      if (mdTimerRef.current) clearTimeout(mdTimerRef.current);
      timers.forEach((timer) => clearTimeout(timer));
      timers.clear();
    };
  }, []);
  const total = verdict.total;
  const usage = verdict.usage;
  const result = reportVerdict(verdict, fp, model);
  if (!total || !result) {
    if (!loading) return null;
    // Keep the slot (no layout jump when the verdict lands) and show how far
    // the audit is, so progress is visible without scrolling to the timeline.
    const pendingRatio =
      progress && progress.total > 0
        ? Math.min(1, Math.max(0, progress.done / progress.total))
        : 0;
    const pendingR = 14;
    const pendingC = 2 * Math.PI * pendingR;
    const runningProbes = (probes || []).filter((p) => p.status === "running").slice(0, 3);
    const failedCount = (probes || []).filter((p) => p.status === "error").length;
    return (
      <section className="result-card score-hero is-pending" aria-busy="true">
        <h2 className="sh-kicker">{tr("检测结论")}</h2>
        {progress && progress.total > 0 ? (
          <>
            <div className="sh-pending-head">
              <svg className="sh-pending-ring" viewBox="0 0 36 36" aria-hidden="true">
                <circle
                  className="sh-pending-track"
                  cx="18"
                  cy="18"
                  r={pendingR}
                  fill="none"
                  strokeWidth="3"
                />
                <circle
                  className="sh-pending-fill"
                  cx="18"
                  cy="18"
                  r={pendingR}
                  fill="none"
                  strokeWidth="3"
                  strokeLinecap="round"
                  strokeDasharray={pendingC}
                  strokeDashoffset={pendingC * (1 - pendingRatio)}
                  transform="rotate(-90 18 18)"
                />
              </svg>
              <p className="sh-headline">
                {tr("正在收集证据")}
                <span className="sh-count">
                  {progress.done} / {progress.total}
                </span>
              </p>
            </div>
            <div
              className="progress-track is-pill"
              role="progressbar"
              aria-label={tr("已完成探针")}
              aria-valuemin={0}
              aria-valuemax={progress.total}
              aria-valuenow={progress.done}
            >
              <div style={{ transform: "scaleX(" + Math.min(1, progress.done / progress.total) + ")" }} />
            </div>
            {(timing || runningProbes.length > 0 || failedCount > 0) && (
              <div className="sh-pending-live">
                {timing && (
                  <span className="sh-pending-elapsed">
                    <ElapsedTime timing={timing} active={loading} />
                  </span>
                )}
                {runningProbes.length > 0 && (
                  <span className="sh-pending-running">
                    {tr("正在跑：{items}", {
                      items: runningProbes.map((p) => tr(p.name)).join(" · "),
                    })}
                  </span>
                )}
                {failedCount > 0 && (
                  <span className="sh-pending-err">
                    {tr("{n} 项失败", { n: failedCount })}
                  </span>
                )}
              </div>
            )}
            <p className="sh-lede">{tr("检测完成后在这里给出结论")}</p>
          </>
        ) : (
          <ResultSkeleton label={tr("检测完成后在这里给出结论")} />
        )}
      </section>
    );
  }
  const real = result.findings.filter((item) => item.tone !== "note").length;
  const shown = showAllFindings ? result.findings : result.findings.slice(0, SHOWN);
  const more = result.findings.length - shown.length;
  const parts = (total.parts ?? []).filter((item) => item.applicable);
  const isChannelMode = total.mode === "channel";
  const sectionSet = verdict.sections && verdict.sections.length > 0 ? new Set(verdict.sections) : null;
  const scopedAbilityOnly = Boolean(
    total.mode === "ability" ||
    (sectionSet &&
      !sectionSet.has("fingerprint") &&
      !sectionSet.has("injection") &&
      !sectionSet.has("tools") &&
      !sectionSet.has("thinking")),
  );
  const lowAlertFinding = result.findings.some((item) => item.text === "能力实测异常偏低：推理 {n}/100");
  const capability = (() => {
    if (!isChannelMode) return null;
    const defaultNote =
      "推理表现与 K 线精读反映模型原生能力，不计入渠道真实度总分；仅当缺少数字指纹核验且推理低于 40 分时触发异常预警。";
    const iqFallback =
      verdict.iq && !verdict.iq.error && typeof verdict.iq.score === "number"
        ? verdict.iq.score
        : undefined;
    const visionFallbackScore =
      verdict.vision &&
      !verdict.vision.error &&
      !verdict.vision.skipped &&
      typeof verdict.vision.score === "number"
        ? verdict.vision.score
        : undefined;
    const visionFallbackRead =
      verdict.vision &&
      !verdict.vision.error &&
      !verdict.vision.skipped &&
      typeof verdict.vision.answer_score === "number"
        ? verdict.vision.answer_score
        : undefined;
    const visionFallbackMax = verdict.vision?.answer_max || 50;

    if (verdict.capability) {
      const c = verdict.capability;
      return {
        score: c.score,
        max: c.max || 100,
        iqScore: typeof c.iq_score === "number" ? c.iq_score : iqFallback,
        visionRead: typeof c.vision_read === "number" ? c.vision_read : visionFallbackRead,
        visionReadMax: c.vision_read_max || visionFallbackMax,
        lowAlert: Boolean(c.low_alert) || lowAlertFinding,
        note: c.note || defaultNote,
      };
    }
    if (!verdict.iq && !verdict.vision) return null;
    if (iqFallback === undefined && visionFallbackScore === undefined) return null;
    const score =
      iqFallback !== undefined && visionFallbackScore !== undefined
        ? Math.round((iqFallback * 24 + visionFallbackScore * 15) / 39)
        : iqFallback !== undefined
          ? Math.round(iqFallback)
          : Math.round(visionFallbackScore!);
    return {
      score,
      max: 100,
      iqScore: iqFallback,
      visionRead: visionFallbackRead,
      visionReadMax: visionFallbackMax,
      lowAlert: lowAlertFinding,
      note: defaultNote,
    };
  })();
  const showClaudeChannel =
    claude && (!sectionSet || sectionSet.has("thinking") || Boolean(verdict.thinking || verdict.claude_deep || verdict.force_cache));
  const chips = showClaudeChannel ? channelChips(verdict) : [];
  const dsChips = verdict.deepseek_official ? deepseekChannelChips(verdict) : [];
  const kimiChips = verdict.kimi_kvv ? kimiChannelChips(verdict) : [];
  const gptChips = verdict.gpt_official ? gptChannelChips(verdict) : [];
  const cheated = Boolean(
    hasDecisiveAntiCheat(verdict.anticheat) ||
      verdict.thinking?.sig_forged ||
      verdict.thinking?.replay_confessed ||
      detectVisionOCRInjection(verdict.vision) ||
      detectVisionHiddenCheat(verdict.vision),
  );
  const acSignals = verdict.anticheat?.signals ?? [];
  const pelicanEvidenceOnly =
    acSignals.length > 0 &&
    acSignals.every((sig) => isUnscoredAntiCheatSignal(sig)) &&
    !verdict.thinking?.sig_forged &&
    !verdict.thinking?.replay_confessed &&
    !detectVisionOCRInjection(verdict.vision) &&
    !detectVisionHiddenCheat(verdict.vision);
  const headlineText = cheated
    ? tr("检测到针对性作假")
    : tr(HEADLINE[result.level], { n: Math.max(1, real) });
  const ledeText = cheated
    ? pelicanEvidenceOnly
      ? tr("作假证据仅来自鹈鹕画图，该板块不计入渠道总分，请结合其他板块复核。")
      : tr("探针原始证据命中回放、伪造签名或查表特征，对应作假板块已按 0 分计入。")
    : result.level === "ok" && scopedAbilityOnly
      ? tr("本次仅检测识图与推理，未发现异常。这不是型号证明。")
      : tr(LEDE[result.level]);
  const decision =
    cheated || result.level === "fake" || total.score < 60
      ? { tone: "bad", text: "高危掺水，建议立即留证维权" }
      : result.level === "caution" || result.level === "unknown"
        ? { tone: "warn", text: "建议慎买或重点复核疑点项" }
        : { tone: "ok", text: "可放心用于生产" };
  const buildQuickCertInput = () => {
    const theme: "light" | "dark" =
      typeof document !== "undefined" && document.documentElement.dataset.mode === "dark" ? "dark" : "light";
    const accent =
      typeof document !== "undefined" ? document.documentElement.dataset.accent || undefined : undefined;
    return {
      reportId: reportId || "",
      model: model || "",
      createdAt,
      verdict,
      fp,
      cert: cert ?? (reportId ? { cert_no: "", sig: "", verify_url: `https://chanshui.dev/history?id=${encodeURIComponent(reportId)}`, issued_at: createdAt, issuer: "chanshui.dev" } : undefined),
      siteAlias: siteAlias?.trim() || undefined,
      theme,
      accent,
      lang,
      tr,
    };
  };
  function jumpToEvidenceCard(partKey: string) {
    if (typeof document === "undefined") return;
    const aliasMap: Record<string, string> = {
      force_cache: "card-forcecache",
      claude_deep: "card-deep",
      hidden: "card-injection",
      anticheat: "card-anticheat",
      "anticheat-warnings": "card-anticheat-warnings",
      identity_signals: "card-identity_signals",
      stealth_session: "card-stealth_session",
      "probe-timeline": "probe-timeline",
    };
    const el =
      document.getElementById(partKey) ||
      document.getElementById(`card-${partKey}`) ||
      (aliasMap[partKey] ? document.getElementById(aliasMap[partKey]) : null);
    if (!el) return;
    const prefersReduced =
      typeof window !== "undefined" &&
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    el.scrollIntoView({ behavior: prefersReduced ? "auto" : "smooth", block: "center" });
    el.classList.remove("is-jump-highlight");
    void el.offsetWidth;
    el.classList.add("is-jump-highlight");
    const prevTimer = highlightTimersRef.current.get(el);
    if (prevTimer) clearTimeout(prevTimer);
    const nextTimer = setTimeout(() => {
      el.classList.remove("is-jump-highlight");
      highlightTimersRef.current.delete(el);
    }, 1250);
    highlightTimersRef.current.set(el, nextTimer);
  }
  async function handleQuickDownloadCert() {
    if (!reportId) return;
    setCertBusy(true);
    try {
      await downloadCertificatePNG(buildQuickCertInput());
    } finally {
      setCertBusy(false);
    }
  }
  async function handleQuickCopyMD() {
    if (!reportId) return;
    const md = buildBattleReportMarkdown(buildQuickCertInput());
    try {
      await navigator.clipboard.writeText(md);
      setCopiedMd(true);
      if (mdTimerRef.current) clearTimeout(mdTimerRef.current);
      mdTimerRef.current = setTimeout(() => setCopiedMd(false), 1800);
    } catch {}
  }
  const scoreMax = total.max || 100;
  const scoreRatio = Math.min(1, Math.max(0, total.score / scoreMax));
  const gaugeR = 58;
  const gaugeC = 2 * Math.PI * gaugeR;
  const gaugeArc = 0.75 * gaugeC;
  return (
    <section className="result-card score-hero" data-level={result.level} aria-labelledby="score-hero-title">
      <div className="sh-top">
        <h2 className="sh-kicker" id="score-hero-title">
          {isChannelMode ? tr("渠道真实度") : tr("检测结论")}
          <Hint
            label={isChannelMode ? tr("渠道真实度说明") : "总分说明"}
            text={
              isChannelMode
                ? total.reason
                  ? tr(total.reason)
                  : tr(
                      "渠道真实度总分 100，仅计指纹、注入、工具、联网、思维链、识图连通及原厂/深度协议校验，不因模型原生推理或密图精度扣分；推理与识图精读单独展示在模型能力实测。",
                    )
                : "总分按各板块权重加权，没有适用的板块不占分，其余按比例补足到 100。指纹只在数字基线 99.9% 以上确认是别的模型时才扣分。知识截止日期与 Token 膨胀检测只展示，不计分。"
            }
          />
        </h2>
      </div>
      <div className="sh-body">
        <div className="sh-gauge" data-gauge-tone={result.tone}>
          <svg className="sh-gauge-svg" viewBox="0 0 144 144" aria-hidden="true">
            <circle
              className="sh-arc-track"
              cx="72"
              cy="72"
              r={gaugeR}
              fill="none"
              strokeWidth="7"
              strokeLinecap="round"
              strokeDasharray={`${gaugeArc} ${gaugeC}`}
              transform="rotate(135 72 72)"
            />
            <path
              className="sh-arc-ticks"
              d="M 37.35 106.65 A 49 49 0 1 1 106.65 106.65"
              fill="none"
              strokeWidth="1.25"
              strokeLinecap="round"
              strokeDasharray="1.5 6.15"
            />
            <circle
              className="sh-arc-fill"
              cx="72"
              cy="72"
              r={gaugeR}
              fill="none"
              strokeWidth="7"
              strokeLinecap="round"
              strokeDasharray={`${gaugeArc} ${gaugeC}`}
              strokeDashoffset={gaugeArc * (1 - scoreRatio)}
              transform="rotate(135 72 72)"
              style={{ opacity: total.score <= 0 ? 0 : 1 }}
            />
          </svg>
          <div className="sh-score">
            <strong className={"sh-number tone-" + result.tone}>
              <AnimatedNumber value={total.score} />
            </strong>
            <span className="sh-max">/ {scoreMax}</span>
          </div>
        </div>
        <div className="sh-summary">
          <p className="sh-headline">{headlineText}</p>
          <p className="sh-lede">{ledeText}</p>
          <RescoreNotice rescore={verdict.rescore} />
          {shown.length > 0 && (
            <ul className="sh-findings">
              {shown.map((item, index) => {
                const target = item.targetCard;
                const label = tr(item.text, translateFindingVars(item.vars, tr));
                if (target) {
                  return (
                    <li
                      key={index}
                      className="sh-finding is-clickable"
                      data-target={target}
                      role="button"
                      tabIndex={0}
                      title={tr("点击跳转至对应证据卡片")}
                      onClick={() => jumpToEvidenceCard(target)}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          jumpToEvidenceCard(target);
                        }
                      }}
                      data-tone={item.tone}
                    >
                      {label}
                      <Icon name="arrow" width="12" height="12" className="sh-finding-jump" />
                    </li>
                  );
                }
                return (
                  <li key={index} data-tone={item.tone}>
                    {label}
                  </li>
                );
              })}
              {more > 0 && (
                <li data-tone="note" className="sh-findings-more-item">
                  <button
                    type="button"
                    className="sh-findings-toggle"
                    aria-expanded="false"
                    onClick={() => setShowAllFindings(true)}
                  >
                    <span>{tr("另有 {n} 项，见下方各卡片", { n: more })}</span>
                    <Icon name="chevron" width="12" height="12" />
                  </button>
                </li>
              )}
              {showAllFindings && result.findings.length > SHOWN && (
                <li data-tone="note" className="sh-findings-more-item">
                  <button
                    type="button"
                    className="sh-findings-toggle is-expanded"
                    aria-expanded="true"
                    onClick={() => setShowAllFindings(false)}
                  >
                    <span>{tr("收起多余疑点")}</span>
                    <Icon name="chevron" width="12" height="12" />
                  </button>
                </li>
              )}
            </ul>
          )}
        </div>
      </div>
      <div className="sh-decision" data-decision={decision.tone}>
        <span className="sh-decision-tag">{tr("买前建议")}</span>
        <strong className="sh-decision-text">{tr(decision.text)}</strong>
      </div>
      {parts.length > 0 && (
        <ul className="sh-parts">
          {parts.map((item, index) => {
            const ratio = item.coefficient > 0 ? Math.min(1, Math.max(0, item.contribution / item.coefficient)) : 0;
            const state = !item.known ? "none" : ratio >= 1 ? "full" : ratio >= 0.5 ? "half" : "low";
            return (
              <li
                className="sh-part"
                key={item.key}
                data-state={state}
                data-part={item.key}
                role="button"
                tabIndex={0}
                title={tr("点击跳转至对应证据卡片")}
                onClick={() => jumpToEvidenceCard(item.key)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" || e.key === " ") {
                    e.preventDefault();
                    jumpToEvidenceCard(item.key);
                  }
                }}
                style={{ "--r": ratio, "--n": index } as CSSProperties}
              ><span>{tr(item.label)}</span><b>{item.known ? item.contribution + "/" + item.coefficient : "—"}</b><i className="is-pill" aria-hidden="true" /></li>
            );
          })}
        </ul>
      )}
      {capability && (
        <div
          className="sh-capability"
          data-alert={capability.lowAlert ? "warn" : "none"}
          aria-label={tr("模型能力实测")}
        >
          <div className="sh-cap-head">
            <span className="sh-cap-title">
              {tr("模型能力实测")}
              <Hint
                label={tr("模型能力实测说明")}
                text={tr(capability.note)}
              />
            </span>
            <span className="sh-cap-badge is-pill">{tr("不计入渠道总分")}</span>
          </div>
          <div className="sh-cap-metrics">
            <div className="sh-cap-primary">
              <strong className="sh-cap-score">
                <AnimatedNumber value={capability.score} />
              </strong>
              <span className="sh-cap-max">/ {capability.max}</span>
            </div>
            {(capability.iqScore !== undefined || capability.visionRead !== undefined) && (
              <div className="sh-cap-items">
                {capability.iqScore !== undefined && (
                  <span className="sh-cap-item">
                    <i>{tr("推理表现")}</i>
                    <b>
                      {capability.iqScore}
                      <small> / 100</small>
                    </b>
                  </span>
                )}
                {capability.visionRead !== undefined && (
                  <span className="sh-cap-item">
                    <i>{tr("识图精读")}</i>
                    <b>
                      {capability.visionRead}
                      <small> / {capability.visionReadMax}</small>
                    </b>
                  </span>
                )}
              </div>
            )}
          </div>
        </div>
      )}
      {usage && usage.total_tokens > 0 && (
        <div className="sh-usage" aria-label={tr("实测 token 消耗")}>
          <span className="sh-usage-label">
            {tr("实测消耗")}
            <Hint
              label={tr("实测消耗说明")}
              text={tr("统计本次检测向上游发出的全部请求（含自动重试）返回的 token 之和；输入已扣除缓存读写，避免重复计算。")}
            />
          </span>
          <strong className="sh-usage-total">
            {formatTokenTotal(usage.total_tokens, lang, locale)}
          </strong>
          <div className="sh-usage-breakdown">
            <span>
              {tr("输入")} <b>{formatLocaleNumber(usage.input_tokens, locale)}</b>
            </span>
            <span>
              {tr("输出")} <b>{formatLocaleNumber(usage.output_tokens, locale)}</b>
            </span>
            {usage.cache_read_tokens ? (
              <span>
                {tr("缓存读取")} <b>{formatLocaleNumber(usage.cache_read_tokens, locale)}</b>
              </span>
            ) : null}
            {usage.cache_write_tokens ? (
              <span>
                {tr("缓存写入")} <b>{formatLocaleNumber(usage.cache_write_tokens, locale)}</b>
              </span>
            ) : null}
            {usage.requests > 0 ? (
              <span className="sh-usage-req">{tr("{n} 次请求", { n: usage.requests })}</span>
            ) : null}
          </div>
        </div>
      )}
      {showClaudeChannel && (
        <div className="sh-channel">
          <span className="sh-channel-label">{tr("Claude 渠道")}</span>
          {chips.map((chip) => {
            const tip = channelChipTip("claude", chip.key);
            return (
              <span
                className="sh-chip is-pill"
                key={chip.key}
                title={tip ? tr(tip) : undefined}
                data-state={chip.state}
              >
                <i>{tr(chip.label)}</i>
                <b>{tr(chip.value)}</b>
              </span>
            );
          })}
          {!verdict.claude_deep && (
            <p className="sh-hint">{tr("勾选「Claude 深度体检」可得到现签、0 注入、ccmax、正文绑定与反劫持结论。")}</p>
          )}
        </div>
      )}
      {dsChips.length > 0 && (
        <div className="sh-channel">
          <span className="sh-channel-label">{tr("DeepSeek 渠道")}</span>
          {dsChips.map((chip) => {
            const tip = channelChipTip("deepseek", chip.key);
            return (
              <span
                className="sh-chip is-pill"
                key={chip.key}
                title={tip ? tr(tip) : undefined}
                data-state={chip.state}
              >
                <i>{tr(chip.label)}</i>
                <b>{tr(chip.value)}</b>
              </span>
            );
          })}
        </div>
      )}
      {kimiChips.length > 0 && (
        <div className="sh-channel">
          <span className="sh-channel-label">{tr("Kimi KVV")}</span>
          {kimiChips.map((chip) => {
            const tip = channelChipTip("kimi", chip.key);
            return (
              <span
                className="sh-chip is-pill"
                key={chip.key}
                title={tip ? tr(tip) : undefined}
                data-state={chip.state}
              >
                <i>{tr(chip.label)}</i>
                <b>{tr(chip.value)}</b>
              </span>
            );
          })}
        </div>
      )}
      {gptChips.length > 0 && (
        <div className="sh-channel">
          <span className="sh-channel-label">{tr("GPT 渠道")}</span>
          {gptChips.map((chip) => {
            const tip = channelChipTip("gpt", chip.key);
            return (
              <span
                className="sh-chip is-pill"
                key={chip.key}
                title={tip ? tr(tip) : undefined}
                data-state={chip.state}
              >
                <i>{tr(chip.label)}</i>
                <b>{tr(chip.value)}</b>
              </span>
            );
          })}
        </div>
      )}
      {reportId && !loading && !compactQuickActions && (
        <div className="sh-quick-actions">
          <button
            type="button"
            className="btn-primary sh-quick-btn"
            disabled={certBusy}
            onClick={handleQuickDownloadCert}
          >
            <Icon name="shield" width="14" height="14" />
            <span>{certBusy ? tr("生成中…") : tr("导出鉴定证书")}</span>
          </button>
          {onOpenCertModal && (
            <button
              type="button"
              className="btn-secondary sh-quick-btn"
              onClick={onOpenCertModal}
            >
              <Icon name="eye" width="14" height="14" />
              <span>{tr("预览证书")}</span>
            </button>
          )}
          <button
            type="button"
            className="btn-secondary sh-quick-btn"
            onClick={handleQuickCopyMD}
          >
            <Icon name={copiedMd ? "check" : "copy"} width="14" height="14" />
            <span>{copiedMd ? tr("已复制战报") : tr("复制战报 MD")}</span>
          </button>
        </div>
      )}
    </section>
  );
}
