"use client";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import Icon from "@/components/Icon";
import { CertMeta, DetectVerdict, reportBadgeURL } from "@/lib/api";
import {
  buildBattleReportMarkdown,
  CertificateInput,
  copyCertificatePNG,
  downloadCertificatePNG,
  renderCertificateCanvas,
} from "@/lib/certificate-export";
import { renderQRSVG } from "@/lib/qr";
import { reportPath, resolveFingerprintState } from "@/lib/report-view";
import { formatLocaleDate, useI18n } from "@/lib/i18n";

export interface ReportShareProps {
  id: string;
  expiresAt?: number;
  model?: string;
  createdAt?: string;
  verdict?: DetectVerdict | null;
  cert?: CertMeta | null;
  siteAlias?: string;
  onSiteAliasChange?: (next: string) => void;
  onExportJSON?: () => void;
  verifyParam?: string;
  aborted?: boolean;
  modalOpen?: boolean;
  onModalOpenChange?: (open: boolean) => void;
}

function currentDocumentTheme(): "light" | "dark" {
  if (typeof document === "undefined") return "light";
  return document.documentElement.dataset.mode === "dark" ? "dark" : "light";
}

function currentDocumentAccent(): string | undefined {
  if (typeof document === "undefined") return undefined;
  return document.documentElement.dataset.accent || undefined;
}

function fallbackVerifyUrl(id: string, cert?: CertMeta | null): string {
  if (cert?.verify_url) return cert.verify_url;
  const sig = cert?.sig ? `&verify=${encodeURIComponent(cert.sig)}` : "";
  return `https://chanshui.dev/history?id=${encodeURIComponent(id)}${sig}`;
}

