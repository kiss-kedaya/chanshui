"use client";
import AnimatedNumber from "@/components/AnimatedNumber";
import Icon from "@/components/Icon";
import { ReleaseItem, SiteStats } from "@/lib/api";
import { formatLocaleNumber, useI18n } from "@/lib/i18n";
import { formatShortReleaseDate, localizeReleaseItems, useReleases } from "@/lib/releases";
import { useSiteStats } from "@/lib/site-stats";

export default function AuditHero({
  initialStats,
  initialReleases,
}: {
  initialStats?: SiteStats;
  initialReleases?: ReleaseItem[];
} = {}) {
  const { t: tr, lang, locale } = useI18n();
  const stats = useSiteStats(initialStats);
  const releases = useReleases(initialReleases);
  const points = [
    ["01", "模型指纹"],
    ["02", "隐藏注入"],
    ["03", "签名验真"],
    ["04", "推理表现"],
    ["05", "识图能力"],
    ["06", "反作弊拦截"],
  ] as const;

  const todayTitle =
    stats.status === "ready"
      ? tr("含网页 {web} 次 · API {api} 次", {
          web: formatLocaleNumber(stats.data.today_web, locale),
          api: formatLocaleNumber(stats.data.today_api, locale),
        })
      : undefined;
  const totalTitle =
    stats.status === "ready"
      ? tr("含网页 {web} 次 · API {api} 次", {
          web: formatLocaleNumber(stats.data.total_web, locale),
          api: formatLocaleNumber(stats.data.total_api, locale),
        })
      : undefined;

  return (
    <section className="audit-hero" aria-labelledby="audit-title">
      <div className="hero-glow" aria-hidden="true" />
      <div className="hero-grid" aria-hidden="true" />
      <div className="hero-content">
        <div className="hero-kicker">
          <Icon name="scan" />
          <span>{tr("中转站降智审计")}</span>
          <i />
        </div>
        <h1 id="audit-title">
          {tr("你的模型，")}
          <span>{tr("掺水了吗？")}</span>
        </h1>
        <p>{tr("填一次网关，看声称模型和实际回答是不是同一只。")}</p>
        <ul className="hero-points">
          {points.map(([num, label]) => (
            <li key={label}>
              <small>{num}</small>
              <span>{tr(label)}</span>
            </li>
          ))}
        </ul>
        <div
          className="hero-stats"
          aria-label={tr("全站检测统计")}
          aria-busy={stats.status === "loading" ? "true" : undefined}
        >
          <div className="hero-stat" title={todayTitle}>
            <span className="hero-stat-label">
              <i className="live-dot" aria-hidden="true" />
              <span>{tr("今日已检测")}</span>
            </span>
            <strong className="hero-stat-value">
              {stats.status === "ready" ? (
                <AnimatedNumber value={stats.data.today} />
              ) : stats.status === "loading" ? (
                <span className="hero-stat-skeleton" aria-hidden="true" />
              ) : (
                "—"
              )}
            </strong>
            <span className="hero-stat-sub">
              {stats.status === "ready" ? (
                tr("网页 {web} · API {api}", {
                  web: formatLocaleNumber(stats.data.today_web, locale),
                  api: formatLocaleNumber(stats.data.today_api, locale),
                })
              ) : (
                tr("含 API")
              )}
            </span>
          </div>
          <div className="hero-stat" title={totalTitle}>
            <span className="hero-stat-label">
              <span>{tr("累计已检测")}</span>
              <em className="hero-stat-tag">{tr("含 API")}</em>
            </span>
            <strong className="hero-stat-value">
              {stats.status === "ready" ? (
                <AnimatedNumber value={stats.data.total} />
              ) : stats.status === "loading" ? (
                <span className="hero-stat-skeleton" aria-hidden="true" />
              ) : (
                "—"
              )}
            </strong>
            <span className="hero-stat-sub">
              {stats.status === "ready" ? (
                tr("网页 {web} · API {api}", {
                  web: formatLocaleNumber(stats.data.total_web, locale),
                  api: formatLocaleNumber(stats.data.total_api, locale),
                })
              ) : (
                tr("含 API")
              )}
            </span>
          </div>
        </div>
        <div className="hero-changelog" aria-label={tr("检测能力更新日志")}>
          <div className="hero-changelog-head">
            <span className="hero-changelog-title">
              <Icon name="clock" width="13" height="13" />
              <span>{tr("更新日志")}</span>
            </span>
            <a
              className="hero-changelog-all"
              href="https://github.com/kiss-kedaya/chanshui/releases"
              target="_blank"
              rel="noopener noreferrer"
            >
              <span>{tr("全部版本")}</span>
              <Icon name="arrow" width="11" height="11" />
            </a>
          </div>
          <ol className="hero-timeline" tabIndex={0} aria-label={tr("检测能力更新日志")}>
            {releases.map((rel, idx) => (
              <li
                key={rel.tag}
                className={"hero-tl-item" + (idx === 0 ? " is-latest" : "")}
              >
                <div className="hero-tl-meta">
                  <a
                    className="hero-tl-tag"
                    href={rel.url}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {rel.tag}
                  </a>
                  {rel.date && (
                    <time className="hero-tl-date" dateTime={rel.date}>
                      {formatShortReleaseDate(rel.date)}
                    </time>
                  )}
                  {idx === 0 && <span className="hero-tl-new">NEW</span>}
                </div>
                <ul className="hero-tl-bullets">
                  {localizeReleaseItems(rel, lang).map((line, i) => (
                    <li key={i} title={line}>{line}</li>
                  ))}
                </ul>
              </li>
            ))}
          </ol>
        </div>
      </div>
      <div className="hero-foot-meta">
        <Icon name="shield" width="14" height="14" />
        <span>{tr("全流程公开探针 · 自动识别回放与伪造签名")}</span>
      </div>
    </section>
  );
}
