"use client";
import { Suspense, useEffect, useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import Link from "next/link";
import { getDetection, getHistory, getReport, HistorySummary, SavedReport } from "@/lib/api";
import { parseReportID, reportPath } from "@/lib/report-view";
import { getJobControl, reconcileJobControl } from "@/lib/job-controls";
import { watchResource } from "@/lib/polling";
import ResultCards from "@/components/ResultCards";
import ProbeTimeline from "@/components/ProbeTimeline";
import ConversationPanel from "@/components/ConversationPanel";
import ErrorFold from "@/components/ErrorFold";
import ReportShare from "@/components/ReportShare";
import ReportStage from "@/components/ReportStage";
import Icon from "@/components/Icon";
import { formatLocaleDate, formatLocaleNumber, useI18n } from "@/lib/i18n";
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

function ReportIndex() {
  const { t: tr, lang, locale } = useI18n();
  const [items, setItems] = useState<HistorySummary[] | null>(null);
  const [error, setError] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    setError("");
    setItems(null);
    getHistory(12, undefined, controller.signal)
      .then((rows) => {
        if (!controller.signal.aborted) setItems(rows);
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
  const rows = (items || []).filter((row) => (row.total_score ?? row.iq_score) !== 0 || row.anticheat_detected);
  const loading = items === null && !error;
  return (
    <section
      className="report-index"
      aria-label={tr("最近检测")}
      aria-busy={loading ? "true" : undefined}
    >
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
      ) : (
        rows.map((row) => {
          const score = row.total_score ?? row.iq_score;
          return (
            <Link key={row.report_id} href={reportPath(row.report_id)} prefetch={false}>
              <b>{score == null ? "—" : score}</b>
              <span>{row.model}</span>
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
          );
        })
      )}
    </section>
  );
}

function HistoryDetailInner() {
  const { t: tr, lang, locale } = useI18n();
  const search = useSearchParams(),
    router = useRouter();
  const id = search.get("id") || "";
  const [data, setData] = useState<SavedReport | null>(null),
    [error, setError] = useState(""),
    [entry, setEntry] = useState(id),
    [loading, setLoading] = useState(!!id),
    [entryError, setEntryError] = useState("");
  const [loadedID, setLoadedID] = useState(id);
  const [reload, setReload] = useState(0);
  useEffect(() => {
    setLoadedID(id);
    setData(null);
    setError("");
    setEntry(id);
    setEntryError("");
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
  if (loadedID !== id) return <ReportBoot />;
  const reportUsage = data?.verdict_json?.usage;
  return (
    <div className="page-shell history-page">
      <section className="hero-card">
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
        {entryError && <ErrorFold text={entryError} />}
        {data ? <h1 className="hero-title">{data.model}</h1> : null}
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
          />
        )}
        {data && (
          <div className="report-actions">
            <button
              type="button"
              className="btn-secondary"
              onClick={() => {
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
              }}
            >
              <Icon name="fileText" width="16" height="16" />
              <span>{tr("导出报告")}</span>
            </button>
          </div>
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
      {data && (
        <ResultCards
          verdict={data.verdict_json}
          model={data.model}
          loading={["running", "queued"].includes(data.status)}
          showCache={data.probes?.some((p) => p.id === "cache")}
          probes={data.probes}
          progress={{
            done: (data.probes || []).filter((p) => !["queued", "running"].includes(p.status)).length,
            total: (data.probes || []).length,
          }}
        />
      )}
      {data && (
        <ProbeTimeline
          probes={data.probes || []}
          status={data.status}
          timing={data.verdict_json?.timing}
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
