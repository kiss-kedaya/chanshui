"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import Icon, { IconName } from "@/components/Icon";
import { useI18n } from "@/lib/i18n";
import {
  AccentId,
  ResolvedThemeMode,
  THEMES,
  THEME_STORAGE_KEY,
  ThemeModePref,
  parseAccent,
  parseModePref,
  resolveThemeMode,
} from "@/lib/themes";

type ThemeState = {
  accent: AccentId;
  modePref: ThemeModePref;
  resolvedMode: ResolvedThemeMode;
};

const MODE_OPTIONS: ReadonlyArray<{
  id: ThemeModePref;
  labelKey: string;
  icon: IconName;
}> = [
  { id: "light", labelKey: "日间", icon: "sun" },
  { id: "dark", labelKey: "夜间", icon: "moon" },
  { id: "system", labelKey: "自动", icon: "monitor" },
];

export function nextThemeSwatchIndex(
  current: number,
  key: string,
  total: number,
  cols = 2,
): number {
  if (total <= 0) return -1;
  switch (key) {
    case "ArrowRight":
      return (current + 1) % total;
    case "ArrowLeft":
      return (current - 1 + total) % total;
    case "ArrowDown":
      return (current + cols) % total;
    case "ArrowUp":
      return (current - cols + total) % total;
    case "Home":
      return 0;
    case "End":
      return total - 1;
    default:
      return current;
  }
}

function prefersSystemDark(): boolean {
  return Boolean(
    typeof window !== "undefined" &&
      window.matchMedia?.("(prefers-color-scheme: dark)").matches,
  );
}

function supportsFineHover(): boolean {
  return Boolean(
    typeof window !== "undefined" &&
      window.matchMedia?.("(hover: hover) and (pointer: fine)").matches,
  );
}

function applyDocumentTheme(
  accent: AccentId,
  modePref: ThemeModePref,
  resolvedMode: ResolvedThemeMode,
) {
  const el = document.documentElement;
  el.dataset.accent = accent;
  el.dataset.mode = resolvedMode;
  el.dataset.modePref = modePref;
  el.style.colorScheme = resolvedMode;
}

