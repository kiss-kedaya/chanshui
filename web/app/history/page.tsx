"use client";
import { Suspense, useCallback, useEffect, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import {
  getDetection,
  getHistory,
  getReport,
  HistorySummary,
  SavedReport,
  verifyReport,
  VerifyReportResponse,
} from "@/lib/api";
import {
  detectVisionHiddenCheat,
  detectVisionOCRInjection,
  effectiveClaudeDeepChecks,
  effectiveInjection,
  getAllSiteAliases,
  getSiteAlias,
  hasDecisiveAntiCheat,
  parseReportID,
  presentedTotal,
  reportPath,
  reportVerdict,
  resolveAbortedReport,
  resolveFingerprintState,
  setSiteAlias,
  thinkingHasFreshSignature,
  thinkingHasStaleSignature,
} from "@/lib/report-view";
import { getJobControl, reconcileJobControl } from "@/lib/job-controls";
import { resolveVerifyState, VerifyState } from "@/lib/provenance";
import { watchResource } from "@/lib/polling";
import ResultCards from "@/components/ResultCards";
import ProbeTimeline from "@/components/ProbeTimeline";
import ConversationPanel from "@/components/ConversationPanel";
import ErrorFold from "@/components/ErrorFold";
import ReportShare from "@/components/ReportShare";
import ReportStage, { ProvenanceBanner } from "@/components/ReportStage";
import RetryFailedBar from "@/components/RetryFailedBar";
import Icon from "@/components/Icon";
import { formatLocaleDate, formatLocaleNumber, Lang, useI18n } from "@/lib/i18n";
import { formatCompactTokens, formatTokenTotal } from "@/lib/token-usage";

function ReportBoot() {
  const { t: tr } = useI18n();
  return (
    <div className="page-shell history-page">
      <section className="hero-card report-boot-card">
        <div className="section-heading">
          <div>
            <span className="step">{tr("报告")}</span>
            <h2>{tr("按检测 ID 查看")}</h2>
          </div>
          <span className="muted">{tr("全站报告")}</span>
        </div>
        <div className="report-lookup" aria-hidden="true">
          <span className="stage-input" />
          <span className="stage-button" />
        </div>
        <h1 className="hero-title">{tr("全站检测报告")}</h1>
      </section>
      <ReportStage />
    </div>
  );
}

interface PKReportMetrics {
  channelScore: number | null;
  channelHeadline: string;
  channelTone: "ok" | "warn" | "bad" | "muted";
  capabilityText: string;
  fingerprintText: string;
  fingerprintTone: "ok" | "warn" | "bad" | "muted";
  injectionText: string;
  injectionTone: "ok" | "warn" | "bad" | "muted";
  inflationText: string;
  inflationTone: "ok" | "warn" | "bad" | "muted";
  thinkingText: string;
  thinkingTone: "ok" | "warn" | "bad" | "muted";
  protocolText: string;
  protocolTone: "ok" | "warn" | "bad" | "muted";
  usageText: string;
}

function summarizeReportForPK(
  rep: SavedReport,
  tr: (source: string, vars?: Record<string, string | number>) => string,
  lang: Lang,
  locale: string,
): PKReportMetrics {
  const v = rep.verdict_json || ({} as SavedReport["verdict_json"]);
  const fp = resolveFingerprintState(rep.model || "", v.fingerprint);
  const effInj = effectiveInjection(v.injection);
  const presented = v.total
    ? presentedTotal(v.total.score, v.total.parts, fp, v.anticheat, effInj, {
        model: rep.model || "",
        vision: v.vision,
        mode: v.total.mode,
      })
    : null;
  const score = presented ? Math.round(presented.score) : null;
  const rv = reportVerdict(v, fp, rep.model || "");
  const cheated = Boolean(
    hasDecisiveAntiCheat(v.anticheat) ||
      v.thinking?.sig_forged ||
      v.thinking?.replay_confessed ||
      detectVisionOCRInjection(v.vision) ||
      detectVisionHiddenCheat(v.vision),
  );
  const channelHeadline = cheated
    ? tr("检测到针对性作假")
    : !rv
      ? tr("暂无结论")
      : rv.level === "fake"
        ? tr("疑似掺水")
        : rv.level === "caution"
          ? tr("存在疑点")
          : rv.level === "unknown"
            ? tr("证据不足")
            : tr("未发现掺水迹象");
  const channelTone: PKReportMetrics["channelTone"] =
    cheated || rv?.level === "fake" || (score != null && score < 60)
      ? "bad"
      : rv?.level === "caution"
        ? "warn"
        : rv?.level === "ok"
          ? "ok"
          : "muted";

  // Capability (IQ + Vision)
  const iqScore = v.capability?.iq_score ?? (typeof v.iq?.score === "number" ? v.iq.score : undefined);
  const visRead = v.capability?.vision_read ?? (typeof v.vision?.answer_score === "number" ? v.vision.answer_score : undefined);
  const visMax = v.capability?.vision_read_max ?? v.vision?.answer_max ?? 50;
  const capParts: string[] = [];
  if (typeof v.capability?.score === "number") capParts.push(`${Math.round(v.capability.score)}/100`);
  if (typeof iqScore === "number") capParts.push(tr("推理 {n}/100", { n: Math.round(iqScore) }));
  if (typeof visRead === "number") capParts.push(tr("识图精读 {a}/{b}", { a: Math.round(visRead), b: visMax }));
  const capabilityText = capParts.length ? capParts.join(" · ") : "—";

  // Fingerprint
  const f = v.fingerprint;
  let fingerprintText = "—";
  let fingerprintTone: PKReportMetrics["fingerprintTone"] = "muted";
  if (f && !f.error) {
    const top = f.top_display || f.top_model || f.family_name || "?";
    if (f.basis === "behavioral") {
      fingerprintText = tr("行为参考 · {model}", { model: top });
      fingerprintTone = "muted";
    } else if (fp === "fake") {
      fingerprintText = tr("疑似替换 · {model}", { model: top }) + ` (${((f.top_prob ?? 0) * 100).toFixed(1)}%)`;
      fingerprintTone = "bad";
    } else if (fp === "suspicious") {
      fingerprintText = tr("存在差异 · {p}", { p: `${((f.top_prob ?? 0) * 100).toFixed(1)}%` }) + ` (${top})`;
      fingerprintTone = "warn";
    } else {
      fingerprintText = `${top} (${((f.top_prob ?? 0) * 100).toFixed(1)}%)`;
      fingerprintTone = "ok";
    }
  }

  // Injection
  let injectionText = "—";
  let injectionTone: PKReportMetrics["injectionTone"] = "muted";
  if (effInj && effInj.reliable) {
    injectionText = effInj.inj < 50 ? tr("接近 0 注入") : `≈ ${formatLocaleNumber(effInj.inj, locale)} tok`;
    injectionTone = effInj.score != null && effInj.score <= 2 ? "bad" : effInj.score != null && effInj.score <= 6 ? "warn" : "ok";
  } else if (v.hidden && !v.hidden.error) {
    injectionText = v.hidden.injected ? tr("检出隐藏指令注入") : tr("未检出隐藏注入");
    injectionTone = v.hidden.injected ? "bad" : "ok";
  }

  // Token inflation
  const ti = v.token_inflation;
  let inflationText = "—";
  let inflationTone: PKReportMetrics["inflationTone"] = "muted";
  if (ti && !ti.error) {
    const fmt = (n?: number | null) =>
      typeof n === "number" && Number.isFinite(n) ? `${n >= 0 ? "+" : ""}${n.toFixed(1)}%` : "—";
    const inP = fmt(ti.payload_input_inflation_pct ?? ti.input_inflation_pct);
    const outP = fmt(ti.echo_output_inflation_pct ?? ti.output_inflation_pct);
    if (ti.status === "inflated") {
      inflationText = `${tr("明显膨胀")} (${inP} / ${outP})`;
      inflationTone = "bad";
    } else if (ti.status === "elevated") {
      inflationText = `${tr("偏高")} (${inP} / ${outP})`;
      inflationTone = "warn";
    } else if (ti.status === "normal") {
      inflationText = `${tr("正常")} (${inP} / ${outP})`;
      inflationTone = "ok";
    } else {
      inflationText = tr("无法判断");
    }
  }

  // Thinking / Fresh Sig
  const t = v.thinking;
  let thinkingText = "—";
  let thinkingTone: PKReportMetrics["thinkingTone"] = "muted";
  if (t && !t.error && !t.err) {
    if (t.sig_forged || t.replay_confessed) {
      thinkingText = tr("伪造签名");
      thinkingTone = "bad";
    } else if (thinkingHasStaleSignature(t)) {
      thinkingText = tr("历史/缓存复签");
      thinkingTone = "warn";
    } else if (thinkingHasFreshSignature(t)) {
      thinkingText = tr("真签现签");
      thinkingTone = "ok";
    } else if (t.pass) {
      thinkingText = tr("校验通过");
      thinkingTone = "ok";
    } else {
      thinkingText = tr("存在异常");
      thinkingTone = "warn";
    }
  }

  // Protocol Check (GPT / DeepSeek / Kimi / Claude Deep)
  let protocolText = "—";
  let protocolTone: PKReportMetrics["protocolTone"] = "muted";
  if (v.gpt_official && !v.gpt_official.error) {
    const g = v.gpt_official;
    protocolText = `GPT ${g.hard_passed}/${g.hard_total}` + (g.service_tier ? ` · ${g.service_tier}` : "");
    protocolTone = g.softland_detected || g.status === "unofficial" ? "bad" : g.status === "suspicious" ? "warn" : g.status === "official" ? "ok" : "muted";
  } else if (v.deepseek_official && !v.deepseek_official.error) {
    const d = v.deepseek_official;
    protocolText = `DeepSeek ${d.hard_passed}/${d.hard_total}`;
    protocolTone = d.softland_detected || d.status === "unofficial" ? "bad" : d.status === "suspicious" ? "warn" : d.status === "official" ? "ok" : "muted";
  } else if (v.kimi_kvv && !v.kimi_kvv.error) {
    const k = v.kimi_kvv;
    protocolText = `Kimi KVV ${k.hard_passed}/${k.hard_total}`;
    protocolTone = k.softland_detected || k.status === "failed" ? "bad" : k.status === "suspicious" ? "warn" : k.status === "verified" ? "ok" : "muted";
  } else if (v.claude_deep && !v.claude_deep.error) {
    const checks = effectiveClaudeDeepChecks(v).filter((c) => !c.skipped);
    const passed = checks.filter((c) => c.pass).length;
    protocolText = `Claude Deep ${passed}/${checks.length}`;
    protocolTone = checks.length === 0 ? "muted" : passed === checks.length ? "ok" : "warn";
  }

  // Token usage
  const u = v.usage;
  const usageText =
    u && u.total_tokens > 0
      ? `${formatTokenTotal(u.total_tokens, lang, locale)}` +
        (u.requests > 0 ? ` · ${tr("{n} 次请求", { n: u.requests })}` : "")
      : "—";

  return {
    channelScore: score,
    channelHeadline,
    channelTone,
    capabilityText,
    fingerprintText,
    fingerprintTone,
    injectionText,
    injectionTone,
    inflationText,
    inflationTone,
    thinkingText,
    thinkingTone,
    protocolText,
    protocolTone,
    usageText,
  };
}

function PKCompareModal({
  reports,
  aliases,
  loading,
  error,
  onClose,
}: {
  reports: [SavedReport, SavedReport] | null;
  aliases: Record<string, string>;
  loading: boolean;
  error: string;
  onClose: () => void;
}) {
  const { t: tr, lang, locale } = useI18n();
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const metricsA = reports ? summarizeReportForPK(reports[0], tr, lang, locale) : null;
  const metricsB = reports ? summarizeReportForPK(reports[1], tr, lang, locale) : null;
  const aliasA = reports ? aliases[reports[0].report_id.toLowerCase()] || "" : "";
  const aliasB = reports ? aliases[reports[1].report_id.toLowerCase()] || "" : "";
  const winA =
    metricsA?.channelScore != null &&
    metricsB?.channelScore != null &&
    metricsA.channelScore > metricsB.channelScore;
  const winB =
    metricsA?.channelScore != null &&
    metricsB?.channelScore != null &&
    metricsB.channelScore > metricsA.channelScore;

  return (
    <div
      className="pk-modal-backdrop"
      role="presentation"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div
        className="pk-modal"
        role="dialog"
        aria-modal="true"
        aria-labelledby="pk-modal-title"
      >
        <div className="pk-modal-head">
          <div>
            <h2 id="pk-modal-title">{tr("中转站并排对比 PK")}</h2>
            <p className="muted">{tr("横向对照两份报告的渠道真实度、防伪协议与实测消耗")}</p>
          </div>
          <button
            type="button"
            className="cert-modal-close"
            aria-label={tr("关闭")}
            onClick={onClose}
          >
            <Icon name="close" width="16" height="16" />
          </button>
        </div>

        {loading ? (
          <div className="pk-modal-state">{tr("正在读取两份完整报告…")}</div>
        ) : error ? (
          <div className="pk-modal-state">
            <ErrorFold text={error} />
          </div>
        ) : reports && metricsA && metricsB ? (
          <div className="pk-table-wrap">
            <table className="pk-table">
              <thead>
                <tr>
                  <th>{tr("对比维度")}</th>
                  <th className={winA ? "is-winner" : undefined}>
                    <div className="pk-col-head">
                      {aliasA ? <span className="pk-alias-badge is-pill">{aliasA}</span> : null}
                      <strong>{reports[0].model}</strong>
                      <Link href={reportPath(reports[0].report_id)} onClick={onClose}>
                        {reports[0].report_id.slice(0, 8)}
                      </Link>
                    </div>
                  </th>
                  <th className={winB ? "is-winner" : undefined}>
                    <div className="pk-col-head">
                      {aliasB ? <span className="pk-alias-badge is-pill">{aliasB}</span> : null}
                      <strong>{reports[1].model}</strong>
                      <Link href={reportPath(reports[1].report_id)} onClick={onClose}>
                        {reports[1].report_id.slice(0, 8)}
                      </Link>
                    </div>
                  </th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <th>{tr("渠道真实度")}</th>
                  <td data-tone={metricsA.channelTone}>
                    <strong className="pk-score">
                      {metricsA.channelScore == null ? "—" : `${metricsA.channelScore}/100`}
                    </strong>
                    <span>{metricsA.channelHeadline}</span>
                  </td>
                  <td data-tone={metricsB.channelTone}>
                    <strong className="pk-score">
                      {metricsB.channelScore == null ? "—" : `${metricsB.channelScore}/100`}
                    </strong>
                    <span>{metricsB.channelHeadline}</span>
                  </td>
                </tr>
                <tr>
                  <th>{tr("模型能力实测")}</th>
                  <td>{metricsA.capabilityText}</td>
                  <td>{metricsB.capabilityText}</td>
                </tr>
                <tr>
                  <th>{tr("模型指纹归因")}</th>
                  <td data-tone={metricsA.fingerprintTone}>{metricsA.fingerprintText}</td>
                  <td data-tone={metricsB.fingerprintTone}>{metricsB.fingerprintText}</td>
                </tr>
                <tr>
                  <th>{tr("注入大小")}</th>
                  <td data-tone={metricsA.injectionTone}>{metricsA.injectionText}</td>
                  <td data-tone={metricsB.injectionTone}>{metricsB.injectionText}</td>
                </tr>
                <tr>
                  <th>{tr("Token 膨胀")}</th>
                  <td data-tone={metricsA.inflationTone}>{metricsA.inflationText}</td>
                  <td data-tone={metricsB.inflationTone}>{metricsB.inflationText}</td>
                </tr>
                <tr>
                  <th>{tr("思维链与现签")}</th>
                  <td data-tone={metricsA.thinkingTone}>{metricsA.thinkingText}</td>
                  <td data-tone={metricsB.thinkingTone}>{metricsB.thinkingText}</td>
                </tr>
                <tr>
                  <th>{tr("原厂协议校验")}</th>
                  <td data-tone={metricsA.protocolTone}>{metricsA.protocolText}</td>
                  <td data-tone={metricsB.protocolTone}>{metricsB.protocolText}</td>
                </tr>
                <tr>
                  <th>{tr("实测消耗")}</th>
                  <td>{metricsA.usageText}</td>
                  <td>{metricsB.usageText}</td>
                </tr>
              </tbody>
            </table>
          </div>
        ) : null}
      </div>
    </div>
  );
}

const REPORT_INDEX_PAGE = 10;

type ReportFilterMode = "all" | "flagged" | "aliased";

function CompactReportLookup({
  onOpenReport,
}: {
  onOpenReport: (reportId: string) => void;
}) {
  const { t: tr } = useI18n();
  const [open, setOpen] = useState(false);
  const [entry, setEntry] = useState("");
  const [entryError, setEntryError] = useState("");

  if (!open) {
    return (
      <button
        type="button"
        className="report-lookup-toggle"
        aria-expanded="false"
        onClick={() => {
          setOpen(true);
          setEntry("");
          setEntryError("");
        }}
      >
        <Icon name="search" width="13" height="13" />
        <span>{tr("查其他 ID")}</span>
      </button>
    );
  }

  return (
    <div className="report-lookup-inline">
      <form
        className="report-lookup is-compact"
        aria-label={tr("按检测 ID 查看")}
        onSubmit={(e) => {
          e.preventDefault();
          const parsed = parseReportID(entry);
          if (!parsed) {
            setEntryError(tr("请填写完整的 32 位检测 ID 或报告链接"));
            return;
          }
          setEntryError("");
          setOpen(false);
          onOpenReport(parsed);
        }}
      >
        <label className="sr-only" htmlFor="report-id">
          {tr("检测 ID 或报告链接")}
        </label>
        <input
          id="report-id"
          value={entry}
          onChange={(e) => setEntry(e.target.value)}
          placeholder={tr("粘贴检测 ID 或报告链接")}
          spellCheck={false}
          autoFocus
        />
        <button className="btn-primary" type="submit">
          {tr("查看报告")}
        </button>
        <button
          type="button"
          className="report-lookup-close"
          aria-label={tr("关闭")}
          title={tr("关闭")}
          onClick={() => {
            setOpen(false);
            setEntry("");
            setEntryError("");
          }}
        >
          <Icon name="close" width="13" height="13" />
        </button>
      </form>
      {entryError && <ErrorFold text={entryError} compact />}
    </div>
  );
}

function ReportIndex() {
  const { t: tr, lang, locale } = useI18n();
  const [items, setItems] = useState<HistorySummary[] | null>(null);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  const [aliases, setAliases] = useState<Record<string, string>>({});
  const [pkIds, setPkIds] = useState<string[]>([]);
  const [pkOpen, setPkOpen] = useState(false);
  const [pkLoading, setPkLoading] = useState(false);
  const [pkError, setPkError] = useState("");
  const [pkReports, setPkReports] = useState<[SavedReport, SavedReport] | null>(null);
  const [modelQuery, setModelQuery] = useState("");
  const [filterMode, setFilterMode] = useState<ReportFilterMode>("all");
  const [hasMore, setHasMore] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [moreError, setMoreError] = useState("");

  useEffect(() => {
    setAliases(getAllSiteAliases());
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    setError("");
    setMoreError("");
    setItems(null);
    setHasMore(false);
    getHistory(REPORT_INDEX_PAGE, undefined, controller.signal)
      .then((rows) => {
        if (!controller.signal.aborted) {
          setItems(rows);
          setHasMore(rows.length === REPORT_INDEX_PAGE);
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || (err as { name?: string })?.name === "AbortError") return;
        setError((err as Error)?.message || "最近检测读取失败");
        setItems([]);
      });
    return () => {
      controller.abort();
    };
  }, [reload]);

  async function loadMore() {
    if (loadingMore || !items?.length) return;
    setLoadingMore(true);
    setMoreError("");
    try {
      const page = await getHistory(REPORT_INDEX_PAGE, items[items.length - 1].id);
      setItems((prev) => {
        const list = prev || [];
        const ids = new Set(list.map((x) => x.id));
        return [...list, ...page.filter((x) => !ids.has(x.id))];
      });
      setHasMore(page.length === REPORT_INDEX_PAGE);
    } catch (err) {
      if ((err as { name?: string })?.name === "AbortError") return;
      setMoreError((err as Error)?.message || tr("加载更多记录失败"));
    } finally {
      setLoadingMore(false);
    }
  }

  function togglePK(reportId: string) {
    setPkIds((prev) => {
      if (prev.includes(reportId)) return prev.filter((id) => id !== reportId);
      if (prev.length >= 2) return [prev[1], reportId];
      return [...prev, reportId];
    });
  }

  async function openPKCompare() {
    if (pkIds.length !== 2) return;
    setPkOpen(true);
    setPkLoading(true);
    setPkError("");
    setPkReports(null);
    try {
      const [first, second] = await Promise.all([
        getReport(pkIds[0], undefined, getJobControl(pkIds[0])?.token),
        getReport(pkIds[1], undefined, getJobControl(pkIds[1])?.token),
      ]);
      setPkReports([first, second]);
    } catch (err) {
      setPkError((err as Error)?.message || tr("读取对比报告失败"));
    } finally {
      setPkLoading(false);
    }
  }

  const rows = (items || []).filter((row) => {
    const score = row.total_score ?? row.iq_score;
    if (score == null) return !row.status || row.status === "queued" || row.status === "running";
    return score !== 0 || row.anticheat_detected;
  });
  const isFlaggedRow = (row: HistorySummary) => {
    const score = row.total_score ?? row.iq_score;
    return Boolean(row.anticheat_detected || (score != null && score < 60));
  };
  const isAliasedRow = (row: HistorySummary) => Boolean(aliases[row.report_id.toLowerCase()]);
  const flaggedCount = rows.filter(isFlaggedRow).length;
  const aliasedCount = rows.filter(isAliasedRow).length;
  const modeRows =
    filterMode === "flagged"
      ? rows.filter(isFlaggedRow)
      : filterMode === "aliased"
        ? rows.filter(isAliasedRow)
        : rows;
  const normalizedQuery = modelQuery.trim().toLowerCase();
  const filteredRows = normalizedQuery
    ? modeRows.filter((row) => {
        const alias = aliases[row.report_id.toLowerCase()] || "";
        return (
          row.model.toLowerCase().includes(normalizedQuery) ||
          alias.toLowerCase().includes(normalizedQuery)
        );
      })
    : modeRows;
  const hasActiveFilter = Boolean(normalizedQuery) || filterMode !== "all";
  const loading = items === null && !error;
  return (
    <section
      className="report-index"
      aria-label={tr("最近检测")}
      aria-busy={loading ? "true" : undefined}
    >
      {!loading && !error && rows.length > 0 && (
        <>
          <div className="report-index-filter">
            <Icon name="search" width="15" height="15" className="report-index-filter-icon" />
            <input
              type="search"
              value={modelQuery}
              onChange={(e) => setModelQuery(e.target.value)}
              aria-label={tr("按模型名筛选")}
              placeholder={tr("按模型名或站点备注筛选…")}
              spellCheck={false}
            />
            {hasActiveFilter ? (
              <>
                <span className="report-index-filter-count">
                  {filteredRows.length} / {rows.length}
                </span>
                <button
                  type="button"
                  className="report-index-search-clear"
                  aria-label={tr("清除筛选")}
                  title={tr("清除筛选")}
                  onClick={() => {
                    setModelQuery("");
                    setFilterMode("all");
                  }}
                >
                  <Icon name="close" width="13" height="13" />
                </button>
              </>
            ) : null}
          </div>
          <div className="report-index-pills" role="group" aria-label={tr("筛选报告状态")}>
            {(
              [
                ["all", "全部", rows.length],
                ["flagged", "疑似掺水·低分", flaggedCount],
                ["aliased", "已备注", aliasedCount],
              ] as const
            ).map(([modeKey, label, count]) => (
              <button
                key={modeKey}
                type="button"
                className={"report-filter-pill is-pill" + (filterMode === modeKey ? " is-active" : "")}
                aria-pressed={filterMode === modeKey}
                onClick={() => setFilterMode(modeKey)}
              >
                <span>{tr(label)}</span>
                <small>{count}</small>
              </button>
            ))}
          </div>
        </>
      )}
      {!loading && !error && rows.length >= 2 && (
        <div className="pk-toolbar" data-active={pkIds.length > 0 ? "true" : "false"}>
          <span className="pk-toolbar-hint">
            {pkIds.length === 0
              ? tr("勾选 2 份报告可横向对比 PK")
              : pkIds.length === 1
                ? tr("已选 1/2 份报告，再选 1 份即可并排对比 PK")
                : tr("已选 2 份报告，随时开始并排对比")}
          </span>
          <div className="pk-toolbar-actions">
            {pkIds.length > 0 && (
              <button type="button" className="btn-secondary" onClick={() => setPkIds([])}>
                {tr("清空选择")}
              </button>
            )}
            <button
              type="button"
              className="btn-primary"
              disabled={pkIds.length !== 2}
              onClick={openPKCompare}
            >
              <Icon name="layers" width="14" height="14" />
              <span>{tr("开始并排 PK")}</span>
            </button>
          </div>
        </div>
      )}
      {loading ? (
        [0, 1, 2].map((n) => <i className="report-index-wait" key={n} aria-hidden="true" />)
      ) : error ? (
        <div className="report-index-error">
          <ErrorFold text={error} />
          <button type="button" className="btn-secondary" onClick={() => setReload((n) => n + 1)}>
            {tr("重新加载")}
          </button>
        </div>
      ) : rows.length === 0 ? (
        <div className="report-index-empty">
          <Icon name="fileText" width="20" height="20" />
          <div>
            <strong>{tr("还没有检测记录")}</strong>
            <p className="muted">{tr("所有访客的检测报告都会出现在这里")}</p>
          </div>
          <Link href="/" className="btn-primary">
            {tr("新建检测")}
          </Link>
        </div>
      ) : filteredRows.length === 0 ? (
        <div className="report-index-empty is-filter-empty">
          <Icon name="search" width="20" height="20" />
          <div>
            <strong>{tr("没有匹配的检测记录")}</strong>
            <p className="muted">
              {hasMore
                ? tr("当前已加载 {n} 条记录内未找到匹配项，可继续加载更早记录", { n: rows.length })
                : tr("当前已加载列表内未找到包含该关键词的模型")}
            </p>
          </div>
          <div className="report-index-empty-actions">
            {hasMore && (
              <button
                type="button"
                className="btn-primary"
                disabled={loadingMore}
                onClick={() => void loadMore()}
              >
                {loadingMore ? tr("加载中…") : tr("继续加载更早记录")}
              </button>
            )}
            <button
              type="button"
              className="btn-secondary"
              onClick={() => {
                setModelQuery("");
                setFilterMode("all");
              }}
            >
              {tr("清除筛选")}
            </button>
          </div>
        </div>
      ) : (
        filteredRows.map((row) => {
          const score = row.total_score ?? row.iq_score;
          const scoreTone =
            row.anticheat_detected || (score != null && score < 60)
              ? "bad"
              : score == null
                ? "muted"
                : score >= 85
                  ? "ok"
                  : "warn";
          const alias = aliases[row.report_id.toLowerCase()] || "";
          const checked = pkIds.includes(row.report_id);
          return (
            <div key={row.report_id} className={"report-index-row" + (checked ? " is-pk-selected" : "")}>
              <button
                type="button"
                className="pk-select-btn"
                aria-pressed={checked}
                aria-label={tr("勾选对比 PK")}
                title={tr("勾选对比 PK")}
                onClick={() => togglePK(row.report_id)}
              >
                <span>{checked ? "✓" : "PK"}</span>
              </button>
              <Link href={reportPath(row.report_id)} prefetch={false}>
                <b className="report-index-score is-pill" data-tone={scoreTone}>
                  {score == null ? "—" : score}
                </b>
                <span className="report-index-model">
                  {row.model}
                  {alias ? <em className="report-index-alias is-pill">{alias}</em> : null}
                </span>
                <div className="report-index-meta">
                  {row.total_tokens != null && row.total_tokens > 0 && (
                    <em
                      className="report-index-tokens"
                      title={tr("本次实测消耗 {n} token", {
                        n: formatLocaleNumber(row.total_tokens, locale),
                      })}
                    >
                      {formatCompactTokens(row.total_tokens, lang)}
                    </em>
                  )}
                  <time dateTime={row.created_at}>
                    {formatLocaleDate(row.created_at, locale, {
                      month: "2-digit",
                      day: "2-digit",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </time>
                </div>
              </Link>
            </div>
          );
        })
      )}
      {moreError && <ErrorFold text={moreError} compact />}
      {!loading && !error && hasMore && filteredRows.length > 0 && (
        <div className="report-index-more">
          <button
            type="button"
            className="btn-secondary report-load-more-btn"
            disabled={loadingMore}
            aria-busy={loadingMore}
            onClick={() => void loadMore()}
          >
            {loadingMore ? tr("加载中…") : tr("加载更多")}
          </button>
        </div>
      )}
      {pkOpen && (
        <PKCompareModal
          reports={pkReports}
          aliases={aliases}
          loading={pkLoading}
          error={pkError}
          onClose={() => setPkOpen(false)}
        />
      )}
    </section>
  );
}

function HistoryDetailInner() {
  const { t: tr, lang, locale } = useI18n();
  const search = useSearchParams(),
    router = useRouter();
  const id = search.get("id") || "";
  const verifySig = (search.get("verify") || "").trim();
  const [data, setData] = useState<SavedReport | null>(null),
    [error, setError] = useState(""),
    [entry, setEntry] = useState(id),
    [loading, setLoading] = useState(!!id),
    [entryError, setEntryError] = useState("");
  const [loadedID, setLoadedID] = useState(id);
  const [reload, setReload] = useState(0);
  const [siteAlias, setSiteAliasState] = useState("");
  const [certModalOpen, setCertModalOpen] = useState(false);
  const [verifyState, setVerifyState] = useState<VerifyState>("idle");
  const [verifyData, setVerifyData] = useState<VerifyReportResponse | null>(null);
  const [verifyErr, setVerifyErr] = useState("");

  useEffect(() => {
    setLoadedID(id);
    setData(null);
    setError("");
    setEntry(id);
    setEntryError("");
    setCertModalOpen(false);
    setVerifyState("idle");
    setVerifyData(null);
    setVerifyErr("");
    if (!id) {
      setLoading(false);
      return;
    }
    const publicID = parseReportID(id);
    const legacy = /^[1-9]\d*$/.test(id) && Number.isSafeInteger(Number(id));
    if (!publicID && !legacy) {
      setLoading(false);
      setError(tr("检测 ID 无效，请粘贴完整 ID 或报告链接"));
      return;
    }
    setLoading(true);
    return watchResource<SavedReport>({
      load: async (signal) => {
        if (publicID) return getReport(publicID, signal, getJobControl(publicID)?.token);
        const first = await getDetection(Number(id), signal);
        // Legacy numeric links do not carry the report ID in the URL. Resolve
        // it once, then repeat privately when this browser owns its key.
        const token = getJobControl(first.report_id)?.token;
        return token ? getDetection(Number(id), signal, token) : first;
      },
      onValue: (d) => {
        reconcileJobControl({
          id: d.report_id,
          status: d.status,
          expires_at: d.expires_at,
          probes: d.probes,
        });
        setData(d);
        setLoading(false);
      },
      isActive: (d) => ["queued", "running"].includes(d.status),
      onError: (e) => {
        if ((e as { name?: string })?.name === "AbortError") return;
        setError(e.message);
        setLoading(false);
      },
    });
  }, [id, reload]);

  useEffect(() => {
    if (!data?.report_id) {
      setSiteAliasState("");
      return;
    }
    setSiteAliasState(getSiteAlias(data.report_id));
  }, [data?.report_id]);

  useEffect(() => {
    if (!verifySig || !data?.report_id) {
      setVerifyState("idle");
      setVerifyData(null);
      setVerifyErr("");
      return;
    }
    if (["queued", "running"].includes(data.status)) {
      setVerifyState("loading");
      return;
    }
    const controller = new AbortController();
    setVerifyState("loading");
    setVerifyErr("");
    verifyReport(data.report_id, verifySig, controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return;
        setVerifyData(res);
        setVerifyState(resolveVerifyState(res));
      })
      .catch((err) => {
        if (controller.signal.aborted || (err as { name?: string })?.name === "AbortError") return;
        setVerifyErr((err as Error)?.message || "");
        setVerifyState("error");
      });
    return () => {
      controller.abort();
    };
  }, [verifySig, data?.report_id, data?.status]);

  const handleAliasChange = useCallback(
    (next: string) => {
      if (!data?.report_id) return;
      setSiteAlias(data.report_id, next);
      setSiteAliasState(next.trim().slice(0, 40));
    },
    [data?.report_id],
  );

  const exportJSON = useCallback(() => {
    if (!data) return;
    const blob = new Blob([JSON.stringify(data, null, 2)], {
      type: "application/json;charset=utf-8",
    });
    const url = URL.createObjectURL(blob);
    let deferred = false;
    try {
      const a = document.createElement("a");
      a.href = url;
      a.download = `chanshui-${data.report_id}.json`;
      a.click();
      deferred = true;
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } finally {
      if (!deferred) URL.revokeObjectURL(url);
    }
  }, [data]);

  const triggerReload = useCallback(() => setReload((n) => n + 1), []);

  if (loadedID !== id) return <ReportBoot />;
  const reportUsage = data?.verdict_json?.usage;
  const resolvedCert = data?.cert ?? (verifyData?.cert_no && verifyData?.sig && verifyData?.verify_url
    ? {
        cert_no: verifyData.cert_no,
        sig: verifyData.sig,
        verify_url: verifyData.verify_url,
        issued_at: verifyData.issued_at,
        expires_at: verifyData.expires_at,
        issuer: verifyData.issuer,
      }
    : null);

  const isActive = Boolean(data && ["queued", "running"].includes(data.status));
  const abortedReport =
    data && !isActive ? resolveAbortedReport(data.status, data.verdict_json, data.probes) : null;
  const failedProbesCount = data
    ? (data.probes || []).filter((p) => p.status === "error" || p.status === "cancelled").length
    : 0;

  return (
    <div className="page-shell history-page">
      <section className={"hero-card" + (data ? " is-report-loaded" : "")}>
        {data ? (
          <div className="report-lookup-bar">
            <Link href="/history" className="report-back-link">
              <Icon name="chevron" width="14" height="14" className="report-back-icon" />
              <span>{tr("全站报告")}</span>
            </Link>
            <div className="report-header-actions">
              {data.model && (
                <Link
                  href={"/?model=" + encodeURIComponent(data.model)}
                  className="report-retest-link"
                >
                  <Icon name="refresh" width="13" height="13" />
                  <span>{tr("再测此模型")}</span>
                </Link>
              )}
              <CompactReportLookup onOpenReport={(parsed) => router.push(reportPath(parsed))} />
            </div>
          </div>
        ) : (
          <>
            <div className="section-heading">
              <div>
                <span className="step">{tr("报告")}</span>
                <h2>{tr("按检测 ID 查看")}</h2>
              </div>
              <span className="muted">{tr("全站报告")}</span>
            </div>
            <form
              className="report-lookup"
              onSubmit={(e) => {
                e.preventDefault();
                const parsed = parseReportID(entry);
                if (!parsed) {
                  setEntryError(tr("请填写完整的 32 位检测 ID 或报告链接"));
                  return;
                }
                setEntryError("");
                router.push(reportPath(parsed));
              }}
            >
              <label className="sr-only" htmlFor="report-id">
                {tr("检测 ID 或报告链接")}
              </label>
              <input
                id="report-id"
                value={entry}
                onChange={(e) => setEntry(e.target.value)}
                placeholder={tr("粘贴检测 ID 或报告链接")}
                spellCheck={false}
              />
              <button className="btn-primary" type="submit">
                {tr("查看报告")}
              </button>
            </form>
          </>
        )}
        {entryError && <ErrorFold text={entryError} />}
        {data ? (
          <div className="report-title-row">
            <h1 className="hero-title">{data.model}</h1>
            {siteAlias ? <span className="report-header-alias is-pill">{siteAlias}</span> : null}
          </div>
        ) : null}
        {!data && error ? <h1 className="hero-title">{tr("报告不可用")}</h1> : null}
        {!data && !error && !loading ? (
          <h1 className="hero-title">{tr("全站检测报告")}</h1>
        ) : null}
        {data && (
          <div className="report-meta">
            <time dateTime={data.created_at}>
              {formatLocaleDate(data.created_at, locale, {
                year: "numeric",
                month: "2-digit",
                day: "2-digit",
                hour: "2-digit",
                minute: "2-digit",
              })}
            </time>
            {reportUsage && reportUsage.total_tokens > 0 && (
              <span
                className="report-meta-usage"
                title={tr("本次实测消耗 {n} token", {
                  n: formatLocaleNumber(reportUsage.total_tokens, locale),
                })}
              >
                <span>{tr("实测消耗")}</span>
                <b>{formatTokenTotal(reportUsage.total_tokens, lang, locale)}</b>
                {reportUsage.requests > 0 && (
                  <small>{tr("{n} 次请求", { n: reportUsage.requests })}</small>
                )}
              </span>
            )}
          </div>
        )}
        {data && (
          <ReportShare
            key={data.report_id}
            id={data.report_id}
            expiresAt={data.expires_at}
            model={data.model}
            createdAt={data.created_at}
            verdict={data.verdict_json}
            cert={resolvedCert}
            siteAlias={siteAlias}
            onSiteAliasChange={handleAliasChange}
            onExportJSON={exportJSON}
            verifyParam={verifySig}
            aborted={Boolean(abortedReport)}
            modalOpen={certModalOpen}
            onModalOpenChange={setCertModalOpen}
          />
        )}
        {!data && !error && !loading && <ReportIndex />}
        {error && (
          <div className="report-load-error">
            <ErrorFold text={error} />
            <button type="button" className="btn-secondary" onClick={() => setReload((n) => n + 1)}>
              {tr("重新加载")}
            </button>
          </div>
        )}
      </section>
      {loading && !data && !error ? <ReportStage /> : null}
      {data && verifySig && verifyState !== "idle" && (
        <ProvenanceBanner
          state={verifyState}
          data={verifyData}
          error={verifyErr}
          verifySig={verifySig}
        />
      )}
      {data && !isActive && !abortedReport && failedProbesCount > 0 && (
        <RetryFailedBar
          reportId={data.report_id}
          failedCount={failedProbesCount}
          onRetried={triggerReload}
          placement="banner"
        />
      )}
      {data && isActive && (
        <ProbeTimeline
          probes={data.probes || []}
          status={data.status}
          timing={data.verdict_json?.timing}
        >
          <ConversationPanel data={data.verdict_json?.conversation} />
        </ProbeTimeline>
      )}
      {data && (
        <ResultCards
          verdict={data.verdict_json}
          model={data.model}
          status={data.status}
          loading={isActive}
          collapsePendingSkeletons={isActive}
          showCache={data.probes?.some((p) => p.id === "cache")}
          probes={data.probes}
          progress={{
            done: (data.probes || []).filter((p) => !["queued", "running"].includes(p.status)).length,
            total: (data.probes || []).length,
          }}
          timing={data.verdict_json?.timing}
          reportId={data.report_id}
          createdAt={data.created_at}
          cert={resolvedCert}
          siteAlias={siteAlias}
          onOpenCertModal={() => setCertModalOpen(true)}
          compactQuickActions
        />
      )}
      {data && !isActive && (
        <ProbeTimeline
          probes={data.probes || []}
          status={data.status}
          timing={data.verdict_json?.timing}
          retrySlot={
            failedProbesCount > 0 ? (
              <RetryFailedBar
                reportId={data.report_id}
                failedCount={failedProbesCount}
                onRetried={triggerReload}
                placement="timeline"
              />
            ) : null
          }
        >
          <ConversationPanel data={data.verdict_json?.conversation} />
        </ProbeTimeline>
      )}
    </div>
  );
}
export default function HistoryDetail() {
  return (
    <Suspense fallback={<ReportBoot />}>
      <HistoryDetailInner />
    </Suspense>
  );
}
