"use client";
import { KeyboardEvent, TouchEvent, useEffect, useMemo, useRef, useState } from "react";
import Link from "next/link";
import ErrorFold from "@/components/ErrorFold";
import Hint from "@/components/Hint";
import Icon from "@/components/Icon";
import ResultSkeleton from "@/components/ResultSkeleton";
import {
  getReportPelican,
  PelicanGalleryResponse,
  PelicanKLineBinding,
  PelicanSlide,
  PelicanVerdict,
} from "@/lib/api";
import { translateError } from "@/lib/error-i18n";
import { formatLocaleDate, formatLocaleNumber, useI18n } from "@/lib/i18n";
import { reportPath } from "@/lib/report-view";

type Translator = (source: string, vars?: Record<string, string | number>) => string;

interface DeckSlide {
  key: string;
  role: "mine" | "best" | "peer";
  isBest: boolean;
  isSameModel: boolean;
  slide: PelicanSlide;
}

function bindingBadge(
  binding: PelicanKLineBinding | null | undefined,
  tr: Translator,
): { text: string; tone: "good" | "warn" | "bad" | "muted" } {
  if (!binding) return { text: tr("待核验"), tone: "muted" };
  switch (binding.status) {
    case "integrated":
      return { text: tr("K 线融合通过"), tone: "good" };
    case "integrated_model_sum":
      return { text: tr("沿用前轮 K 线数字"), tone: "good" };
    case "corrected":
      return { text: tr("修正并融入真值"), tone: "good" };
    case "dynamic_integrated":
      return { text: tr("动态编号融合通过"), tone: "good" };
    case "caption_only":
      return { text: tr("仅文字说明标注"), tone: "warn" };
    case "missing":
      return {
        text: binding.mode === "dynamic_code" ? tr("未融入动态编号") : tr("未融合 K 线结果"),
        tone: "warn",
      };
    default:
      return { text: tr("待核验"), tone: "muted" };
  }
}

const CODE_SIM_DISPLAY_THRESHOLD = 90;

export function pelicanTruncatedText(stopReason: string | undefined, tr: Translator): string {
  const reason = (stopReason || "").trim().slice(0, 40);
  return reason ? tr("输出被截断（{reason}）", { reason }) : tr("输出被截断");
}

function hasHighCodeSim(value?: number | null): value is number {
  return typeof value === "number" && Number.isFinite(value) && value > CODE_SIM_DISPLAY_THRESHOLD;
}

function fmtSim(value?: number | null): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return "—";
  const pct = Math.max(0, Math.min(100, value));
  return Math.round(pct) + "%";
}

function fmtKB(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes)) return "0 KB";
  return (bytes / 1024).toFixed(1) + " KB";
}

export function stepPelicanSlideIndex(
  current: number,
  length: number,
  delta: 1 | -1,
  compareMode: boolean,
): number {
  if (length <= 1) return 0;
  if (compareMode) {
    const peerCount = length - 1;
    const peerOffset = current >= 1 && current < length ? current - 1 : 0;
    return 1 + ((peerOffset + delta + peerCount) % peerCount);
  }
  const clamped = Math.max(0, Math.min(length - 1, current));
  return (clamped + delta + length) % length;
}

function buildSlides(gallery: PelicanGalleryResponse | null): DeckSlide[] {
  if (!gallery || !gallery.mine) return [];
  const out: DeckSlide[] = [
    {
      key: "mine-" + gallery.mine.report_id,
      role: "mine",
      isBest: false,
      isSameModel: true,
      slide: gallery.mine,
    },
  ];
  const seen = new Set<string>([gallery.mine.report_id]);
  if (gallery.best_match && hasHighCodeSim(gallery.best_match.similarity) && !seen.has(gallery.best_match.report_id)) {
    seen.add(gallery.best_match.report_id);
    out.push({
      key: "best-" + gallery.best_match.report_id,
      role: "best",
      isBest: true,
      isSameModel: Boolean(gallery.best_match.same_model),
      slide: gallery.best_match,
    });
  }
  for (const peer of gallery.peers || []) {
    if (!peer || seen.has(peer.report_id)) continue;
    seen.add(peer.report_id);
    out.push({
      key: "peer-" + peer.report_id,
      role: "peer",
      isBest: false,
      isSameModel: true,
      slide: peer,
    });
  }
  return out;
}