export default function ThemeMenu() {
  const { t: tr } = useI18n();
  const [theme, setTheme] = useState<ThemeState>({
    accent: "mono",
    modePref: "system",
    resolvedMode: "light",
  });
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const swatchRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const modeRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const committedRef = useRef<ThemeState>(theme);
  committedRef.current = theme;

  const restoreCommittedAccent = useCallback(() => {
    const el = document.documentElement;
    if (el.dataset.accent !== committedRef.current.accent) {
      el.dataset.accent = committedRef.current.accent;
    }
  }, []);

  const closeMenu = useCallback(
    (returnFocus = false) => {
      restoreCommittedAccent();
      setOpen(false);
      if (returnFocus) button.current?.focus();
    },
    [restoreCommittedAccent],
  );

  useEffect(() => {
    const el = document.documentElement;
    const mql = window.matchMedia?.("(prefers-color-scheme: dark)");
    const isDark = Boolean(mql?.matches);
    const initialAccent = parseAccent(el.dataset.accent);
    const initialPref = parseModePref(el.dataset.modePref ?? el.dataset.mode);
    const initialResolved =
      el.dataset.mode === "dark" || el.dataset.mode === "light"
        ? el.dataset.mode
        : resolveThemeMode(initialPref, isDark);

    const nextInitial: ThemeState = {
      accent: initialAccent,
      modePref: initialPref,
      resolvedMode: initialResolved,
    };
    committedRef.current = nextInitial;
    setTheme(nextInitial);

    const onPointerDown = (e: PointerEvent) => {
      if (!root.current?.contains(e.target as Node)) {
        restoreCommittedAccent();
        setOpen(false);
      }
    };

    const onSchemeChange = (e: MediaQueryListEvent) => {
      if (committedRef.current.modePref !== "system") return;
      const resolved: ResolvedThemeMode = e.matches ? "dark" : "light";
      const updated: ThemeState = {
        ...committedRef.current,
        resolvedMode: resolved,
      };
      committedRef.current = updated;
      setTheme(updated);
      applyDocumentTheme(updated.accent, updated.modePref, updated.resolvedMode);
    };

    const onStorage = (e: StorageEvent) => {
      if (e.key !== THEME_STORAGE_KEY) return;
      try {
        const parsed = JSON.parse(e.newValue || "{}");
        const accent = parseAccent(parsed.accent);
        const modePref = parseModePref(parsed.mode);
        const resolvedMode = resolveThemeMode(modePref, prefersSystemDark());
        const updated: ThemeState = { accent, modePref, resolvedMode };
        committedRef.current = updated;
        setTheme(updated);
        applyDocumentTheme(accent, modePref, resolvedMode);
      } catch {}
    };

    document.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("storage", onStorage);
    if (mql) {
      if (typeof mql.addEventListener === "function") {
        mql.addEventListener("change", onSchemeChange);
      } else if (typeof mql.addListener === "function") {
        mql.addListener(onSchemeChange);
      }
    }
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("storage", onStorage);
      if (mql) {
        if (typeof mql.removeEventListener === "function") {
          mql.removeEventListener("change", onSchemeChange);
        } else if (typeof mql.removeListener === "function") {
          mql.removeListener(onSchemeChange);
        }
      }
    };
  }, [restoreCommittedAccent]);

  function commit(nextAccent: AccentId, nextModePref: ThemeModePref) {
    const resolvedMode = resolveThemeMode(nextModePref, prefersSystemDark());
    const next: ThemeState = {
      accent: nextAccent,
      modePref: nextModePref,
      resolvedMode,
    };
    committedRef.current = next;
    setTheme(next);
    applyDocumentTheme(nextAccent, nextModePref, resolvedMode);
    try {
      localStorage.setItem(
        THEME_STORAGE_KEY,
        JSON.stringify({ accent: nextAccent, mode: nextModePref }),
      );
    } catch {}
  }

  return (
    <div
      className="theme-menu"
      ref={root}
      onKeyDown={(e) => {
        if (e.key === "Escape") {
          closeMenu(true);
        }
      }}
    >
      <button
        ref={button}
        className="theme-trigger"
        type="button"
        aria-expanded={open}
        aria-controls="theme-options"
        aria-label={tr("切换主题样式")}
        title={tr("切换主题样式")}
        onClick={() => {
          if (open) closeMenu(false);
          else setOpen(true);
        }}
      >
        <span
          className={"theme-dot theme-dot-" + theme.accent}
          aria-hidden="true"
        />
        <span className="tool-label">{tr("外观")}</span>
        <Icon name="chevron" width="12" height="12" />
      </button>
      {open && (
        <div id="theme-options" className="theme-popover">
          <span className="theme-label">{tr("明暗")}</span>
          <div
            className="theme-mode-seg"
            role="radiogroup"
            aria-label={tr("明暗")}
          >
            {MODE_OPTIONS.map((opt, idx) => {
              const checked = theme.modePref === opt.id;
              return (
                <button
                  key={opt.id}
                  ref={(el) => {
                    modeRefs.current[idx] = el;
                  }}
                  type="button"
                  role="radio"
                  aria-checked={checked}
                  tabIndex={checked ? 0 : -1}
                  className={checked ? "is-selected" : undefined}
                  onClick={() => commit(theme.accent, opt.id)}
                  onKeyDown={(e) => {
                    const nextIdx = nextThemeSwatchIndex(
                      idx,
                      e.key,
                      MODE_OPTIONS.length,
                      1,
                    );
                    if (nextIdx !== idx && nextIdx >= 0) {
                      e.preventDefault();
                      const nextOpt = MODE_OPTIONS[nextIdx];
                      commit(theme.accent, nextOpt.id);
                      modeRefs.current[nextIdx]?.focus();
                    }
                  }}
                >
                  <Icon name={opt.icon} width="14" height="14" />
                  <span>{tr(opt.labelKey)}</span>
                </button>
              );
            })}
          </div>
          <span className="theme-label">{tr("配色")}</span>
          <div
            className="theme-swatches"
            role="radiogroup"
            aria-label={tr("配色")}
            onPointerLeave={restoreCommittedAccent}
          >
            {THEMES.map((item, idx) => {
              const selected = theme.accent === item.id;
              const [surfaceBg, heroBg, accentColor] =
                theme.resolvedMode === "dark"
                  ? item.swatchDark
                  : item.swatchLight;
              return (
                <button
                  key={item.id}
                  ref={(el) => {
                    swatchRefs.current[idx] = el;
                  }}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  tabIndex={selected ? 0 : -1}
                  data-accent-option={item.id}
                  className={
                    "theme-swatch-card" + (selected ? " is-selected" : "")
                  }
                  onPointerEnter={() => {
                    if (supportsFineHover()) {
                      document.documentElement.dataset.accent = item.id;
                    }
                  }}
                  onClick={() => commit(item.id, theme.modePref)}
                  onKeyDown={(e) => {
                    const nextIdx = nextThemeSwatchIndex(
                      idx,
                      e.key,
                      THEMES.length,
                      2,
                    );
                    if (nextIdx !== idx && nextIdx >= 0) {
                      e.preventDefault();
                      const nextItem = THEMES[nextIdx];
                      commit(nextItem.id, theme.modePref);
                      swatchRefs.current[nextIdx]?.focus();
                    }
                  }}
                >
                  <span
                    className="theme-swatch-preview"
                    style={{ background: surfaceBg }}
                    aria-hidden="true"
                  >
                    <i
                      className="theme-swatch-rail"
                      style={{ background: heroBg }}
                    />
                    <i
                      className="theme-swatch-dot"
                      style={{ background: accentColor }}
                    />
                  </span>
                  <span className="theme-swatch-name">{tr(item.labelKey)}</span>
                  {selected && (
                    <Icon
                      name="check"
                      width="13"
                      height="13"
                      className="theme-swatch-check"
                    />
                  )}
                </button>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
