"use client";
import { useI18n } from "@/lib/i18n";
export default function ResultSkeleton({
  label,
  active = true,
}: {
  label: string;
  active?: boolean;
}) {
  const { t } = useI18n();
  if (!active) {
    return (
      <div className="result-skeleton is-empty">
        <p className="muted">{t(label)}</p>
      </div>
    );
  }
  return (
    <div className="result-skeleton" aria-busy="true">
      <span className="skeleton-line skeleton-value" aria-hidden="true" />
      <span className="skeleton-line" aria-hidden="true" />
      <span className="skeleton-line skeleton-short" aria-hidden="true" />
      <p className="muted">{t(label)}</p>
    </div>
  );
}
