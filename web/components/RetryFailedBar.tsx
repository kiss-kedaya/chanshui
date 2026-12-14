"use client";
import { useEffect, useState } from "react";
import { retryDetect } from "@/lib/api";
import { cleanApiKey } from "@/lib/input-clean";
import { forgetJobControl, getJobControl } from "@/lib/job-controls";
import { loadKey, setMemoryKey } from "@/lib/keyvault";
import { useI18n } from "@/lib/i18n";
import ErrorFold from "@/components/ErrorFold";
import Icon from "@/components/Icon";

export default function RetryFailedBar({
  reportId,
  failedCount,
  onRetried,
  placement = "banner",
}: {
  reportId: string;
  failedCount: number;
  onRetried: () => void;
  placement?: "banner" | "timeline";
}) {
  const { t: tr } = useI18n();
  const [token, setToken] = useState<string | null>(null);
  const [needKey, setNeedKey] = useState(false);
  const [keyInput, setKeyInput] = useState("");
  const [showKey, setShowKey] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    const control = reportId ? getJobControl(reportId) : null;
    setToken(control?.token ?? null);
    setNeedKey(false);
    setKeyInput("");
    setError("");
  }, [reportId, failedCount]);

  if (failedCount <= 0 || !token) return null;

  async function submitRetry(rawKey: string) {
    if (!token) return;
    const cleaned = cleanApiKey(rawKey).value;
    if (!cleaned) {
      setError(tr("请填写有效的 API Key"));
      return;
    }
    setBusy(true);
    setError("");
    try {
      await retryDetect(reportId, cleaned, token);
      setMemoryKey(cleaned);
      setNeedKey(false);
      setKeyInput("");
      onRetried();
    } catch (e) {
      const msg = (e as Error)?.message || tr("重试失败");
      if (/已过期|已超过|403|410/.test(msg)) {
        forgetJobControl(reportId);
        setToken(null);
      }
      setError(msg);
    } finally {
      setBusy(false);
    }
  }

  async function handleQuickRetry() {
    if (busy) return;
    setError("");
    const saved = await loadKey();
    const cleaned = cleanApiKey(saved).value;
    if (cleaned) {
      await submitRetry(cleaned);
      return;
    }
    setNeedKey(true);
  }

  return (
    <div
      className={"retry-failed-bar is-" + placement}
      role="region"
      aria-label={tr("只重试这个任务的失败项")}
    >
      <div className="retry-failed-main">
        <div className="retry-failed-copy">
          <strong>{tr("仅重试 {n} 个失败项", { n: failedCount })}</strong>
          <span className="muted">
            {tr("复用已完成结果，仅补跑请求失败的探针，避免整单重复消耗 token")}
          </span>
        </div>
        {!needKey && (
          <button
            type="button"
            className="btn-primary retry-failed-btn"
            disabled={busy}
            aria-busy={busy}
            onClick={() => void handleQuickRetry()}
          >
            <Icon
              name={busy ? "spinner" : "refresh"}
              width="14"
              height="14"
              className={busy ? "icon-spin" : ""}
            />
            <span>
              {busy
                ? tr("正在提交重试…")
                : tr("仅重试 {n} 个失败项", { n: failedCount })}
            </span>
          </button>
        )}
      </div>
      {needKey && (
        <form
          className="retry-key-form"
          onSubmit={(e) => {
            e.preventDefault();
            void submitRetry(keyInput);
          }}
        >
          <label className="sr-only" htmlFor={`retry-key-${placement}`}>
            API Key
          </label>
          <div className="retry-key-input-wrap">
            <input
              id={`retry-key-${placement}`}
              type={showKey ? "text" : "password"}
              value={keyInput}
              autoComplete="off"
              autoCapitalize="off"
              autoCorrect="off"
              spellCheck={false}
              disabled={busy}
              placeholder={tr("输入上游 API Key 以重试失败项")}
              onChange={(e) => setKeyInput(e.target.value)}
              onPaste={(e) => {
                const pasted = e.clipboardData?.getData("text") || "";
                const cleaned = cleanApiKey(pasted);
                if (cleaned.changed && cleaned.value) {
                  e.preventDefault();
                  setKeyInput(cleaned.value);
                }
              }}
              onBlur={() => {
                const cleaned = cleanApiKey(keyInput);
                if (cleaned.changed) setKeyInput(cleaned.value);
              }}
            />
            <button
              type="button"
              className="retry-key-eye"
              disabled={busy}
              aria-label={showKey ? tr("隐藏密钥") : tr("显示密钥")}
              onClick={() => setShowKey((v) => !v)}
            >
              <Icon name={showKey ? "eyeOff" : "eye"} width="14" height="14" />
            </button>
          </div>
          <button
            type="submit"
            className="btn-primary"
            disabled={busy || !keyInput.trim()}
          >
            {busy ? tr("正在提交重试…") : tr("开始重试")}
          </button>
          <button
            type="button"
            className="btn-secondary"
            disabled={busy}
            onClick={() => {
              setNeedKey(false);
              setError("");
            }}
          >
            {tr("取消")}
          </button>
        </form>
      )}
      {error && <ErrorFold text={error} compact />}
    </div>
  );
}