export default function PelicanDeck({
  reportId,
  model,
  pelican,
  loading = false,
  initialGallery = null,
}: {
  reportId?: string;
  model?: string;
  pelican?: PelicanVerdict | null;
  loading?: boolean;
  initialGallery?: PelicanGalleryResponse | null;
}) {
  const { t: tr, lang, locale } = useI18n();
  const [gallery, setGallery] = useState<PelicanGalleryResponse | null>(initialGallery);
  const [galleryLoading, setGalleryLoading] = useState(false);
  const [galleryErr, setGalleryErr] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const [compareMode, setCompareMode] = useState(false);
  const [replayNonce, setReplayNonce] = useState(0);
  const [lightboxOpen, setLightboxOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const touchStartX = useRef<number | null>(null);
  const touchStartY = useRef<number | null>(null);
  const filmstripRef = useRef<HTMLDivElement | null>(null);
  const thumbRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const hasNavigatedRef = useRef(false);
  const prevReportIdRef = useRef<string | undefined>(reportId);

  const canFetchGallery = Boolean(reportId && pelican?.has_svg && !initialGallery);
  const fetchRevision = `${reportId ?? ""}:${pelican?.html_bytes ?? 0}:${pelican?.ms ?? 0}:${loading ? "1" : "0"}`;
  const loadedRevisionRef = useRef<string>("");

  useEffect(() => {
    if (prevReportIdRef.current !== reportId) {
      prevReportIdRef.current = reportId;
      loadedRevisionRef.current = "";
      if (!initialGallery) {
        setGallery(null);
        setGalleryErr("");
      }
      setActiveIndex(0);
      setCompareMode(false);
      setLightboxOpen(false);
    }
  }, [reportId, initialGallery]);

  useEffect(() => {
    if (initialGallery) {
      setGallery(initialGallery);
      loadedRevisionRef.current = fetchRevision;
      return;
    }
    if (!canFetchGallery || !reportId) return;
    if (loadedRevisionRef.current === fetchRevision) return;
    const ac = new AbortController();
    const isInitialLoad = !gallery || gallery.report_id !== reportId;
    if (isInitialLoad) {
      setGalleryLoading(true);
      setGalleryErr("");
    }
    getReportPelican(reportId, ac.signal)
      .then((data) => {
        if (!ac.signal.aborted) {
          loadedRevisionRef.current = fetchRevision;
          setGallery(data);
          setGalleryErr("");
          if (isInitialLoad) setActiveIndex(0);
        }
      })
      .catch((err: unknown) => {
        if (ac.signal.aborted) return;
        const msg = err instanceof Error ? err.message : String(err);
        if (isInitialLoad) setGalleryErr(msg);
      })
      .finally(() => {
        if (!ac.signal.aborted && isInitialLoad) setGalleryLoading(false);
      });
    return () => ac.abort();
  }, [canFetchGallery, fetchRevision, gallery, initialGallery, reportId]);

  const slides = useMemo(() => buildSlides(gallery), [gallery]);
  const safeIndex = slides.length > 0 ? Math.min(activeIndex, slides.length - 1) : 0;
  const activeSlide = slides[safeIndex] ?? null;
  const mineSlide = slides[0] ?? null;
  const comparePeer = useMemo(() => {
    if (slides.length <= 1) return null;
    if (safeIndex > 0) return slides[safeIndex];
    return slides[1];
  }, [slides, safeIndex]);
  const toolbarSlide = compareMode && comparePeer ? comparePeer : activeSlide;
  const toolbarIndex = compareMode && comparePeer ? (safeIndex > 0 ? safeIndex : 1) : safeIndex;
  const isSplitStage = Boolean(compareMode && mineSlide && comparePeer);
  const liveBestMatch = gallery
    ? hasHighCodeSim(gallery.best_match?.similarity)
      ? gallery.best_match
      : null
    : hasHighCodeSim(pelican?.best_match?.similarity)
      ? pelican?.best_match
      : null;

  useEffect(() => {
    if (!hasNavigatedRef.current) return;
    const strip = filmstripRef.current;
    const el = thumbRefs.current[toolbarIndex];
    if (!strip || !el) return;
    const left = el.offsetLeft;
    const right = left + el.offsetWidth;
    if (left < strip.scrollLeft) {
      strip.scrollLeft = left;
    } else if (right > strip.scrollLeft + strip.clientWidth) {
      strip.scrollLeft = right - strip.clientWidth;
    }
  }, [toolbarIndex]);

  useEffect(() => {
    if (!lightboxOpen) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        setLightboxOpen(false);
      } else if (e.key === "ArrowLeft" && slides.length > 1) {
        hasNavigatedRef.current = true;
        setActiveIndex((prev) => stepPelicanSlideIndex(prev, slides.length, -1, false));
      } else if (e.key === "ArrowRight" && slides.length > 1) {
        hasNavigatedRef.current = true;
        setActiveIndex((prev) => stepPelicanSlideIndex(prev, slides.length, 1, false));
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [lightboxOpen, slides.length]);

  const fmtInt = (n: number) => formatLocaleNumber(n, lang, { maximumFractionDigits: 0 });
  const goPrev = () => {
    if (slides.length <= 1) return;
    hasNavigatedRef.current = true;
    setActiveIndex((prev) => stepPelicanSlideIndex(prev, slides.length, -1, compareMode && !lightboxOpen));
  };
  const goNext = () => {
    if (slides.length <= 1) return;
    hasNavigatedRef.current = true;
    setActiveIndex((prev) => stepPelicanSlideIndex(prev, slides.length, 1, compareMode && !lightboxOpen));
  };

  const handleStageKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === "ArrowLeft") {
      e.preventDefault();
      goPrev();
    } else if (e.key === "ArrowRight") {
      e.preventDefault();
      goNext();
    }
  };

  const handleTouchStart = (e: TouchEvent<HTMLDivElement>) => {
    if (e.touches.length !== 1) return;
    touchStartX.current = e.touches[0].clientX;
    touchStartY.current = e.touches[0].clientY;
  };

  const handleTouchEnd = (e: TouchEvent<HTMLDivElement>) => {
    if (touchStartX.current === null || touchStartY.current === null || e.changedTouches.length !== 1) return;
    const dx = e.changedTouches[0].clientX - touchStartX.current;
    const dy = e.changedTouches[0].clientY - touchStartY.current;
    touchStartX.current = null;
    touchStartY.current = null;
    if (Math.abs(dx) >= 40 && Math.abs(dx) > Math.abs(dy) * 1.2) {
      if (dx < 0) goNext();
      else goPrev();
    }
  };

  const handleCopyHTML = () => {
    const html = toolbarSlide?.slide.html;
    if (!html || typeof navigator === "undefined" || !navigator.clipboard) return;
    navigator.clipboard.writeText(html).then(
      () => {
        setCopied(true);
        setTimeout(() => setCopied(false), 1800);
      },
      () => {},
    );
  };

  const isBlocked = pelican?.status === "blocked";
  const badge = isBlocked
    ? { text: tr("已拦截"), tone: "bad" as const }
    : bindingBadge(pelican?.kline_binding, tr);
  const jevFlags = pelican?.jev_flags ?? [];
  const promptElements = pelican?.prompt_elements ?? gallery?.mine?.prompt_elements ?? [];
  const truncatedText = pelican?.truncated ? pelicanTruncatedText(pelican.stop_reason, tr) : "";
  const sameModelCount = gallery?.same_model_total ?? pelican?.same_model_count ?? 0;
  const klineDisplay = (() => {
    const kb = pelican?.kline_binding;
    if (!kb) return "—";
    if (kb.status === "integrated_model_sum" && kb.vision_answer && kb.expected && kb.vision_answer !== kb.expected) {
      return `${kb.vision_answer} / ${kb.expected}`;
    }
    return kb.expected || kb.vision_answer || "—";
  })();

  return (
    <section id="card-pelican" className="result-card pelican-card">
      <div className="rc-head">
        <div className="rc-title">
          <h3>{tr("鹈鹕画图")}</h3>
          <Hint
            label={tr("鹈鹕画图")}
            text={tr(
              "复用前序 K 线识图多轮上下文并随机抽取 5 项视觉指定元素，要求模型生成内联 SVG 鹈鹕骑自行车循环动画并将收盘价总和以车牌/车篮等物件融入画面，防特调/JEV 静态回放；仅纯源码 Winnowing 相似度 >90% 时展示代码相似匹配（暂不计入总分）。",
            )}
          />
        </div>
        {pelican && !pelican.error && (pelican.has_svg || isBlocked || truncatedText) && (
          <div className="pelican-head-badges">
            {(pelican.has_svg || isBlocked) && (
              <span className={"pelican-pill is-" + badge.tone}>{badge.text}</span>
            )}
            {truncatedText && (
              <span className="pelican-pill is-warn is-truncated" data-truncated="1" title={truncatedText}>
                {truncatedText}
              </span>
            )}
            {liveBestMatch && (
              <span className="pelican-pill is-accent">
                {tr("最高相似 {sim}", { sim: fmtSim(liveBestMatch.similarity) })}
              </span>
            )}
          </div>
        )}
      </div>

      {!pelican ? (
        <ResultSkeleton label={loading ? tr("鹈鹕骑车 SVG 动画绘制中…") : tr("暂无结果")} />
      ) : pelican.error ? (
        <ErrorFold text={pelican.error} />
      ) : !pelican.has_svg ? (
        <div className="pelican-empty-state">
          <div className="metric-line">
            <strong className={isBlocked ? "bad" : "warn"}>
              {isBlocked ? tr("已拦截") : tr("未生成有效内联 SVG")}
            </strong>
            <span>{pelican.ms ? `${fmtInt(pelican.ms)} ms` : "—"}</span>
          </div>
          {pelican.note && <p className="muted">{translateError(pelican.note, tr)}</p>}
        </div>
      ) : (
        <div className="pelican-deck">
          {/* PPT Toolbar */}
          <div className="pelican-toolbar">
            <div className="pelican-slide-meta">
              {slides.length > 0 && (
                <div className="pelican-counter-group">
                  {isSplitStage && slides.length > 2 && (
                    <button
                      type="button"
                      className="pelican-inline-nav-btn"
                      onClick={goPrev}
                      aria-label={tr("上一张鹈鹕作品")}
                    >
                      <Icon name="chevron" width="13" height="13" className="pelican-chevron-left" />
                    </button>
                  )}
                  <span className="pelican-counter" aria-live="polite">
                    {toolbarIndex + 1} / {slides.length}
                  </span>
                  {isSplitStage && slides.length > 2 && (
                    <button
                      type="button"
                      className="pelican-inline-nav-btn"
                      onClick={goNext}
                      aria-label={tr("下一张鹈鹕作品")}
                    >
                      <Icon name="chevron" width="13" height="13" />
                    </button>
                  )}
                </div>
              )}
              {toolbarSlide && (
                <>
                  <span className={"pelican-role-tag is-" + toolbarSlide.role}>
                    {toolbarSlide.role === "mine"
                      ? tr("本次生成")
                      : toolbarSlide.isBest
                        ? tr("最相似匹配")
                        : tr("同模型作品")}
                  </span>
                  {toolbarSlide.isBest && (
                    <span className={"pelican-role-tag " + (toolbarSlide.isSameModel ? "is-peer" : "is-cross")}>
                      {toolbarSlide.isSameModel ? tr("同模型") : tr("跨模型")}
                    </span>
                  )}
                  <strong className="pelican-slide-model" title={toolbarSlide.slide.model}>
                    {toolbarSlide.slide.model || model}
                  </strong>
                  {toolbarSlide.role !== "mine" && toolbarSlide.slide.truncated && (
                    <span className="pelican-pill is-warn is-truncated" data-truncated="1">
                      {pelicanTruncatedText(toolbarSlide.slide.stop_reason, tr)}
                    </span>
                  )}
                  {hasHighCodeSim(toolbarSlide.slide.similarity) && (
                    <span className="pelican-sim-chip">
                      {tr("相似度 {sim}", { sim: fmtSim(toolbarSlide.slide.similarity) })}
                    </span>
                  )}
                  {typeof toolbarSlide.slide.score === "number" && (
                    <span className="score-chip">{toolbarSlide.slide.score}</span>
                  )}
                  {toolbarSlide.role !== "mine" && (
                    <Link
                      href={reportPath(toolbarSlide.slide.report_id)}
                      className="pelican-peer-link"
                      title={tr("查看该历史报告")}
                    >
                      <span>{tr("原报告")}</span>
                      <Icon name="arrow" width="12" height="12" />
                    </Link>
                  )}
                </>
              )}
            </div>

            <div className="pelican-actions">
              {slides.length > 1 && (
                <div className="pelican-mode-seg" role="group" aria-label={tr("视图模式")}>
                  <button
                    type="button"
                    className={"pelican-tool-btn" + (!compareMode ? " is-active" : "")}
                    aria-pressed={!compareMode}
                    onClick={() => setCompareMode(false)}
                  >
                    {tr("单帧")}
                  </button>
                  <button
                    type="button"
                    className={"pelican-tool-btn" + (compareMode ? " is-active" : "")}
                    aria-pressed={compareMode}
                    onClick={() => {
                      setCompareMode(true);
                      if (activeIndex === 0 && slides.length > 1) setActiveIndex(1);
                    }}
                  >
                    {tr("对照")}
                  </button>
                </div>
              )}
              <button
                type="button"
                className="pelican-tool-btn"
                onClick={() => setReplayNonce((n) => n + 1)}
                title={tr("重播动画")}
                aria-label={tr("重播动画")}
              >
                <Icon name="refresh" width="13" height="13" />
                <span>{tr("重播")}</span>
              </button>
              {activeSlide && (
                <button
                  type="button"
                  className="pelican-tool-btn"
                  onClick={() => setLightboxOpen(true)}
                  title={tr("全屏预览")}
                  aria-label={tr("全屏预览")}
                >
                  <Icon name="scan" width="13" height="13" />
                  <span>{tr("放大")}</span>
                </button>
              )}
            </div>
          </div>

          {/* PPT Stage */}
          <div
            className={"pelican-stage" + (compareMode && comparePeer ? " is-split" : "")}
            tabIndex={0}
            role="region"
            aria-label={tr("鹈鹕动画相册")}
            onKeyDown={handleStageKeyDown}
            onTouchStart={handleTouchStart}
            onTouchEnd={handleTouchEnd}
          >
            {(galleryLoading || (canFetchGallery && !galleryErr)) && slides.length === 0 ? (
              <div className="pelican-stage-placeholder">
                <ResultSkeleton label={tr("正在加载沙箱画框与全站相似作品…")} />
              </div>
            ) : galleryErr && slides.length === 0 ? (
              <div className="pelican-stage-placeholder">
                <ErrorFold text={galleryErr} />
              </div>
            ) : compareMode && mineSlide && comparePeer ? (
              <div className="pelican-split-grid">
                <figure className="pelican-pane">
                  <figcaption className="pelican-pane-cap">
                    <span className="pelican-role-tag is-mine">{tr("本次生成")}</span>
                    <span>{mineSlide.slide.model}</span>
                  </figcaption>
                  <div className="pelican-frame-box">
                    <iframe
                      key={`mine-${mineSlide.slide.report_id}-${replayNonce}`}
                      className="pelican-iframe"
                      sandbox="allow-scripts"
                      referrerPolicy="no-referrer"
                      loading="lazy"
                      title={tr("本次生成的鹈鹕骑自行车动画")}
                      srcDoc={mineSlide.slide.html}
                    />
                  </div>
                </figure>
                <figure className="pelican-pane">
                  <figcaption className="pelican-pane-cap">
                    <span className={"pelican-role-tag is-" + comparePeer.role}>
                      {comparePeer.isBest ? tr("最相似匹配") : tr("同模型作品")}
                    </span>
                    <span>{comparePeer.slide.model}</span>
                    {hasHighCodeSim(comparePeer.slide.similarity) && (
                      <b className="pelican-sim-chip">{fmtSim(comparePeer.slide.similarity)}</b>
                    )}
                  </figcaption>
                  <div className="pelican-frame-box">
                    <iframe
                      key={`peer-${comparePeer.slide.report_id}-${replayNonce}`}
                      className="pelican-iframe"
                      sandbox="allow-scripts"
                      referrerPolicy="no-referrer"
                      loading="lazy"
                      title={tr("历史相似鹈鹕骑自行车动画")}
                      srcDoc={comparePeer.slide.html}
                    />
                  </div>
                </figure>
              </div>
            ) : activeSlide ? (
              <div className="pelican-frame-box is-single">
                <iframe
                  key={`single-${activeSlide.slide.report_id}-${replayNonce}`}
                  className="pelican-iframe"
                  sandbox="allow-scripts"
                  referrerPolicy="no-referrer"
                  loading="lazy"
                  title={
                    activeSlide.role === "mine"
                      ? tr("本次生成的鹈鹕骑自行车动画")
                      : tr("历史相似鹈鹕骑自行车动画")
                  }
                  srcDoc={activeSlide.slide.html}
                />
              </div>
            ) : (
              <div className="pelican-stage-placeholder">
                <p className="muted">{tr("当前页面尚未绑定报告 ID，保存后可查看实时沙箱动画与相似图集。")}</p>
              </div>
            )}

            {slides.length > 1 && !isSplitStage && (
              <>
                <button
                  type="button"
                  className="pelican-nav-btn is-prev"
                  onClick={goPrev}
                  aria-label={tr("上一张鹈鹕作品")}
                >
                  <Icon name="chevron" width="16" height="16" className="pelican-chevron-left" />
                </button>
                <button
                  type="button"
                  className="pelican-nav-btn is-next"
                  onClick={goNext}
                  aria-label={tr("下一张鹈鹕作品")}
                >
                  <Icon name="chevron" width="16" height="16" />
                </button>
              </>
            )}
          </div>

          {/* Horizontal Scroll-Snap Filmstrip */}
          {slides.length > 1 ? (
            <div ref={filmstripRef} className="pelican-filmstrip" role="tablist" aria-label={tr("鹈鹕图集胶片条")}>
              {slides.map((item, idx) => {
                const selected = idx === toolbarIndex;
                const pal = (item.slide.palette || []).slice(0, 5);
                return (
                  <button
                    key={item.key}
                    ref={(el) => {
                      thumbRefs.current[idx] = el;
                    }}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    className={"pelican-thumb" + (selected ? " is-active" : "")}
                    onClick={() => {
                      hasNavigatedRef.current = true;
                      if (idx === 0 && compareMode) {
                        setCompareMode(false);
                      }
                      setActiveIndex(idx);
                    }}
                  >
                    <div className="pelican-palette-bar" aria-hidden="true">
                      {pal.length > 0 ? (
                        pal.map((hex, cIdx) => (
                          <span key={cIdx} style={{ backgroundColor: hex }} />
                        ))
                      ) : (
                        <span className="is-fallback" />
                      )}
                    </div>
                    <div className="pelican-thumb-row">
                      <span className={"pelican-role-dot is-" + item.role}>
                        {item.role === "mine"
                          ? tr("本次")
                          : item.isBest
                            ? tr("最相似")
                            : tr("同模型")}
                      </span>
                      {hasHighCodeSim(item.slide.similarity) ? (
                        <b className="pelican-thumb-sim">{fmtSim(item.slide.similarity)}</b>
                      ) : (
                        <b className="pelican-thumb-sim">{item.slide.has_animation ? "SVG+" : "SVG"}</b>
                      )}
                    </div>
                    <span className="pelican-thumb-model" title={item.slide.model}>
                      {item.slide.model}
                    </span>
                    <span className="pelican-thumb-sub">
                      {typeof item.slide.score === "number"
                        ? tr("{n} 分", { n: item.slide.score })
                        : item.slide.created_at
                          ? formatLocaleDate(item.slide.created_at, locale)
                          : "—"}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : (
            !galleryLoading &&
            slides.length === 1 && (
              <p className="pelican-peer-hint muted">
                {tr("暂无其他公开鹈鹕样本可供对比，后续同模型及全站公开报告将自动聚合到此相册中。")}
              </p>
            )
          )}

          {/* Randomized Scene Prompt Elements */}
          {promptElements.length > 0 && (
            <div className="pelican-elements" role="note" aria-label={tr("本次随机指定元素")}>
              <span className="pelican-elements-title">{tr("随机指定元素")}</span>
              <div className="pelican-elements-list">
                {promptElements.map((el, idx) => (
                  <span key={`${el.category}-${idx}`} className="pelican-el-chip">
                    <i>{tr(el.category)}</i>
                    <b>{tr(el.label)}</b>
                  </span>
                ))}
              </div>
            </div>
          )}

          {/* Compact Diagnostics & Anti-JEV Bar */}
          <div className="pelican-diag">
            <span className="pelican-diag-chip">
              <i>{pelican.kline_binding?.mode === "dynamic_code" ? tr("动态编号") : tr("K 线总和")}</i>
              <b>{klineDisplay}</b>
            </span>
            <span className="pelican-diag-chip">
              <i>{tr("SVG 图元")}</i>
              <b>{fmtInt(pelican.element_count)}</b>
            </span>
            <span className="pelican-diag-chip">
              <i>{tr("代码体积")}</i>
              <b>{fmtKB(pelican.html_bytes)}</b>
            </span>
            <span className="pelican-diag-chip">
              <i>{tr("动画")}</i>
              <b>{pelican.has_animation ? tr("已检测") : tr("静态")}</b>
            </span>
            <span className="pelican-diag-chip">
              <i>{tr("耗时")}</i>
              <b>{pelican.ms ? `${fmtInt(pelican.ms)} ms` : "—"}</b>
            </span>
            <span className="pelican-diag-chip">
              <i>{tr("同模型收录")}</i>
              <b>{fmtInt(sameModelCount)}</b>
            </span>
          </div>

          {jevFlags.length > 0 && (
            <div className="pelican-jev-list" role="note" aria-label={tr("反特调与 JEV 诊断")}>
              {jevFlags.map((flag, i) => (
                <div
                  key={`${flag.code}-${i}`}
                  className={"pelican-jev-item is-" + (flag.severity === "confirmed" ? "bad" : "warn")}
                >
                  <strong>{tr(flag.title)}</strong>
                  <span>{translateError(flag.detail, tr)}</span>
                </div>
              ))}
            </div>
          )}

          {toolbarSlide?.slide.html && (
            <details className="fold pelican-source-fold">
              <summary>{tr("查看沙箱 HTML 源码")}</summary>
              <div className="pelican-source-actions">
                <button type="button" className="pelican-tool-btn" onClick={handleCopyHTML}>
                  <Icon name={copied ? "check" : "copy"} width="13" height="13" />
                  <span>{copied ? tr("已复制") : tr("复制 HTML")}</span>
                </button>
              </div>
              <pre>{toolbarSlide.slide.html}</pre>
            </details>
          )}
        </div>
      )}

      {/* Lightbox Fullscreen Modal */}
      {lightboxOpen && activeSlide && (
        <div
          className="pelican-lightbox-backdrop"
          role="dialog"
          aria-modal="true"
          aria-label={tr("鹈鹕动画全屏预览")}
          onClick={(e) => {
            if (e.target === e.currentTarget) setLightboxOpen(false);
          }}
        >
          <div className="pelican-lightbox">
            <div className="pelican-lightbox-head">
              <div className="pelican-slide-meta">
                <span className="pelican-counter">
                  {safeIndex + 1} / {slides.length}
                </span>
                <span className={"pelican-role-tag is-" + activeSlide.role}>
                  {activeSlide.role === "mine"
                    ? tr("本次生成")
                    : activeSlide.isBest
                      ? tr("最相似匹配")
                      : tr("同模型作品")}
                </span>
                <strong>{activeSlide.slide.model}</strong>
                {hasHighCodeSim(activeSlide.slide.similarity) && (
                  <span className="pelican-sim-chip">
                    {tr("相似度 {sim}", { sim: fmtSim(activeSlide.slide.similarity) })}
                  </span>
                )}
              </div>
              <div className="pelican-actions">
                <button
                  type="button"
                  className="pelican-tool-btn"
                  onClick={() => setReplayNonce((n) => n + 1)}
                >
                  <Icon name="refresh" width="14" height="14" />
                  <span>{tr("重播")}</span>
                </button>
                <button
                  type="button"
                  className="pelican-lightbox-close"
                  onClick={() => setLightboxOpen(false)}
                  aria-label={tr("关闭")}
                >
                  <Icon name="close" width="16" height="16" />
                </button>
              </div>
            </div>
            <div className="pelican-lightbox-stage">
              <iframe
                key={`lb-${activeSlide.slide.report_id}-${replayNonce}`}
                className="pelican-iframe"
                sandbox="allow-scripts"
                referrerPolicy="no-referrer"
                title={tr("鹈鹕骑自行车动画全屏预览")}
                srcDoc={activeSlide.slide.html}
              />
              {slides.length > 1 && (
                <>
                  <button
                    type="button"
                    className="pelican-nav-btn is-prev"
                    onClick={goPrev}
                    aria-label={tr("上一张鹈鹕作品")}
                  >
                    <Icon name="chevron" width="18" height="18" className="pelican-chevron-left" />
                  </button>
                  <button
                    type="button"
                    className="pelican-nav-btn is-next"
                    onClick={goNext}
                    aria-label={tr("下一张鹈鹕作品")}
                  >
                    <Icon name="chevron" width="18" height="18" />
                  </button>
                </>
              )}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
