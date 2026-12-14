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
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      jsx: ts.JsxEmit.ReactJSX,
    },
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

test("Select computeSelectLayout flips upward near viewport bottom and distinguishes dialog inset", () => {
  const { computeSelectLayout, nextSelectOptionIndex } = appRequire("@/components/Select");

  const bottomEdge = computeSelectLayout({ top: 700, bottom: 747 }, 844, {
    hasFilter: true,
  });
  assert.equal(bottomEdge.placement, "top");
  assert.ok(bottomEdge.optionsMaxHeight >= 140 && bottomEdge.optionsMaxHeight <= 260);

  const dialogTight = computeSelectLayout({ top: 260, bottom: 307 }, 420, {
    isInDialog: true,
  });
  assert.equal(dialogTight.placement, "top");
  assert.ok(dialogTight.optionsMaxHeight > 180);

  const topbarTight = computeSelectLayout({ top: 260, bottom: 307 }, 420, {
    isInDialog: false,
    topInset: 58,
  });
  assert.equal(topbarTight.placement, "top");
  assert.ok(topbarTight.optionsMaxHeight < dialogTight.optionsMaxHeight);

  // Tight viewport (390x340) with filter input -> popoverMaxHeight never exceeds available clearance
  const mobileTight = computeSelectLayout({ top: 253, bottom: 300 }, 340, {
    isInDialog: false,
    topInset: 50,
    hasFilter: true,
  });
  assert.equal(mobileTight.placement, "top");
  assert.equal(mobileTight.popoverMaxHeight, 189);
  assert.equal(mobileTight.optionsMaxHeight, 125);

  const zeroSpace = computeSelectLayout({ top: 64, bottom: 110 }, 112, {
    isInDialog: false,
    topInset: 58,
  });
  assert.equal(zeroSpace.popoverMaxHeight, 48);
  assert.equal(zeroSpace.optionsMaxHeight, 32);

  assert.equal(nextSelectOptionIndex(-1, "ArrowDown", 5), 0);
  assert.equal(nextSelectOptionIndex(4, "ArrowDown", 5), 0);
  assert.equal(nextSelectOptionIndex(0, "ArrowUp", 5), 4);
  assert.equal(nextSelectOptionIndex(3, "Home", 5), 0);
  assert.equal(nextSelectOptionIndex(1, "End", 5), 4);
  assert.equal(nextSelectOptionIndex(0, "ArrowDown", 0), -1);
});

test("Select SSR treats valid empty value as selected value and replaces raw checkmark with SVG Icon", () => {
  const Select = appRequire("@/components/Select").default;

  const effortHtml = renderToStaticMarkup(
    React.createElement(
      Select,
      { id: "effort", value: "", onChange: () => {} },
      React.createElement("option", { value: "" }, "不传"),
      React.createElement("option", { value: "high" }, "高"),
    ),
  );
  assert.match(effortHtml, /class="select-value">不传<\/span>/);
  assert.doesNotMatch(effortHtml, /select-placeholder/);

  const unmatchedHtml = renderToStaticMarkup(
    React.createElement(
      Select,
      { id: "effort", value: "missing", onChange: () => {} },
      React.createElement("option", { value: "high" }, "高"),
    ),
  );
  assert.match(unmatchedHtml, /class="select-placeholder">请选择<\/span>/);

  const src = fs.readFileSync(path.join(__dirname, "../components/Select.tsx"), "utf8");
  assert.doesNotMatch(src, />✓</);
  assert.doesNotMatch(src, /\bautoFocus\b/);
  assert.match(src, /<Icon[\s\S]*name="check"[\s\S]*className="select-check"/);
  assert.match(src, /pointerdown/);
  assert.match(src, /filterInput\.current/);
  assert.match(src, /filterLabel \|\| tr\("筛选选项"\)/);
  assert.match(src, /filterPlaceholder \|\| tr\("输入关键字筛选…"\)/);
  assert.doesNotMatch(src, /tr\("搜索模型"\)/);
  assert.doesNotMatch(src, /tr\("输入名称筛选模型…"\)/);
});

