export const THEME_STORAGE_KEY = "chanshui-theme";

export const ACCENT_IDS = [
  "mono",
  "cobalt",
  "mint",
  "orange",
  "brass",
  "fjord",
  "rosewood",
  "indigo",
] as const;

export type AccentId = (typeof ACCENT_IDS)[number];
export type ResolvedThemeMode = "light" | "dark";
export type ThemeModePref = ResolvedThemeMode | "system";

export type ThemeOption = {
  id: AccentId;
  labelKey: string;
  /** [workbench surface, dark sidebar/hero rail, accent] */
  swatchLight: readonly [string, string, string];
  swatchDark: readonly [string, string, string];
};

export const THEMES: readonly ThemeOption[] = [
  {
    id: "mono",
    labelKey: "玄墨灰",
    swatchLight: ["#f1f2f4", "#101115", "#18191f"],
    swatchDark: ["#191c22", "#08090b", "#e4e6ec"],
  },
  {
    id: "cobalt",
    labelKey: "钴蓝仪",
    swatchLight: ["#f0f3f8", "#0d1422", "#1c54b8"],
    swatchDark: ["#161e2d", "#070b12", "#76abff"],
  },
  {
    id: "mint",
    labelKey: "青瓷绿",
    swatchLight: ["#f0f4f3", "#0e1a19", "#0e6e64"],
    swatchDark: ["#152220", "#070d0c", "#5ecbb9"],
  },
  {
    id: "orange",
    labelKey: "赤陶橙",
    swatchLight: ["#f5f2ed", "#14100e", "#a63d16"],
    swatchDark: ["#1d1917", "#0a0807", "#ef9464"],
  },
  {
    id: "brass",
    labelKey: "宣纸金",
    swatchLight: ["#f4f1e8", "#12100b", "#7c530e"],
    swatchDark: ["#1c1a14", "#090806", "#deb862"],
  },
  {
    id: "fjord",
    labelKey: "冰川青",
    swatchLight: ["#eff4f6", "#0d1820", "#0f6482"],
    swatchDark: ["#142129", "#070c10", "#66c2e0"],
  },
  {
    id: "rosewood",
    labelKey: "绯檀红",
    swatchLight: ["#f5f1f2", "#140d10", "#9e2954"],
    swatchDark: ["#1f171b", "#0b0709", "#eb88ab"],
  },
  {
    id: "indigo",
    labelKey: "黛青靛",
    swatchLight: ["#f1f2f7", "#0e1221", "#384699"],
    swatchDark: ["#171c2b", "#080a10", "#91a2f0"],
  },
];

const ACCENT_SET: ReadonlySet<string> = new Set(ACCENT_IDS);

export function parseAccent(raw?: string | null): AccentId {
  return raw && ACCENT_SET.has(raw) ? (raw as AccentId) : "mono";
}

export function parseModePref(raw?: string | null): ThemeModePref {
  if (raw === "light" || raw === "dark" || raw === "system") return raw;
  return "system";
}

export function resolveThemeMode(
  pref: ThemeModePref,
  prefersDark: boolean,
): ResolvedThemeMode {
  if (pref === "light" || pref === "dark") return pref;
  return prefersDark ? "dark" : "light";
}

export const THEME_PRE_PAINT_SNIPPET =
  `var d=document.documentElement,t=JSON.parse(localStorage.getItem('${THEME_STORAGE_KEY}')||'{}'),A=${JSON.stringify(ACCENT_IDS)},a=A.indexOf(t.accent)>=0?t.accent:'mono',p=t.mode==='light'||t.mode==='dark'||t.mode==='system'?t.mode:'system',m=p==='system'?(window.matchMedia&&window.matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light'):p;d.dataset.accent=a;d.dataset.mode=m;d.dataset.modePref=p;d.style.colorScheme=m`;
