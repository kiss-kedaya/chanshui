"use client";
import Icon from "@/components/Icon";
import type { VerifyReportResponse } from "@/lib/api";
import { translateError } from "@/lib/error-i18n";
import { formatLocaleDate, useI18n } from "@/lib/i18n";
import { supersededScores } from "@/lib/provenance";

export interface ProvenanceBannerProps {
  state: "loading" | "verified" | "superseded" | "tampered" | "error";
  data?: VerifyReportResponse | null;
  error?: string;
  verifySig?: string;
}

export function ProvenanceBanner({ state, data, error, verifySig }: ProvenanceBannerProps) {
  const { t: tr, locale } = useI18n();
  if (state === "loading") {
    return (
      <section
        className="provenance-banner is-loading"
        role="status"
        aria-live="polite"
        aria-busy="true"
      >
        <i className="provenance-spin is-round" aria-hidden="true" />
        <div className="provenance-copy">
          <strong>{tr("正在核验官方证书签名…")}</strong>
          <p>{tr("正在向 chanshui.dev 官方服务端比对 HMAC 防伪签章")}</p>
        </div>
      </section>
    );
  }
  if (state === "verified" && data) {
    const issued = data.issued_at
      ? formatLocaleDate(data.issued_at, locale, {
          year: "numeric",
          month: "2-digit",
          day: "2-digit",
          hour: "2-digit",
          minute: "2-digit",
        })
      : "";
    return (
      <section
        className="provenance-banner is-verified"
        role="status"
        aria-live="polite"
        data-provenance="verified"
      >
        <span className="provenance-icon is-round" aria-hidden="true">
          <Icon name="shield" width="20" height="20" />
        </span>
        <div className="provenance-copy">
          <strong>{tr("chanshui.dev 官方原版报告 · 溯源验真通过")}</strong>
          <p>{tr("此页面与扫码证书签名完全一致（30 天内有效）")}</p>
          <div className="provenance-meta">
            {data.cert_no ? (
              <span className="provenance-pill is-pill">
                <i>{tr("证书编号")}</i>
                <code>{data.cert_no}</code>
              </span>
            ) : null}
            {issued ? (
              <span className="provenance-pill is-pill">
                <i>{tr("签发时间")}</i>
                <b>{issued}</b>
              </span>
            ) : null}
            {data.sig ? (
              <span className="provenance-pill is-pill">
                <i>{tr("防伪签章")}</i>
                <code>{data.sig}</code>
              </span>
            ) : null}
          </div>
        </div>
      </section>
    );
  }
  if (state === "superseded" && data) {
    const dateOpts = { year: "numeric", month: "2-digit", day: "2-digit" } as const;
    const issued = data.issued_at ? formatLocaleDate(data.issued_at, locale, dateOpts) : "";
    const rescored = data.rescored_at ? formatLocaleDate(data.rescored_at, locale, dateOpts) : "";
    const { oldScore, newScore } = supersededScores(data);
    const detail =
      oldScore !== null && newScore !== null
        ? rescored
          ? tr("证书为本站原始签发（原 {old} 分）；该报告已按 {date} 新检测规则重评为 {new} 分", {
              old: oldScore,
              new: newScore,
              date: rescored,
            })
          : tr("证书为本站原始签发（原 {old} 分）；该报告已按新检测规则重评为 {new} 分", {
              old: oldScore,
              new: newScore,
            })
        : tr("证书为本站原始签发；该报告已按新检测规则重评，请以本页最新分数为准");
    return (
      <section
        className="provenance-banner is-superseded"
        role="status"
        aria-live="polite"
        data-provenance="superseded"
      >
        <span className="provenance-icon is-round" aria-hidden="true">
          <Icon name="refresh" width="20" height="20" />
        </span>
        <div className="provenance-copy">
          <strong>{tr("chanshui.dev 原始签发证书 · 报告已按新规则重评")}</strong>
          <p>{detail}</p>
          <div className="provenance-meta">
            {data.cert_no ? (
              <span className="provenance-pill is-pill">
                <i>{tr("证书编号")}</i>
                <code>{data.cert_no}</code>
              </span>
            ) : null}
            {issued ? (
              <span className="provenance-pill is-pill">
                <i>{tr("签发时间")}</i>
                <b>{issued}</b>
              </span>
            ) : null}
            {oldScore !== null && newScore !== null ? (
              <span className="provenance-pill is-pill" data-score-shift="1">
                <i>{tr("分数变化")}</i>
                <b>
                  {oldScore} → {newScore}
                </b>
              </span>
            ) : null}
            {data.original_scoring_version && data.scoring_version ? (
              <span className="provenance-pill is-pill">
                <i>{tr("评分规则")}</i>
                <code>
                  {data.original_scoring_version} → {data.scoring_version}
                </code>
              </span>
            ) : null}
            {data.sig ? (
              <span className="provenance-pill is-pill">
                <i>{tr("防伪签章")}</i>
                <code>{data.sig}</code>
              </span>
            ) : null}
          </div>
        </div>
      </section>
    );
  }
  if (state === "tampered") {
    return (
      <section
        className="provenance-banner is-tampered"
        role="alert"
        data-provenance="tampered"
      >
        <span className="provenance-icon is-round" aria-hidden="true">
          <Icon name="ban" width="20" height="20" />
        </span>
        <div className="provenance-copy">
          <strong>{tr("溯源签名不匹配 · 证书可能已被篡改")}</strong>
          <p>{tr("二维码签名与 chanshui.dev 官方记录不符，请以本页在线数据为准")}</p>
          <div className="provenance-meta">
            {data?.cert_no ? (
              <span className="provenance-pill is-pill">
                <i>{tr("官方编号")}</i>
                <code>{data.cert_no}</code>
              </span>
            ) : null}
            {verifySig ? (
              <span className="provenance-pill is-pill">
                <i>{tr("扫码签章")}</i>
                <code>{verifySig.slice(0, 24)}</code>
              </span>
            ) : null}
          </div>
        </div>
      </section>
    );
  }
  return (
    <section
      className="provenance-banner is-error"
      role="status"
      aria-live="polite"
      data-provenance="error"
    >
      <span className="provenance-icon is-round" aria-hidden="true">
        <Icon name="info" width="20" height="20" />
      </span>
      <div className="provenance-copy">
        <strong>{tr("暂无法完成在线验签")}</strong>
        <p>{error ? translateError(error, tr) : tr("未能连接到官方验签服务，请稍后刷新重试")}</p>
      </div>
    </section>
  );
}

