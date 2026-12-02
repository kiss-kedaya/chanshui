"use client";
import Icon from "@/components/Icon";
import { useI18n } from "@/lib/i18n";

export const ISSUES_URL = "https://github.com/kiss-kedaya/chanshui/issues";

export default function Feedback() {
  const { t: tr } = useI18n();
  return (
    <a
      href={ISSUES_URL}
      target="_blank"
      rel="noopener noreferrer"
      className="feedback-trigger"
      aria-label={tr("提交反馈")}
      title={tr("前往 GitHub Issues 提交反馈")}
    >
      <Icon name="feedback" />
      <span>{tr("提交反馈")}</span>
      <Icon name="arrow" />
    </a>
  );
}
