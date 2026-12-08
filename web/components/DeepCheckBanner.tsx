"use client";
import { useEffect, useState } from "react";
import { usePathname, useRouter } from "next/navigation";
import Icon from "@/components/Icon";
import { useI18n } from "@/lib/i18n";

const DISMISS_KEY = "chanshui-deep-banner-v105";

export default function DeepCheckBanner() {
  const { t } = useI18n();
  const pathname = usePathname() || "/";
  const router = useRouter();
  const [dismissed, setDismissed] = useState(false);

  useEffect(() => {
    try {
      if (sessionStorage.getItem(DISMISS_KEY) === "1") {
        setDismissed(true);
      }
    } catch {}
  }, []);

  if (dismissed) return null;

  const handleTry = () => {
    if (pathname === "/") {
      window.dispatchEvent(new CustomEvent("chanshui:activate-claude-deep"));
      return;
    }
    router.push("/?try=claude-deep");
  };

  const handleDismiss = () => {
    setDismissed(true);
    try {
      sessionStorage.setItem(DISMISS_KEY, "1");
    } catch {}
  };

  return (
    <div className="deep-banner-wrap" role="region" aria-label={t("深度体检已更新提示")}>
      <div className="deep-banner">
        <span className="deep-banner-badge" aria-hidden="true">
          <Icon name="spark" width="11" height="11" />
          <span>NEW</span>
        </span>
        <p
          className="deep-banner-text"
          title={t("Claude 深度体检已升级：新增同容器 tool_use 1..355 劫持、精确模回绕/块旋转反作弊，复签通道零误杀")}
        >
          {t("Claude 深度体检已升级：新增同容器 tool_use 1..355 劫持、精确模回绕/块旋转反作弊，复签通道零误杀")}
        </p>
        <button type="button" className="deep-banner-cta" onClick={handleTry}>
          <span>{t("立即体验")}</span>
          <Icon name="arrow" width="13" height="13" />
        </button>
        <button
          type="button"
          className="deep-banner-close"
          onClick={handleDismiss}
          aria-label={t("关闭提示")}
        >
          <Icon name="close" width="13" height="13" />
        </button>
      </div>
    </div>
  );
}