export default function ReportStage({
  label = "正在读取报告",
}: {
  label?: string;
}) {
  const { t } = useI18n();
  const text = t(label);
  return (
    <section className="report-stage" role="status" aria-live="polite" aria-label={text}>
      <div className="report-stage-hero">
        <div className="stage-status">
          <i className="stage-spin is-round" aria-hidden="true" />
          <span>{text}</span>
        </div>
        <h2 className="stage-title">{t("全站检测报告")}</h2>
        <div className="stage-track is-pill" aria-hidden="true"><i /></div>
        <div className="stage-emblem is-round" aria-hidden="true">
          <svg className="stage-emblem-svg" viewBox="0 0 132 132" aria-hidden="true">
            <circle className="stage-emblem-ring" cx="66" cy="66" r="60" fill="none" strokeWidth="1.25" />
            <circle
              className="stage-emblem-orbit"
              cx="66"
              cy="66"
              r="49"
              fill="none"
              strokeWidth="1.25"
              strokeLinecap="round"
              strokeDasharray="6 6"
            />
          </svg>
          <span>?</span>
        </div>
      </div>
      <div className="stage-grid" aria-hidden="true">
        {["模型指纹归因", "注入大小", "推理表现", "接口完整性"].map((key, index) => (
          <article className="stage-card" key={key}>
            <header><span>{t(key)}</span><small>0{index + 1}</small></header>
            <b />
            <i />
          </article>
        ))}
      </div>
    </section>
  );
}