test("AuditHero renders all 6 numbered probe points", () => {
  const AuditHero = appRequire("@/components/AuditHero").default;
  const html = renderToStaticMarkup(React.createElement(AuditHero));
  assert.match(html, /class="audit-hero"/);
  assert.match(html, /<small>01<\/small>/);
  assert.match(html, /<small>06<\/small>/);
  assert.match(html, /反作弊拦截/);
  assert.match(html, /class="hero-stats"/);
  assert.match(html, /今日已检测/);
  assert.match(html, /累计已检测/);
  assert.match(html, /含 API/);
  assert.match(html, /class="hero-changelog"/);
  assert.match(html, /class="hero-timeline"/);
  assert.match(html, /更新日志/);
  assert.match(html, /v0\.1\.103/);
});

test("AuditHero renders site-wide today and total audit counts including API breakdown", () => {
  const AuditHero = appRequire("@/components/AuditHero").default;
  const { parseSiteStats } = appRequire("@/lib/site-stats");
  const sample = parseSiteStats({
    today: 420,
    total: 65401,
    today_web: 396,
    today_api: 24,
    total_web: 14617,
    total_api: 50784,
    day: "2026-12-03",
    timezone: "UTC+8",
  });
  assert.ok(sample);
  assert.equal(parseSiteStats({ today: -1, total: 1 }), null);
  assert.equal(parseSiteStats(null), null);

  const html = renderToStaticMarkup(React.createElement(AuditHero, { initialStats: sample }));
  assert.match(html, /420/);
  assert.match(html, /65,401/);
  assert.match(html, /网页 396 · API 24/);
  assert.match(html, /网页 14,617 · API 50,784/);
});

