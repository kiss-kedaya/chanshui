const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");
const appRequire = require("./app-require.cjs");

function loadComponent(relPath, mocks = {}) {
  const file = path.join(__dirname, "..", relPath);
  const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  const mod = { exports: {} };
  const scope = {
    exports: mod.exports,
    module: mod,
    require: (name) => mocks[name] || appRequire(name, path.dirname(file)),
  };
  vm.runInNewContext(compiled, scope, { filename: file });
  return mod.exports;
}

test("Hint computeHintPosition flips upward near viewport bottom and clamps horizontally", () => {
  const { computeHintPosition } = appRequire("@/components/Hint");

  const bottomEdge = computeHintPosition(
    { left: 340, right: 365, top: 760, bottom: 785, width: 25 },
    { width: 390, height: 844 },
    { width: 280, height: 120 },
  );
  assert.equal(bottomEdge.placement, "top");
  assert.ok(bottomEdge.top < 760);
  assert.ok(bottomEdge.left >= 8 && bottomEdge.left + 280 <= 382);

  const normalPos = computeHintPosition(
    { left: 10, right: 35, top: 80, bottom: 105, width: 25 },
    { width: 1440, height: 900 },
    { width: 280, height: 120 },
  );
  assert.equal(normalPos.placement, "bottom");
  assert.equal(normalPos.left, 8);
  assert.equal(normalPos.top, 113);
});

test("Hint nextHintVisibility pins on hover-then-click and toggles cleanly", () => {
  const { nextHintVisibility } = appRequire("@/components/Hint");

  // Desktop hover -> focus -> click upgrades to pinned instead of closing
  let s = { open: false, pinned: false };
  s = nextHintVisibility(s, "hover-enter", false);
  assert.deepEqual({ ...s }, { open: true, pinned: false });
  s = nextHintVisibility(s, "focus", false);
  assert.deepEqual({ ...s }, { open: true, pinned: false });
  s = nextHintVisibility(s, "click", false);
  assert.deepEqual({ ...s }, { open: true, pinned: true });

  // Mouse leaving after pinning keeps tooltip open
  s = nextHintVisibility(s, "hover-leave", false);
  assert.deepEqual({ ...s }, { open: true, pinned: true });

  // Second click closes pinned tooltip
  s = nextHintVisibility(s, "click", false);
  assert.deepEqual({ ...s }, { open: false, pinned: false });

  // Touch ignores synthetic hover/focus and toggles cleanly on click
  let touch = { open: false, pinned: false };
  touch = nextHintVisibility(touch, "hover-enter", true);
  assert.deepEqual({ ...touch }, { open: false, pinned: false });
  touch = nextHintVisibility(touch, "click", true);
  assert.deepEqual({ ...touch }, { open: true, pinned: true });
  touch = nextHintVisibility(touch, "click", true);
  assert.deepEqual({ ...touch }, { open: false, pinned: false });

  // Blur preserves pinned tooltips while closing unpinned ones; dismiss closes both
  assert.deepEqual(
    { ...nextHintVisibility({ open: true, pinned: true }, "blur", false) },
    { open: true, pinned: true },
  );
  assert.deepEqual(
    { ...nextHintVisibility({ open: true, pinned: false }, "blur", false) },
    { open: false, pinned: false },
  );
  const dismissed = nextHintVisibility({ open: true, pinned: true }, "dismiss", false);
  assert.deepEqual({ ...dismissed }, { open: false, pinned: false });

  const hintSrc = fs.readFileSync(path.join(__dirname, "../components/Hint.tsx"), "utf8");
  assert.match(hintSrc, /e\.preventDefault\(\)/);
  assert.match(hintSrc, /e\.stopPropagation\(\)/);
});

test("LanguageMenu uses valid listbox/option ARIA and nextOptionIndex wraps cleanly", () => {
  const { nextOptionIndex } = appRequire("@/components/LanguageMenu");
  assert.equal(nextOptionIndex(0, "ArrowDown", 6), 1);
  assert.equal(nextOptionIndex(5, "ArrowDown", 6), 0);
  assert.equal(nextOptionIndex(0, "ArrowUp", 6), 5);
  assert.equal(nextOptionIndex(3, "Home", 6), 0);
  assert.equal(nextOptionIndex(1, "End", 6), 5);

  const source = fs.readFileSync(path.join(__dirname, "../components/LanguageMenu.tsx"), "utf8");
  assert.match(source, /aria-haspopup="listbox"/);
  assert.match(source, /role="option"/);
  assert.match(source, /aria-selected=/);
  assert.doesNotMatch(source, /aria-pressed/);
});

