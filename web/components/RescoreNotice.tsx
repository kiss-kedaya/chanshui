"use client";
import Icon from "@/components/Icon";
import type { RescoreInfo } from "@/lib/api";
import { formatLocaleDate, useI18n } from "@/lib/i18n";
import { RescoreSignalItem, summarizeRescore } from "@/lib/provenance";

type Translator = (source: string, vars?: Record<string, string | number>) => string;

function SignalList({
  items,
  heading,
  tone,
  tr,
}: {
  items: RescoreSignalItem[];
  heading: string;
  tone: "added" | "removed";
  tr: Translator;
}) {
  if (items.length === 0) return null;
  return (
    <div className="sh-rescore-group" data-tone={tone}>
      <span className="sh-rescore-group-title">{heading}</span>
      <ul className="sh-rescore-list">
        {items.map((item) => (
          <li key={item.code} title={item.code}>
            {item.known ? tr(item.label) : <code>{item.code}</code>}
          </li>
        ))}
      </ul>
    </div>
  );
}

// Small, neutral notice next to the score when the report was re-evaluated
// under newer detection rules. Native <details> keeps it keyboard-accessible
// and SSR-safe without extra state.
export default function RescoreNotice({ rescore }: { rescore?: RescoreInfo | null }) {
  const { t: tr, locale } = useI18n();
  const info = summarizeRescore(rescore);
  if (!info) return null;
  const date = info.at
    ? formatLocaleDate(info.at, locale, { year: "numeric", month: "2-digit", day: "2-digit" })
    : "";
  const direction = info.delta > 0 ? "up" : info.delta < 0 ? "down" : "flat";
  const noChange = info.added.length === 0 && info.removed.length === 0;
  return (
    <details className="sh-rescore" data-rescore-mode={info.mode} data-direction={direction}>
      <summary className="sh-rescore-summary">
        <Icon name="refresh" width="13" height="13" className="sh-rescore-icon" />
        <span className="sh-rescore-label">
          {tr("已按新规则重评：{from}→{to}", { from: info.from, to: info.to })}
        </span>
        {date ? <time className="sh-rescore-date" dateTime={info.at}>{date}</time> : null}
        <Icon name="chevron" width="12" height="12" className="sh-rescore-chevron" />
      </summary>
      <div className="sh-rescore-body">
        <p className="sh-rescore-note">
          {info.mode === "full"
            ? tr("全量重评：按新评分规则重新计算全部板块。")
            : tr("反作弊重评：仅按新规则重判作假信号，其余板块沿用原始检测数据。")}
        </p>
        {info.fromVersion || info.toVersion ? (
          <p className="sh-rescore-version">
            <span>{tr("评分规则")}</span>
            <code>
              {info.fromVersion || "—"} → {info.toVersion || "—"}
            </code>
          </p>
        ) : null}
        <SignalList
          items={info.added}
          heading={tr("新增命中信号（{n}）", { n: info.added.length })}
          tone="added"
          tr={tr}
        />
        <SignalList
          items={info.removed}
          heading={tr("撤销信号（{n}）", { n: info.removed.length })}
          tone="removed"
          tr={tr}
        />
        {noChange ? <p className="sh-rescore-note">{tr("作假信号无变化")}</p> : null}
      </div>
    </details>
  );
}