test("DetectPage renders 3 calibrated presets, collapsible custom options, honest key-storage, and zero-trust local-run callout", () => {
  const DetectPage = loadComponent("app/page.tsx", {
    "next/navigation": { useRouter: () => ({ push: () => {} }) },
    "next/link": {
      default: ({ href, children, ...props }) =>
        React.createElement("a", { href, ...props }, children),
    },
  }).default;

  const html = renderToStaticMarkup(React.createElement(DetectPage));
  // 3 calibrated preset cards with fast selected by default
  assert.match(html, /role="radiogroup"/);
  assert.match(html, /data-preset="fast"[^>]*aria-checked="true"|aria-checked="true"[^>]*data-preset="fast"/);
  assert.match(html, /data-preset="standard"[^>]*aria-checked="false"|aria-checked="false"[^>]*data-preset="standard"/);
  assert.match(html, /data-preset="deep"[^>]*aria-checked="false"|aria-checked="false"[^>]*data-preset="deep"/);
  assert.match(html, /极速验真/);
  assert.match(html, /≈ 1\.5–3 万 tok/);
  assert.match(html, /约 30 秒/);
  assert.match(html, /约 \$0\.05–\$0\.2/);
  assert.match(html, /完整体检/);
  assert.match(html, /≈ 6–12 万 tok/);
  assert.match(html, /约 2 分钟/);
  assert.match(html, /约 \$0\.3–\$1\.2/);
  assert.match(html, /深度取证/);
  assert.match(html, /≈ 15–28 万 tok/);
  assert.match(html, /约 3–5 分钟/);
  assert.match(html, /约 \$1\.0–\$3\.5/);
  assert.match(html, /提交即分享 · 报告保留 30 天/);

  // Key-storage honesty + Zero-Trust Local-Run Callout (relocated outside connection-card)
  assert.match(html, /id="remember-key"[^>]*type="checkbox"/);
  assert.doesNotMatch(html, /id="remember-key"[^>]*checked=""/);
  assert.match(html, /在本机浏览器加密记住密钥（AES-GCM）/);
  assert.match(html, /不放心填入付费 Key/);
  assert.match(html, /docker run --rm -p 8770:8770 ghcr\.io\/kiss-kedaya\/chanshui:latest/);
  assert.match(html, /https:\/\/github\.com\/kiss-kedaya\/chanshui\/releases\/latest/);
  const cardMatch = html.match(/<section class="hero-card connection-card"[\s\S]*?<\/section>/);
  assert.ok(cardMatch, "DetectPage should render .connection-card");
  assert.doesNotMatch(cardMatch[0], /local-run-callout/, "local-run-callout must live outside primary .connection-card");
  assert.match(cardMatch[0], /class="utility-strip"/);
  assert.match(cardMatch[0], /class="local-run-jump"[^>]*href="#local-run"/);

  // Collapsible custom options retain all 5 fine-grained toggles cleanly
  assert.match(html, /<details class="custom-options">/);
  assert.match(html, /高级自定义选项/);
  assert.match(html, /高级设置/);
  assert.match(html, /仅测识图与推理/);
  assert.match(html, /缓存读写/);
  assert.match(html, /Claude 深度体检/);
  assert.match(html, /强制缓存检测/);
  assert.match(html, /class="opt-new-badge"/);
  assert.match(html, /多轮对话/);
  assert.match(html, /鹈鹕骑车画图/);
  assert.match(
    html,
    /<label class="opt-chip-toggle">[\s\S]*?鹈鹕骑车画图<\/span><\/label><span class="hint"/,
  );
  assert.match(
    html,
    /<label class="opt-chip-toggle">[\s\S]*?Claude 深度体检<\/span>[\s\S]*?NEW<\/span><\/span><\/label><span class="hint"/,
  );
  assert.match(
    html,
    /<label class="opt-chip-toggle">[\s\S]*?仅测识图与推理<\/span><\/label><span class="hint"/,
  );
  assert.match(
    html,
    /<label class="opt-chip-toggle">[\s\S]*?缓存读写<\/span><\/label><span class="hint"/,
  );
  assert.match(
    html,
    /<label class="opt-chip-toggle">[\s\S]*?多轮对话<\/span><\/label><span class="hint"/,
  );

  const src = fs.readFileSync(path.join(__dirname, "../app/page.tsx"), "utf8");
  assert.match(src, /\{tr\("高级设置"\)\}/);
  assert.match(src, /密钥默认仅留内存、不写历史库；勾选「记住密钥」时才以 AES-GCM 加密存于本机浏览器/);
  assert.match(src, /if \(rememberKey\)\s*\{\s*const saved = await saveKey\(key\)/);
  assert.match(src, /setMemoryKey\(key\)/);
  // Hint must not be nested inside any <label>
  assert.doesNotMatch(src, /<label\b(?:(?!<\/label>)[\s\S])*?<Hint\b(?:(?!<\/label>)[\s\S])*?<\/label>/);
  // 缓存读写 chip remains mounted even when conversationOn is true
  assert.doesNotMatch(src, /\{!conversationOn\s*&&/);
  assert.match(src, /conversationOn \? " is-locked" : cacheOn \? " is-on" : ""/);
  assert.match(src, /disabled=\{busy \|\| conversationOn\}/);
  assert.match(src, /tr\("多轮已含"\)/);
  assert.match(src, /id="concurrency"[\s\S]*?disabled=\{busy\}/);
  assert.match(src, /id="timeout"[\s\S]*?disabled=\{busy\}/);
  assert.match(src, /id="thinking-mode"[\s\S]*?disabled=\{busy \|\| asking\}/);
  assert.match(src, /id="effort"[\s\S]*?disabled=\{busy \|\| asking\}/);
  assert.match(src, /id="question"[\s\S]*?disabled=\{busy \|\| asking\}/);
  assert.match(src, /type="button"[\s\S]*?aria-busy=\{asking\}/);
  // Audit form supports Cmd/Ctrl + Enter quick submit
  assert.match(src, /<form[\s\S]*?\(e\.metaKey \|\| e\.ctrlKey\) && e\.key === "Enter" && canRun/);
});

test("keyvault defaults to memory-only helper without writing browser storage", async () => {
  const kv = appRequire("@/lib/keyvault");
  assert.equal(kv.hasSavedKey(), false);
  kv.setMemoryKey("  sk-memory-only-key  ");
  assert.equal(await kv.loadKey(), "sk-memory-only-key");
  assert.equal(kv.hasSavedKey(), false);
  assert.equal(await kv.saveKey("sk-transient", { persist: false }), true);
  assert.equal(await kv.loadKey(), "sk-transient");
  assert.equal(kv.hasSavedKey(), false);
  await kv.clearKey();
  assert.equal(await kv.loadKey(), "");
});

test("home.css establishes non-trapping stacking clearance, wrapped ModelPicker status, calm ErrorFold, wider ModelPicker family, and squircle pill opt-out", () => {
  const css = fs.readFileSync(path.join(__dirname, "../app/styles/home.css"), "utf8");
  assert.match(css, /@keyframes card-appear\s*\{[\s\S]*?transform:\s*none;/);
  assert.match(css, /\.opening:has\(\.custom-select > button\[aria-expanded="true"\], \.model-picker\[data-open="true"\]\)\s*\{[\s\S]*?z-index:\s*30;/);
  assert.match(css, /\.opening > \.connection-card\s*\{[\s\S]*?z-index:\s*auto;[\s\S]*?animation-name:\s*card-appear;[\s\S]*?animation-fill-mode:\s*backwards;/);
  assert.match(css, /\.ask-panel:has\(\.custom-select > button\[aria-expanded="true"\]\)\s*\{[\s\S]*?z-index:\s*30;[\s\S]*?content-visibility:\s*visible;/);
  assert.match(css, /\.model-picker\[data-open="true"\]\s*\{[\s\S]*?z-index:\s*var\(--z-dropdown\);/);
  assert.match(css, /\.field:has\(\.custom-select > button\[aria-expanded="true"\]\)\s*\{[\s\S]*?z-index:\s*var\(--z-dropdown\);/);
  assert.match(css, /\.model-status\s*\{[\s\S]*?max-width:\s*100%;/);
  assert.match(css, /\.model-status > span\s*\{[\s\S]*?overflow-wrap:\s*anywhere;/);
  assert.match(css, /\.model-options\s*\{[\s\S]*?min-height:\s*0;/);
  assert.match(css, /\.model-family\s*\{[\s\S]*?min-width:\s*66px;/);
  assert.match(css, /\.error-mark,\s*\.error-mark \.error-ring\s*\{\s*animation:\s*none;/);
  assert.match(css, /\.select-popover\[data-placement="top"\]/);
  assert.match(css, /@supports \(corner-shape: squircle\)\s*\{\s*\.opt-chip\s*\{\s*corner-shape:\s*round;/);
  // Single-line key-storage bar overrides .field label/input and strips underline clutter
  assert.match(css, /\.key-storage-row\s*\{[\s\S]*?display:\s*flex;[\s\S]*?align-items:\s*center;[\s\S]*?justify-content:\s*space-between;[\s\S]*?flex-wrap:\s*nowrap;/);
  assert.match(css, /\.field label\.key-remember-toggle\s*\{[\s\S]*?display:\s*inline-flex;/);
  assert.match(css, /\.key-remember-toggle input\[type="checkbox"\][\s\S]*?width:\s*15px;[\s\S]*?height:\s*15px;/);
  assert.match(css, /\.key-storage-row \.key-forget\s*\{[\s\S]*?text-decoration:\s*none;/);
  // Mobile first-fold rescue & desktop duplicate-counter cleanup
  assert.match(css, /@media \(min-width: 761px\)\s*\{[\s\S]*?\.hero-stats\s*\{\s*display:\s*none;/);
  assert.match(css, /@media \(max-width: 760px\)\s*\{[\s\S]*?\.opening\s*\{[\s\S]*?display:\s*flex;[\s\S]*?flex-direction:\s*column;[\s\S]*?\.opening > \.connection-card\s*\{[\s\S]*?order:\s*-1;/);
  // No undefined surface/radius vars, full multi-line preset desc without ellipsis clipping, and soft disabled CTA surface
  assert.doesNotMatch(css, /var\(--surface\)|var\(--surface-2\)|var\(--r-ctl\)/);
  assert.match(css, /\.preset-desc\s*\{[^}]*white-space:\s*normal;/);
  assert.doesNotMatch(css, /\.preset-desc\s*\{[^}]*(?:-webkit-line-clamp|text-overflow:\s*ellipsis|white-space:\s*nowrap)/);
  assert.match(css, /\.form-bottom \.detect-button:disabled\s*\{[^}]*background:\s*var\(--surface-active\)/);
  assert.match(css, /\.seo-overview\s*\{[^}]*background:\s*var\(--card\)/);
  assert.match(css, /\.seo-pillar\s*\{[^}]*border-radius:\s*var\(--r-ctrl\);[^}]*background:\s*var\(--surface-inset\)/);
  // Connection grid gateway + API Key inputs share identical label-row height and bottom alignment
  assert.match(css, /\.connection-card \.connection-grid\s*\{[^}]*align-items:\s*end;/);
  assert.match(css, /\.field \.label-row\s*\{[^}]*min-height:\s*25px;/);
  const pageSrc = fs.readFileSync(path.join(__dirname, "../app/page.tsx"), "utf8");
  assert.match(pageSrc, /<div className="label-row">\s*<label htmlFor="api-key">API Key<\/label>\s*<\/div>/);
});

test("M2 i18n keys resolve across all 6 locales with zero duplicates", () => {
  const { rows } = appRequire("@/lib/i18n-rows");
  const { homeRows } = appRequire("@/lib/i18n-rows-home");
  const { AUDIT_PRESETS } = appRequire("@/lib/token-usage");

  assert.ok(Array.isArray(homeRows) && homeRows.length >= 16);
  const seen = new Map();
  for (const row of rows) {
    assert.equal(row.length, 6);
    for (let i = 0; i < 6; i++) {
      assert.ok(typeof row[i] === "string" && row[i].length > 0, `Empty col ${i} for "${row[0]}"`);
    }
    if (!seen.has(row[0])) seen.set(row[0], row);
  }
  const homeKeys = new Set();
  for (const row of homeRows) {
    assert.equal(homeKeys.has(row[0]), false, `Duplicate homeRows key: ${row[0]}`);
    homeKeys.add(row[0]);
  }

  const m2Files = [
    "app/page.tsx",
    "components/AuditHero.tsx",
    "components/DeepCheckBanner.tsx",
    "components/ModelPicker.tsx",
    "components/Select.tsx",
    "components/ErrorFold.tsx",
  ];
  for (const rel of m2Files) {
    const src = fs.readFileSync(path.join(__dirname, "..", rel), "utf8");
    for (const match of src.matchAll(/\b(?:t|tr)\(\s*"([^"]+)"/g)) {
      const key = match[1];
      const row = seen.get(key);
      assert.ok(row, `Missing i18n row for "${key}" in ${rel}`);
    }
  }
  for (const label of ["模型指纹", "隐藏注入", "签名验真", "推理表现", "识图能力", "反作弊拦截"]) {
    assert.ok(seen.has(label), `Missing AuditHero point key: ${label}`);
  }
  for (const spec of AUDIT_PRESETS) {
    assert.ok(seen.has(spec.title), `Missing preset title key: ${spec.title}`);
    assert.ok(seen.has(spec.duration), `Missing preset duration key: ${spec.duration}`);
    assert.ok(seen.has(spec.summary), `Missing preset summary key: ${spec.summary}`);
    if (spec.badge) assert.ok(seen.has(spec.badge), `Missing preset badge key: ${spec.badge}`);
  }
  for (const dur of ["约 30 秒", "约 1 分钟", "约 2 分钟", "约 2–4 分钟", "约 3–5 分钟"]) {
    assert.ok(seen.has(dur), `Missing duration key: ${dur}`);
  }
});

test("DeepCheckBanner is retired and returns empty markup", () => {
  const DeepCheckBanner = loadComponent("components/DeepCheckBanner.tsx").default;
  const html = renderToStaticMarkup(React.createElement(DeepCheckBanner));
  assert.equal(html, "");
});

test("DetectPage translates presets, key honesty copy, and local-run callout across all non-zh locales", () => {
  const realI18n = appRequire("@/lib/i18n");
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const DetectPage = loadComponent("app/page.tsx", {
      "next/navigation": { useRouter: () => ({ push: () => {} }) },
      "next/link": {
        default: ({ href, children, ...props }) =>
          React.createElement("a", { href, ...props }, children),
      },
      "@/lib/i18n": {
        ...realI18n,
        useI18n: () => ({
          lang,
          follow: false,
          locale: realI18n.intlLocale(lang),
          t: (source, vars) => realI18n.translate(lang, source, vars),
          setLang: () => {},
        }),
      },
    }).default;

    const html = renderToStaticMarkup(React.createElement(DetectPage));
    assert.doesNotMatch(html, /极速验真|完整体检|深度取证|高级自定义选项|不放心填入付费|本地零信任运行/, `Leaked Simplified Chinese on / in locale ${lang}`);
    assert.match(html, /docker run --rm -p 8770:8770 ghcr\.io\/kiss-kedaya\/chanshui:latest/);
  }
});

test("FALLBACK_RELEASES localize cleanly to English without CJK leakage for non-zh locales", () => {
  const { FALLBACK_RELEASES, localizeReleaseItems } = appRequire("@/lib/releases");
  assert.ok(FALLBACK_RELEASES.length >= 10);
  for (const rel of FALLBACK_RELEASES) {
    const enItems = localizeReleaseItems(rel, "en");
    assert.ok(Array.isArray(enItems) && enItems.length > 0, `Missing EN summary for ${rel.tag}`);
    for (const line of enItems) {
      assert.doesNotMatch(line, /[\u4e00-\u9fff]/, `Untranslated CJK in ${rel.tag} EN changelog: ${line}`);
    }
  }
});