test("ThemeMenu and themes.ts support all 8 accents, Light/Dark/System mode, pre-paint bootstrap, and radiogroup keyboard nav", () => {
  const {
    ACCENT_IDS,
    THEMES,
    parseAccent,
    parseModePref,
    resolveThemeMode,
    THEME_PRE_PAINT_SNIPPET,
  } = appRequire("@/lib/themes");
  const { default: ThemeMenu, nextThemeSwatchIndex } = appRequire("@/components/ThemeMenu");
  const { rows } = appRequire("@/lib/i18n-rows");

  assert.deepEqual(Array.from(ACCENT_IDS), [
    "mono",
    "cobalt",
    "mint",
    "orange",
    "brass",
    "fjord",
    "rosewood",
    "indigo",
  ]);
  assert.equal(THEMES.length, 8);
  for (const item of THEMES) {
    assert.equal(item.swatchLight.length, 3);
    assert.equal(item.swatchDark.length, 3);
    assert.equal(parseAccent(item.id), item.id);
  }
  assert.equal(parseAccent("unknown"), "mono");
  assert.equal(parseAccent(undefined), "mono");
  assert.equal(parseModePref("light"), "light");
  assert.equal(parseModePref("dark"), "dark");
  assert.equal(parseModePref("system"), "system");
  assert.equal(parseModePref("invalid"), "system");
  assert.equal(resolveThemeMode("system", true), "dark");
  assert.equal(resolveThemeMode("system", false), "light");
  assert.equal(resolveThemeMode("light", true), "light");

  // Verify pre-paint snippet handles defaults, legacy storage, all 8 accents, and system dark mode
  function runPrePaint(stored, prefersDark) {
    const dataset = {};
    const style = {};
    const sandbox = {
      document: { documentElement: { dataset, style } },
      localStorage: { getItem: () => stored },
      window: { matchMedia: () => ({ matches: prefersDark }) },
    };
    vm.runInNewContext(THEME_PRE_PAINT_SNIPPET, sandbox);
    return { dataset, style };
  }
  const sysDark = runPrePaint(null, true);
  assert.equal(sysDark.dataset.accent, "mono");
  assert.equal(sysDark.dataset.mode, "dark");
  assert.equal(sysDark.dataset.modePref, "system");
  assert.equal(sysDark.style.colorScheme, "dark");

  const legacyOrange = runPrePaint(JSON.stringify({ accent: "orange", mode: "dark" }), false);
  assert.equal(legacyOrange.dataset.accent, "orange");
  assert.equal(legacyOrange.dataset.mode, "dark");
  assert.equal(legacyOrange.dataset.modePref, "dark");

  const cobaltSys = runPrePaint(JSON.stringify({ accent: "cobalt", mode: "system" }), false);
  assert.equal(cobaltSys.dataset.accent, "cobalt");
  assert.equal(cobaltSys.dataset.mode, "light");
  assert.equal(cobaltSys.dataset.modePref, "system");

  const fallbackAccent = runPrePaint(JSON.stringify({ accent: "neon-purple", mode: "light" }), true);
  assert.equal(fallbackAccent.dataset.accent, "mono");
  assert.equal(fallbackAccent.dataset.mode, "light");

  // Verify 2-column radiogroup keyboard navigation wraps cleanly
  assert.equal(nextThemeSwatchIndex(0, "ArrowRight", 8, 2), 1);
  assert.equal(nextThemeSwatchIndex(0, "ArrowLeft", 8, 2), 7);
  assert.equal(nextThemeSwatchIndex(1, "ArrowDown", 8, 2), 3);
  assert.equal(nextThemeSwatchIndex(1, "ArrowUp", 8, 2), 7);
  assert.equal(nextThemeSwatchIndex(5, "Home", 8, 2), 0);
  assert.equal(nextThemeSwatchIndex(2, "End", 8, 2), 7);

  // Verify SSR trigger markup and source wiring
  const html = renderToStaticMarkup(React.createElement(ThemeMenu));
  assert.match(html, /class="theme-menu"/);
  assert.match(html, /class="theme-trigger"/);
  assert.match(html, /theme-dot-mono/);
  assert.match(html, /外观/);
  const source = fs.readFileSync(path.join(__dirname, "../components/ThemeMenu.tsx"), "utf8");
  assert.match(source, /pointerdown/);
  assert.match(source, /role="radiogroup"/);
  assert.match(source, /role="radio"/);
  assert.match(source, /aria-checked=/);
  assert.match(source, /prefers-color-scheme: dark/);
  assert.match(source, /addEventListener\("storage"/);
  assert.match(source, /"monitor"/);
  assert.match(source, /"自动"/);
  assert.match(source, /"日间"/);
  assert.match(source, /"夜间"/);

  // Verify all 8 new theme labels + 自动 + legacy fallback keys resolve across all 6 locales
  const rowMap = new Map(rows.map((r) => [r[0], r]));
  for (const key of [
    ...THEMES.map((item) => item.labelKey),
    "自动",
    "黑白灰",
    "暖橙",
    "薄荷绿",
  ]) {
    const row = rowMap.get(key);
    assert.ok(row, `Missing i18n row for theme key "${key}"`);
    assert.equal(row.length, 6);
    for (let i = 0; i < 6; i++) {
      assert.ok(typeof row[i] === "string" && row[i].length > 0);
    }
  }
});

test("Feedback links directly to GitHub Issues in a new tab", () => {
  const { default: Feedback, ISSUES_URL } = appRequire("@/components/Feedback");
  const html = renderToStaticMarkup(React.createElement(Feedback));
  assert.equal(ISSUES_URL, "https://github.com/kiss-kedaya/chanshui/issues");
  assert.match(html, /<a[^>]*href="https:\/\/github\.com\/kiss-kedaya\/chanshui\/issues"[^>]*class="feedback-trigger"/);
  assert.match(html, /target="_blank"/);
  assert.match(html, /rel="noopener noreferrer"/);
  assert.doesNotMatch(html, /class="feedback-dialog"/);
});

test("Sidebar helpers handle pending badges, active report matching, and scroll cue", () => {
  const {
    default: Sidebar,
    sidebarBadgeTone,
    isActiveReportItem,
    computeScrollCue,
  } = loadComponent("components/Sidebar.tsx", {
    "next/navigation": {
      usePathname: () => "/history",
      useSearchParams: () => new URLSearchParams("id=rpt-42"),
    },
    "next/link": {
      default: ({ href, children, ...props }) =>
        React.createElement("a", { href, ...props }, children),
    },
  });

  assert.equal(sidebarBadgeTone({ anticheat_detected: true, total_score: 95, iq_score: 95 }), " is-bad");
  assert.equal(sidebarBadgeTone({ anticheat_detected: false, total_score: null, iq_score: null }), " is-pending");
  assert.equal(sidebarBadgeTone({ anticheat_detected: false, total_score: 88, iq_score: 88 }), " is-ok");
  assert.equal(sidebarBadgeTone({ anticheat_detected: false, total_score: 65, iq_score: 65 }), " is-warn");
  assert.equal(sidebarBadgeTone({ anticheat_detected: false, total_score: 40, iq_score: 40 }), " is-bad");

  assert.equal(isActiveReportItem("/history", "rpt-42", { id: 1, report_id: "rpt-42" }), true);
  assert.equal(isActiveReportItem("/history", "1", { id: 1, report_id: "rpt-42" }), true);
  assert.equal(isActiveReportItem("/", "rpt-42", { id: 1, report_id: "rpt-42" }), false);

  assert.equal(computeScrollCue({ scrollTop: 0, scrollHeight: 200, clientHeight: 200 }), "none");
  assert.equal(computeScrollCue({ scrollTop: 0, scrollHeight: 400, clientHeight: 200 }), "bottom");
  assert.equal(computeScrollCue({ scrollTop: 40, scrollHeight: 400, clientHeight: 200 }), "both");
  assert.equal(computeScrollCue({ scrollTop: 200, scrollHeight: 400, clientHeight: 200 }), "top");

  const html = renderToStaticMarkup(React.createElement(Sidebar));
  assert.match(html, /aria-controls="sidebar-history-list"/);
  assert.match(html, /id="sidebar-history-list"/);
  assert.doesNotMatch(html, /class="sidebar-nav"/);
  assert.match(html, /报告保留 30 天/);
});

test("TopBar marks the active navigation item with aria-current=page", () => {
  const TopBar = loadComponent("components/TopBar.tsx", {
    "next/navigation": { usePathname: () => "/docs" },
    "next/link": {
      default: ({ href, children, ...props }) =>
        React.createElement("a", { href, ...props }, children),
    },
  }).default;

  const html = renderToStaticMarkup(React.createElement(TopBar));
  assert.match(html, /href="\/docs"[^>]*aria-current="page"/);
});

test("M1 CSS tokens, 16-theme selectors, squircle exclusions, layout imports, pure-vector icon, and dead file removal", () => {
  const css = fs.readFileSync(path.join(__dirname, "../app/globals.css"), "utf8");
  for (const accent of ["mono", "cobalt", "mint", "orange", "brass", "fjord", "rosewood", "indigo"]) {
    assert.match(css, new RegExp(`html\\[data-accent="${accent}"\\]\\[data-mode="light"\\]`));
    assert.match(css, new RegExp(`html\\[data-accent="${accent}"\\]\\[data-mode="dark"\\]`));
  }
  assert.match(css, /html\[data-mode="dark"\],\s*html\[data-accent="mono"\]\[data-mode="dark"\]/);
  assert.doesNotMatch(css, /html\[data-mode="dark"\],\s*html\[data-accent="orange"\]\[data-mode="dark"\]/);
  assert.match(css, /--bg-glow-1:/);
  assert.match(css, /--bg-glow-2:/);
  assert.match(css, /--accent-ring:/);
  assert.match(css, /--faint:/);
  assert.match(css, /--shadow-lg:\s*var\(--shadow-popover\)/);
  assert.match(css, /--sidebar-ok-ink:/);
  assert.match(css, /--sidebar-warn-ink:/);
  assert.match(css, /--sidebar-bad-ink:/);
  assert.match(css, /accent-color:\s*var\(--accent\)/);
  assert.match(css, /::selection\s*\{[^}]*background:\s*var\(--selection-bg\);[^}]*color:\s*var\(--selection-ink\);/);
  assert.match(css, /\.sidebar ::selection[\s\S]*?background:\s*var\(--sidebar-selection-bg\);[\s\S]*?color:\s*var\(--sidebar-selection-ink\);/);
  assert.match(css, /\.audit-hero ::selection[\s\S]*?background:\s*var\(--hero-selection-bg\);[\s\S]*?color:\s*var\(--hero-selection-ink\);/);
  assert.match(css, /\.hist-item\.is-active::before\s*\{[^}]*width:\s*3px;[^}]*border-radius:\s*999px;/);
  assert.doesNotMatch(css, /box-shadow:\s*inset 2px 0 0 var\(--sidebar-accent-ink\)/);
  assert.doesNotMatch(css, /box-shadow:\s*inset 2px 0 0 var\(--accent\)/);
  assert.doesNotMatch(css, /\.field input:focus,\s*\.field textarea:focus,\s*\.report-lookup > input:focus\s*\{[^}]*translateY\(-1px\)/);
  assert.doesNotMatch(css, /\.admin-progress-bar > i\s*\{[^}]*transition:\s*width/);
  assert.doesNotMatch(css, /#17191c|#eceae6|#ffb2a8|#a9d9bc/);
  assert.match(css, /--z-tooltip:\s*250/);
  assert.match(css, /@supports \(corner-shape: squircle\)/);
  assert.match(css, /corner-shape: inherit/);
  assert.match(css, /button:not\(\.hint-button\):not\(\.agent-onboard\):not\(\.is-round\):not\(\.is-pill\)/);
  assert.match(
    css,
    /\.topbar-tools \.theme-menu,\s*\.topbar-tools \.lang-menu\s*\{\s*position:\s*static;/,
  );
  assert.match(css, /\.local-badge i::after,\s*\.live-dot::after,\s*\.status-pulse::after\s*\{\s*animation: none !important;\s*opacity: 0\.7;/);
  assert.doesNotMatch(css, /\.top-tools|\.docs-entry|Blacklist/);

  const layout = fs.readFileSync(path.join(__dirname, "../app/layout.tsx"), "utf8");
  assert.match(layout, /import "\.\/globals\.css";\s*import "\.\/styles\/home\.css";\s*import "\.\/styles\/report\.css";\s*import "\.\/styles\/docs-admin\.css";/);
  assert.match(layout, /THEME_PRE_PAINT_SNIPPET/);
  assert.match(layout, /viewportFit:\s*"cover"/);
  assert.doesNotMatch(layout, /黑榜/);

  const icon = fs.readFileSync(path.join(__dirname, "../app/icon.svg"), "utf8");
  assert.doesNotMatch(icon, /<text/);
  assert.match(icon, /<path/);

  assert.equal(fs.existsSync(path.join(__dirname, "../components/DocsLink.tsx")), false);
  assert.equal(fs.existsSync(path.join(__dirname, "../components/AuditGuide.tsx")), false);
});

test("Password inputs suppress native browser reveal/clear/autofill icons without selector invalidation", () => {
  const css = fs.readFileSync(path.join(__dirname, "../app/globals.css"), "utf8");

  // Each vendor pseudo-element must live in its own rule block so an unknown
  // pseudo-element in one engine (e.g. ::-ms-clear in Chromium Edge or ::-ms-reveal
  // in Safari) never invalidates the sibling rule.
  assert.match(
    css,
    /\.input-action > input::-ms-reveal,\s*input\[type="password"\]::-ms-reveal\s*\{[^}]*display:\s*none;/,
  );
  assert.match(
    css,
    /\.input-action > input::-ms-clear,\s*input\[type="password"\]::-ms-clear\s*\{[^}]*display:\s*none;/,
  );
  assert.match(
    css,
    /\.input-action > input::-webkit-credentials-auto-fill-button,\s*input\[type="password"\]::-webkit-credentials-auto-fill-button\s*\{[^}]*display:\s*none !important;/,
  );

  // Guard against accidentally combining distinct vendor pseudo-elements in one selector list
  assert.doesNotMatch(css, /::-ms-reveal[^{}]*::-ms-clear|::-ms-clear[^{}]*::-ms-reveal/);
  assert.doesNotMatch(
    css,
    /::-ms-reveal[^{}]*::-webkit-credentials-auto-fill-button|::-webkit-credentials-auto-fill-button[^{}]*::-ms-reveal/,
  );
  // Never hide ::-webkit-textfield-decoration-container (wraps the text editor in Blink)
  assert.doesNotMatch(css, /::-webkit-textfield-decoration-container/);

  // Verify every password input on / and /admin sits inside .input-action with a single custom eye toggle
  const homeSrc = fs.readFileSync(path.join(__dirname, "../app/page.tsx"), "utf8");
  const adminSrc = fs.readFileSync(path.join(__dirname, "../app/admin/page.tsx"), "utf8");

  assert.match(
    homeSrc,
    /<div className="input-action">\s*<input[\s\S]*?id="api-key"[\s\S]*?type=\{showKey \? "text" : "password"\}[\s\S]*?autoComplete="off"[\s\S]*?autoCapitalize="off"[\s\S]*?autoCorrect="off"[\s\S]*?spellCheck=\{false\}[\s\S]*?<\/div>/,
  );
  assert.match(
    adminSrc,
    /<div className="input-action">\s*<input[\s\S]*?id="admin-token"[\s\S]*?type=\{show \? "text" : "password"\}[\s\S]*?autoComplete="current-password"[\s\S]*?spellCheck=\{false\}[\s\S]*?autoCapitalize="off"[\s\S]*?autoCorrect="off"[\s\S]*?<\/div>/,
  );
  assert.match(
    adminSrc,
    /<div className="input-action">\s*<input[\s\S]*?id="capture-key"[\s\S]*?type=\{showCaptureKey \? "text" : "password"\}[\s\S]*?autoComplete="off"[\s\S]*?autoCapitalize="off"[\s\S]*?autoCorrect="off"[\s\S]*?spellCheck=\{false\}[\s\S]*?<\/div>/,
  );

  // SSR render of / confirms exactly one eye toggle button inside #api-key's .input-action wrapper
  const DetectPage = loadComponent("app/page.tsx", {
    "next/navigation": { useRouter: () => ({ push: () => {} }) },
    "next/link": {
      default: ({ href, children, ...props }) =>
        React.createElement("a", { href, ...props }, children),
    },
  }).default;
  const html = renderToStaticMarkup(React.createElement(DetectPage));
  const wrapMatch = html.match(/<div class="input-action">([\s\S]*?)<\/div>/);
  assert.ok(wrapMatch, "DetectPage should render .input-action wrapper for #api-key");
  assert.match(wrapMatch[1], /id="api-key"[^>]*type="password"/);
  const buttons = wrapMatch[1].match(/<button\b/g) || [];
  assert.equal(buttons.length, 1, "API Key .input-action should contain exactly one custom eye toggle button");
});