export default function ReportShare({
  id,
  expiresAt,
  model,
  createdAt,
  verdict,
  cert,
  siteAlias = "",
  onSiteAliasChange,
  onExportJSON,
  verifyParam,
  aborted = false,
  modalOpen,
  onModalOpenChange,
}: ReportShareProps) {
  const { t: tr, lang, locale } = useI18n();
  const [message, setMessage] = useState("");
  const [manual, setManual] = useState("");
  const [copiedKey, setCopiedKey] = useState<"id" | "link" | "md" | "badge" | "img" | null>(null);
  const [internalModalOpen, setInternalModalOpen] = useState(false);
  const [certTheme, setCertTheme] = useState<"light" | "dark">("light");
  const [certAccent, setCertAccent] = useState<string | undefined>(undefined);
  const [certBusy, setCertBusy] = useState(false);
  const [previewUrl, setPreviewUrl] = useState("");
  const [previewError, setPreviewError] = useState("");
  const [editingAlias, setEditingAlias] = useState(false);
  const [aliasDraft, setAliasDraft] = useState(siteAlias);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const isModalOpen = modalOpen ?? internalModalOpen;
  const setModalOpen = useCallback(
    (next: boolean) => {
      if (onModalOpenChange) onModalOpenChange(next);
      else setInternalModalOpen(next);
    },
    [onModalOpenChange],
  );

  useEffect(() => {
    setAliasDraft(siteAlias);
  }, [siteAlias]);

  useEffect(() => {
    return () => {
      if (timerRef.current) clearTimeout(timerRef.current);
    };
  }, []);

  const canExportCert = Boolean(verdict && model && !aborted);
  const verifyUrl = useMemo(() => fallbackVerifyUrl(id, cert), [id, cert]);
  const shortCertNo = useMemo(() => {
    if (cert?.cert_no) return cert.cert_no;
    const hex = id.replace(/[^a-f0-9]/gi, "").slice(0, 8).toUpperCase();
    return hex ? `CS-${hex}` : "";
  }, [cert?.cert_no, id]);

  const buildCertInput = useCallback(
    (themeOverride?: "light" | "dark", accentOverride?: string): CertificateInput | null => {
      if (!verdict || !model) return null;
      const fp = resolveFingerprintState(model, verdict.fingerprint);
      const resolvedCert: CertMeta | undefined = cert
        ? cert
        : {
            cert_no: "",
            sig: "",
            verify_url: `https://chanshui.dev/history?id=${encodeURIComponent(id)}`,
            issued_at: createdAt,
            expires_at: expiresAt,
            issuer: "chanshui.dev",
          };
      return {
        reportId: id,
        model,
        createdAt,
        verdict,
        fp,
        cert: resolvedCert,
        siteAlias: siteAlias.trim() || undefined,
        theme: themeOverride ?? currentDocumentTheme(),
        accent: accentOverride ?? currentDocumentAccent(),
        lang,
        tr,
      };
    },
    [verdict, model, cert, id, createdAt, expiresAt, siteAlias, lang, tr],
  );

  const flashStatus = useCallback(
    (msg: string, key: "id" | "link" | "md" | "badge" | "img" | null = null) => {
      setManual("");
      setMessage(msg);
      setCopiedKey(key);
      if (timerRef.current) clearTimeout(timerRef.current);
      timerRef.current = setTimeout(() => setCopiedKey(null), 1800);
    },
    [],
  );

  useEffect(() => {
    if (!isModalOpen) return;
    setCertTheme(currentDocumentTheme());
    setCertAccent(currentDocumentAccent());
    if (typeof document === "undefined" || typeof MutationObserver === "undefined") return;
    const observer = new MutationObserver(() => {
      setCertAccent(currentDocumentAccent());
    });
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-accent"],
    });
    return () => observer.disconnect();
  }, [isModalOpen]);

  useEffect(() => {
    if (!isModalOpen || !canExportCert) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setModalOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [isModalOpen, canExportCert, setModalOpen]);

  useEffect(() => {
    if (!isModalOpen || !canExportCert) return;
    const input = buildCertInput(certTheme, certAccent);
    if (!input) return;
    setPreviewError("");
    try {
      const canvas = renderCertificateCanvas(input);
      setPreviewUrl(canvas.toDataURL("image/png"));
    } catch (err) {
      setPreviewUrl("");
      setPreviewError((err as Error)?.message || tr("证书渲染失败"));
    }
  }, [isModalOpen, canExportCert, certTheme, certAccent, buildCertInput, tr]);

  const qrSvg = useMemo(() => {
    if (!isModalOpen || !canExportCert) return "";
    try {
      return renderQRSVG(verifyUrl, 88, { dark: "#111418", light: "#FFFFFF", quietModules: 3 });
    } catch {
      return "";
    }
  }, [isModalOpen, canExportCert, verifyUrl]);

  async function copy(link: boolean) {
    const text = link
      ? new URL(reportPath(id), window.location.origin).href
      : id;
    try {
      await navigator.clipboard.writeText(text);
      flashStatus(link ? tr("报告链接已复制") : tr("检测 ID 已复制"), link ? "link" : "id");
    } catch {
      setManual(text);
      setCopiedKey(null);
      setMessage(tr("剪贴板不可用，可在下方选中复制"));
    }
  }

  async function handleDownloadPNG(themeOverride?: "light" | "dark") {
    const input = buildCertInput(themeOverride);
    if (!input) return;
    setCertBusy(true);
    try {
      await downloadCertificatePNG(input);
      flashStatus(tr("高清鉴定证书 PNG 已开始下载"));
    } catch {
      setMessage(tr("证书生成失败，请重试"));
    } finally {
      setCertBusy(false);
    }
  }

  async function handleCopyPNG(themeOverride?: "light" | "dark") {
    const input = buildCertInput(themeOverride);
    if (!input) return;
    setCertBusy(true);
    try {
      const ok = await copyCertificatePNG(input);
      if (ok) {
        flashStatus(tr("证书图片已复制到剪贴板"), "img");
      } else {
        setMessage(tr("当前浏览器不支持复制图片，请点击下载高清 PNG"));
      }
    } finally {
      setCertBusy(false);
    }
  }

  async function handleCopyBattleMD() {
    const input = buildCertInput();
    if (!input) return;
    const md = buildBattleReportMarkdown(input);
    try {
      await navigator.clipboard.writeText(md);
      flashStatus(tr("论坛战报 Markdown 已复制"), "md");
    } catch {
      setManual(md);
      setCopiedKey(null);
      setMessage(tr("剪贴板不可用，可在下方选中复制"));
    }
  }

  async function handleCopyBadgeSVG() {
    const origin = typeof window !== "undefined" ? window.location.origin : "https://chanshui.dev";
    const rel = reportBadgeURL(id);
    const badgeAbs = rel.startsWith("http") ? rel : `${origin}${rel}`;
    const snippet = `[![chanshui.dev](${badgeAbs})](${verifyUrl})`;
    try {
      await navigator.clipboard.writeText(snippet);
      flashStatus(tr("验真徽章 SVG Markdown 已复制"), "badge");
    } catch {
      setManual(snippet);
      setCopiedKey(null);
      setMessage(tr("剪贴板不可用，可在下方选中复制"));
    }
  }

  function saveAlias() {
    const clean = aliasDraft.trim().slice(0, 40);
    onSiteAliasChange?.(clean);
    setEditingAlias(false);
    flashStatus(clean ? tr("已保存站点备注") : tr("已清除站点备注"));
  }

  const badgeSrc = reportBadgeURL(id);

  return (
    <div className="report-share">
      <div className="report-identity">
        <span>Job ID</span>
        <code>{id}</code>
        {expiresAt != null && expiresAt > 0 && (
          <small className="muted">
            {tr("有效至 {time}", {
              time: formatLocaleDate(expiresAt * 1000, locale, {
                month: "2-digit",
                day: "2-digit",
                hour: "2-digit",
                minute: "2-digit",
              }),
            })}
          </small>
        )}
        {canExportCert && !verifyParam && shortCertNo ? (
          <span className="cert-provenance-chip is-pill" title={verifyUrl}>
            <Icon name="shield" width="13" height="13" />
            <code>{shortCertNo}</code>
            <span>{tr("扫码/分享可溯源验真（30 天有效）")}</span>
          </span>
        ) : null}
        {onSiteAliasChange && !editingAlias ? (
          <button
            type="button"
            className={"site-alias-pill is-pill" + (siteAlias ? " is-set" : "")}
            onClick={() => setEditingAlias(true)}
            title={tr("仅保存在本机浏览器，同步显示在历史列表与鉴定证书上")}
          >
            <Icon name="spark" width="12" height="12" />
            <span>{siteAlias || tr("备注站点名")}</span>
          </button>
        ) : null}
        {onSiteAliasChange && editingAlias ? (
          <span className="site-alias-editor">
            <input
              type="text"
              value={aliasDraft}
              maxLength={40}
              aria-label={tr("备注站点名")}
              placeholder={tr("例如：A站-主线 / 官方1P")}
              onChange={(e) => setAliasDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  saveAlias();
                } else if (e.key === "Escape") {
                  setAliasDraft(siteAlias);
                  setEditingAlias(false);
                }
              }}
              autoFocus
            />
            <button type="button" className="btn-primary" onClick={saveAlias}>
              {tr("保存")}
            </button>
            <button
              type="button"
              className="btn-secondary"
              onClick={() => {
                setAliasDraft(siteAlias);
                setEditingAlias(false);
              }}
            >
              {tr("取消")}
            </button>
          </span>
        ) : null}
      </div>
      <div className="report-share-buttons">
        {canExportCert && (
          <>
            <button
              type="button"
              className="btn-primary report-cert-primary"
              disabled={certBusy}
              onClick={() => handleDownloadPNG()}
            >
              <Icon name="shield" width="15" height="15" />
              <span>{certBusy ? tr("生成中…") : tr("导出鉴定证书 (PNG)")}</span>
            </button>
            <button
              type="button"
              className="btn-secondary"
              onClick={() => setModalOpen(true)}
            >
              <Icon name="eye" width="15" height="15" />
              <span>{tr("预览/下载鉴定证书")}</span>
            </button>
          </>
        )}
        <button
          type="button"
          className="btn-secondary"
          aria-label={tr("复制 ID")}
          title={tr("复制 ID")}
          onClick={() => copy(false)}
        >
          <Icon name={copiedKey === "id" ? "check" : "copy"} width="15" height="15" />
          <span>{tr("复制 ID")}</span>
        </button>
        <button
          type="button"
          className="btn-secondary"
          aria-label={tr("复制报告链接")}
          title={tr("复制报告链接")}
          onClick={() => copy(true)}
        >
          <Icon name={copiedKey === "link" ? "check" : "link"} width="15" height="15" />
          <span>{tr("复制链接")}</span>
        </button>
        {canExportCert && (
          <button
            type="button"
            className="btn-secondary report-copy-md"
            aria-label={tr("复制战报 MD")}
            title={tr("复制战报 MD")}
            onClick={handleCopyBattleMD}
          >
            <Icon name={copiedKey === "md" ? "check" : "copy"} width="15" height="15" />
            <span>{copiedKey === "md" ? tr("已复制战报") : tr("复制战报 MD")}</span>
          </button>
        )}
        {onExportJSON && (
          <button
            type="button"
            className="btn-secondary report-export-json"
            aria-label={tr("导出报告")}
            title={tr("导出报告")}
            onClick={onExportJSON}
          >
            <Icon name="fileText" width="15" height="15" />
            <span>{tr("导出 JSON")}</span>
          </button>
        )}
      </div>
      <p
        className="report-share-status"
        data-visible={message ? "true" : "false"}
        role="status"
        aria-live="polite"
      >
        {message || "\u00A0"}
      </p>
      {manual && (
        <input
          aria-label={tr("手动复制内容")}
          readOnly
          value={manual}
          onFocus={(e) => e.target.select()}
        />
      )}
      {isModalOpen && canExportCert && (
        <div
          className="cert-modal-backdrop"
          role="presentation"
          onClick={(e) => {
            if (e.target === e.currentTarget) setModalOpen(false);
          }}
        >
          <div
            className="cert-modal"
            role="dialog"
            aria-modal="true"
            aria-labelledby="cert-modal-title"
          >
            <div className="cert-modal-head">
              <div>
                <h2 id="cert-modal-title">{tr("官方鉴定证书预览")}</h2>
                <p className="muted">
                  {shortCertNo ? `${shortCertNo} · ` : ""}
                  {tr("2× 高清 PNG，内置防伪签章与可扫码溯源二维码")}
                </p>
              </div>
              <div className="cert-modal-head-controls">
                <div className="cert-theme-toggle" role="group" aria-label={tr("证书配色")}>
                  <button
                    type="button"
                    aria-pressed={certTheme === "light"}
                    onClick={() => setCertTheme("light")}
                  >
                    <Icon name="sun" width="13" height="13" />
                    <span>{tr("浅色")}</span>
                  </button>
                  <button
                    type="button"
                    aria-pressed={certTheme === "dark"}
                    onClick={() => setCertTheme("dark")}
                  >
                    <Icon name="moon" width="13" height="13" />
                    <span>{tr("深色")}</span>
                  </button>
                </div>
                <button
                  type="button"
                  className="cert-modal-close"
                  aria-label={tr("关闭")}
                  onClick={() => setModalOpen(false)}
                >
                  <Icon name="close" width="16" height="16" />
                </button>
              </div>
            </div>

            <div className="cert-modal-preview">
              {previewError ? (
                <p className="cert-preview-error">{previewError}</p>
              ) : previewUrl ? (
                <img
                  src={previewUrl}
                  alt={tr("官方鉴定证书预览")}
                  className="cert-preview-img"
                />
              ) : (
                <div className="cert-preview-loading">{tr("正在渲染高清证书…")}</div>
              )}
            </div>

            <div className="cert-modal-provenance">
              {qrSvg ? (
                <div
                  className="cert-modal-qr"
                  aria-label={tr("溯源核验二维码")}
                  dangerouslySetInnerHTML={{ __html: qrSvg }}
                />
              ) : null}
              <div className="cert-modal-prov-info">
                <div className="cert-modal-prov-row">
                  <span>{tr("核验链接")}</span>
                  <code>{verifyUrl}</code>
                </div>
                <div className="cert-modal-prov-row">
                  <span>{tr("实时验真徽章")}</span>
                  <img
                    src={badgeSrc}
                    alt="chanshui.dev badge"
                    className="cert-badge-preview"
                    height={20}
                  />
                </div>
              </div>
            </div>

            <div className="cert-modal-actions">
              <button
                type="button"
                className="btn-primary"
                disabled={certBusy}
                onClick={() => handleDownloadPNG(certTheme)}
              >
                <Icon name="shield" width="15" height="15" />
                <span>{tr("下载高清 PNG")}</span>
              </button>
              <button
                type="button"
                className="btn-secondary"
                disabled={certBusy}
                onClick={() => handleCopyPNG(certTheme)}
              >
                <Icon name={copiedKey === "img" ? "check" : "copy"} width="15" height="15" />
                <span>{tr("复制证书图片")}</span>
              </button>
              <button
                type="button"
                className="btn-secondary"
                onClick={handleCopyBattleMD}
              >
                <Icon name={copiedKey === "md" ? "check" : "fileText"} width="15" height="15" />
                <span>{tr("复制论坛战报 MD")}</span>
              </button>
              <button
                type="button"
                className="btn-secondary"
                onClick={handleCopyBadgeSVG}
              >
                <Icon name={copiedKey === "badge" ? "check" : "link"} width="15" height="15" />
                <span>{tr("复制验真徽章 SVG")}</span>
              </button>
              {onExportJSON && (
                <button
                  type="button"
                  className="btn-secondary"
                  onClick={onExportJSON}
                >
                  <Icon name="fileText" width="15" height="15" />
                  <span>{tr("导出 JSON")}</span>
                </button>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
