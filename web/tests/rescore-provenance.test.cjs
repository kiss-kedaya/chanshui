const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");
const appRequire = require("./app-require.cjs");

const CJK = /[\u4e00-\u9fff]/;

function mockI18n(lang) {
  const i18n = appRequire("@/lib/i18n");
  return {
    ...i18n,
    useI18n: () => ({
      lang,
      follow: false,
      locale: i18n.intlLocale(lang),
      t: (source, vars) => i18n.translate(lang, source, vars),
      setLang: () => {},
    }),
  };
}

function loadComponent(relPath, lang = "zh") {
  const file = path.join(__dirname, "..", relPath);
  const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX, esModuleInterop: true },
  }).outputText;
  const i18n = mockI18n(lang);
  const mockLink = ({ href, children, ...props }) => React.createElement("a", { href, ...props }, children);
  const mod = { exports: {} };
  const scope = {
    exports: mod.exports,
    module: mod,
    require: (name) => {
      if (name === "@/lib/i18n") return i18n;
      if (name === "next/link") return { __esModule: true, default: mockLink };
      return appRequire(name, path.dirname(file));
    },
    URL,
    URLSearchParams,
  };
  vm.runInNewContext(compiled, scope, { filename: file });
  return mod.exports;
}

const supersededResponse = {
  verified: true,
  tampered: false,
  superseded: true,
  issuer: "chanshui.dev",
  cert_no: "CS-20261213-B6C1D0E2",
  report_id: "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  score: 41,
  original_score: 96,
  scoring_version: "2026-12-15-v13-rescore",
  original_scoring_version: "2026-12-14-v12-flagship-vision",
  rescored_at: "2026-12-15T02:00:00Z",
  issued_at: "2026-12-13T12:00:00Z",
  sig: "0123456789abcdef",
};

const sampleRescore = {
  version: "2026-12-15-v13-rescore",
  at: "2026-12-15T02:00:00Z",
  mode: "anticheat",
  from_score: 96,
  from_scoring_version: "2026-12-14-v12-flagship-vision",
  to_score: 41,
  added: ["fp_dynamic_trap_ignored", "vision_zero_token_replay", "fp_dynamic_trap_ignored", "brand_new_code_x"],
  removed: ["thinking_forged_sig"],
};

test("resolveVerifyState: tampered wins, verified+superseded is neutral superseded, never tampered", () => {
  const { resolveVerifyState } = appRequire("@/lib/provenance");
  assert.equal(resolveVerifyState({ verified: true, tampered: false }), "verified");
  assert.equal(resolveVerifyState({ verified: true, tampered: false, superseded: false }), "verified");
  assert.equal(resolveVerifyState({ verified: true, tampered: false, superseded: true }), "superseded");
  assert.equal(resolveVerifyState({ verified: false, tampered: true, superseded: true }), "tampered");
  assert.equal(resolveVerifyState({ verified: false, tampered: false }), "tampered");
  assert.equal(resolveVerifyState(null), "error");
});

test("history page routes /verify responses through resolveVerifyState", () => {
  const src = fs.readFileSync(path.join(__dirname, "../app/history/page.tsx"), "utf8");
  assert.match(src, /setVerifyState\(resolveVerifyState\(res\)\)/);
  assert.match(src, /useState<VerifyState>\("idle"\)/);
});

test("ProvenanceBanner superseded: neutral status banner with old→new score, no tampered styling", () => {
  const { ProvenanceBanner } = loadComponent("components/ReportStage.tsx", "zh");
  const html = renderToStaticMarkup(
    React.createElement(ProvenanceBanner, { state: "superseded", data: supersededResponse, verifySig: "0123456789abcdef" }),
  );
  assert.match(html, /data-provenance="superseded"/);
  assert.match(html, /provenance-banner is-superseded/);
  assert.match(html, /role="status"/);
  assert.doesNotMatch(html, /is-tampered|role="alert"|篡改/);
  assert.match(html, /证书为本站原始签发（原 96 分）；该报告已按 2026[^<]*新检测规则重评为 41 分/);
  assert.match(html, /96 → 41/);
  assert.match(html, /2026-12-14-v12-flagship-vision → 2026-12-15-v13-rescore/);
  assert.match(html, /CS-20261213-B6C1D0E2/);

  // Missing original_score falls back to a generic notice instead of "NaN"/"undefined".
  const sparse = renderToStaticMarkup(
    React.createElement(ProvenanceBanner, {
      state: "superseded",
      data: { verified: true, tampered: false, superseded: true, score: 41 },
    }),
  );
  assert.match(sparse, /请以本页最新分数为准/);
  assert.doesNotMatch(sparse, /NaN|undefined/);
});

test("ProvenanceBanner superseded copy is fully localized in non-zh locales", () => {
  for (const lang of ["en", "ja", "ko", "ru"]) {
    const { ProvenanceBanner } = loadComponent("components/ReportStage.tsx", lang);
    const html = renderToStaticMarkup(
      React.createElement(ProvenanceBanner, { state: "superseded", data: supersededResponse }),
    );
    assert.match(html, /96/);
    assert.match(html, /41/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(html, CJK, `CJK leak in ${lang} superseded banner`);
    }
  }
});

test("summarizeRescore normalizes scores, dedupes codes and falls back to raw code for unknown signals", () => {
  const { summarizeRescore } = appRequire("@/lib/provenance");
  const info = summarizeRescore(sampleRescore);
  assert.equal(info.from, 96);
  assert.equal(info.to, 41);
  assert.equal(info.delta, -55);
  assert.equal(info.mode, "anticheat");
  // vm-realm arrays have a foreign prototype; compare plain JSON copies.
  assert.deepEqual(
    JSON.parse(JSON.stringify(info.added.map((x) => [x.code, x.known]))),
    [
      ["fp_dynamic_trap_ignored", true],
      ["vision_zero_token_replay", true],
      ["brand_new_code_x", false],
    ],
  );
  assert.equal(info.added[0].label, "数字指纹动态防重放陷阱未遵守");
  assert.equal(info.removed[0].code, "thinking_forged_sig");
  assert.equal(summarizeRescore(null), null);
  assert.equal(summarizeRescore({ ...sampleRescore, to_score: "x" }), null);
  assert.equal(summarizeRescore({ ...sampleRescore, mode: "full", added: null, removed: undefined }).added.length, 0);
});

test("RescoreNotice renders from→to summary with expandable added/removed signal titles", () => {
  const RescoreNotice = loadComponent("components/RescoreNotice.tsx", "zh").default;
  assert.equal(renderToStaticMarkup(React.createElement(RescoreNotice, { rescore: null })), "");
  const html = renderToStaticMarkup(React.createElement(RescoreNotice, { rescore: sampleRescore }));
  assert.match(html, /<details class="sh-rescore"/);
  assert.match(html, /data-rescore-mode="anticheat"/);
  assert.match(html, /data-direction="down"/);
  assert.match(html, /<summary class="sh-rescore-summary"/);
  assert.match(html, /已按新规则重评：96→41/);
  assert.match(html, /新增命中信号（3）/);
  assert.match(html, /撤销信号（1）/);
  assert.match(html, /数字指纹动态防重放陷阱未遵守/);
  assert.match(html, /伪造思维链签名/);
  assert.match(html, /<code>brand_new_code_x<\/code>/);
  assert.doesNotMatch(html, /作假信号无变化/);

  const flat = renderToStaticMarkup(
    React.createElement(RescoreNotice, { rescore: { ...sampleRescore, mode: "full", to_score: 96, added: [], removed: [] } }),
  );
  assert.match(flat, /作假信号无变化/);
  assert.match(flat, /全量重评/);
  assert.match(flat, /data-direction="flat"/);
});

test("RescoreNotice has zero CJK leaks in en/ru (signal titles reuse anticheat label translations)", () => {
  for (const lang of ["en", "ru"]) {
    const RescoreNotice = loadComponent("components/RescoreNotice.tsx", lang).default;
    const html = renderToStaticMarkup(React.createElement(RescoreNotice, { rescore: sampleRescore }));
    assert.match(html, /96→41/);
    assert.doesNotMatch(html, CJK, `CJK leak in ${lang} RescoreNotice`);
  }
});

test("ScoreHero mounts RescoreNotice next to the score summary", () => {
  const src = fs.readFileSync(path.join(__dirname, "../components/ScoreHero.tsx"), "utf8");
  assert.match(src, /import RescoreNotice from "@\/components\/RescoreNotice"/);
  assert.match(src, /<p className="sh-lede">\{ledeText\}<\/p>\s*<RescoreNotice rescore=\{verdict\.rescore\} \/>/);
});

test("PelicanDeck shows output-truncated badge with stop_reason, including invalid_svg results", () => {
  const base = {
    status: "invalid_svg",
    has_svg: false,
    has_animation: false,
    element_count: 0,
    html_bytes: 0,
    ms: 61000,
    kline_binding: { mode: "kline_vision", found: false, placement: "missing", status: "missing" },
    same_model_count: 0,
    truncated: true,
    stop_reason: "max_tokens",
  };
  const zh = loadComponent("components/PelicanDeck.tsx", "zh").default;
  const zhHtml = renderToStaticMarkup(React.createElement(zh, { model: "m", pelican: base }));
  assert.match(zhHtml, /data-truncated="1"/);
  assert.match(zhHtml, /输出被截断（max_tokens）/);

  const noReason = renderToStaticMarkup(React.createElement(zh, { model: "m", pelican: { ...base, stop_reason: "" } }));
  assert.match(noReason, />输出被截断</);

  const clean = renderToStaticMarkup(React.createElement(zh, { model: "m", pelican: { ...base, truncated: false } }));
  assert.doesNotMatch(clean, /data-truncated/);

  for (const lang of ["en", "ru"]) {
    const Deck = loadComponent("components/PelicanDeck.tsx", lang).default;
    const html = renderToStaticMarkup(React.createElement(Deck, { model: "m", pelican: base }));
    assert.match(html, /max_tokens/);
    assert.doesNotMatch(html, CJK, `CJK leak in ${lang} truncated PelicanDeck`);
  }
});

test("rescore i18n rows are complete across 6 locales and cover every new UI key", () => {
  const { rescoreRows } = appRequire("@/lib/i18n-rows-rescore");
  const { rows } = appRequire("@/lib/i18n-rows");
  const map = new Map(rows.map((row) => [row[0], row]));
  const others = new Set(rows.filter((row) => !rescoreRows.includes(row)).map((row) => row[0]));
  const seen = new Set();
  for (const row of rescoreRows) {
    assert.equal(seen.has(row[0]), false, `Duplicate key inside rescoreRows: ${row[0]}`);
    assert.equal(others.has(row[0]), false, `rescoreRows duplicates an existing i18n key: ${row[0]}`);
    seen.add(row[0]);
    assert.equal(row.length, 6);
    row.forEach((cell, i) => assert.ok(typeof cell === "string" && cell.length > 0, `Empty column ${i} for ${row[0]}`));
    // interpolation placeholders must survive in every locale
    const vars = (row[0].match(/\{\w+\}/g) || []).sort().join(",");
    for (let i = 1; i < 6; i++) {
      assert.equal((row[i].match(/\{\w+\}/g) || []).sort().join(","), vars, `Placeholder mismatch in col ${i} for ${row[0]}`);
    }
  }
  const files = ["components/RescoreNotice.tsx", "components/ReportStage.tsx", "components/PelicanDeck.tsx"];
  for (const rel of files) {
    const src = fs.readFileSync(path.join(__dirname, "..", rel), "utf8");
    for (const m of src.matchAll(/\btr\(\s*"([^"]+)"/g)) {
      const row = map.get(m[1]);
      assert.ok(row, `Missing i18n row for "${m[1]}" in ${rel}`);
    }
  }
});

test("superseded banner CSS stays neutral (no bad/red tokens) and rescore notice wraps on narrow screens", () => {
  const css = fs.readFileSync(path.join(__dirname, "../app/styles/report.css"), "utf8");
  const superseded = [...css.matchAll(/\.provenance-banner\.is-superseded[^{]*\{([^}]*)\}/g)].map((m) => m[1]).join("\n");
  assert.ok(superseded.length > 0, "is-superseded rules should exist");
  assert.doesNotMatch(superseded, /--bad/);
  assert.match(css, /\.sh-rescore-label\s*\{[^}]*overflow-wrap:\s*anywhere;/s);
  assert.match(css, /\.pelican-pill\.is-truncated\s*\{[^}]*white-space:\s*normal;/s);
});

// ---- pelican evidence-only anticheat + legacy single-trap rescore details ----

const pelicanOnlyAnticheat = {
  detected: true,
  confirmed_count: 1,
  penalized_parts: [],
  summary: "检测到 1 项鹈鹕画图作假证据（鹈鹕画图复用历史 SVG 模板），鹈鹕画图不计入渠道总分，仅作证据展示。",
  signals: [
    {
      code: "pelican_template_clone",
      section: "pelican",
      severity: "warn",
      title: "鹈鹕画图复用历史 SVG 模板",
      detail: "与历史报告 11111111 的 SVG 结构骨架相似度达 97.5%，疑似静态模板或缓存复用。",
    },
  ],
};

const scorePart = (key, contribution, coefficient) => ({
  key,
  label: key,
  applicable: true,
  known: true,
  points: 0,
  max_points: 1,
  weight: coefficient,
  coefficient,
  contribution,
});

test("hasDecisiveAntiCheat ignores template-clone-only evidence; pelican signals are unscored", () => {
  const rv = appRequire("@/lib/report-view");
  assert.equal(rv.hasDecisiveAntiCheat(pelicanOnlyAnticheat), false);
  assert.equal(rv.isUnscoredAntiCheatSignal(pelicanOnlyAnticheat.signals[0]), true);
  assert.equal(rv.isUnscoredAntiCheatSignal({ section: "fingerprint" }), false);
  assert.equal(
    rv.hasDecisiveAntiCheat({
      ...pelicanOnlyAnticheat,
      signals: [{ code: "pelican_static_replay", section: "pelican", severity: "confirmed", title: "", detail: "" }],
    }),
    true,
  );
  assert.equal(rv.antiCheatCodeMeta("pelican_template_clone").label, "鹈鹕画图复用历史 SVG 模板");

  const verdict = {
    total: { score: 96, max: 100, reason: "", parts: [scorePart("fingerprint", 36, 36), scorePart("tools", 60, 60)] },
    anticheat: pelicanOnlyAnticheat,
  };
  const result = rv.reportVerdict(verdict, "match", "claude-opus-4-6");
  assert.notEqual(result.level, "fake");
  const acFinding = result.findings.find((f) => f.targetCard === "anticheat");
  assert.equal(acFinding.tone, "warn");
  // presentedTotal must not zero anything for an unscored pelican signal
  const shown = rv.presentedTotal(96, verdict.total.parts, "match", pelicanOnlyAnticheat, null, { model: "claude-opus-4-6" });
  assert.equal(shown.score, 96);
});

test("ResultCards tags pelican signals as evidence-only and localizes the pelican-only summary", () => {
  for (const lang of ["zh", "en", "ru"]) {
    const ScoreHero = loadComponent("components/ScoreHero.tsx", lang);
    const ResultCards = (() => {
      const file = path.join(__dirname, "../components/ResultCards.tsx");
      const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
        compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX, esModuleInterop: true },
      }).outputText;
      const i18n = mockI18n(lang);
      const mod = { exports: {} };
      vm.runInNewContext(
        compiled,
        {
          exports: mod.exports,
          module: mod,
          require: (name) => {
            if (name === "@/lib/i18n") return i18n;
            if (name === "@/components/ScoreHero") return ScoreHero;
            if (name === "@/components/PelicanDeck") return loadComponent("components/PelicanDeck.tsx", lang);
            return appRequire(name, path.dirname(file));
          },
          URL,
          URLSearchParams,
        },
        { filename: file },
      );
      return mod.exports.default;
    })();
    const html = renderToStaticMarkup(
      React.createElement(ResultCards, {
        model: "claude-opus-4-6",
        verdict: {
          total: { score: 96, max: 100, reason: "", parts: [scorePart("fingerprint", 36, 36), scorePart("tools", 60, 60)] },
          anticheat: pelicanOnlyAnticheat,
        },
      }),
    );
    assert.match(html, /data-ac-code="pelican_template_clone"/);
    assert.match(html, /data-unscored="1"/);
    if (lang === "zh") {
      assert.match(html, /仅证据·不计分/);
      assert.match(html, /检测到 1 项鹈鹕画图作假证据/);
      assert.doesNotMatch(html, /检测到针对性作假/);
    } else {
      assert.match(html, lang === "en" ? /Evidence only · Unscored/ : /Только доказательство/);
      const acCard = html.slice(html.indexOf('id="card-anticheat"'), html.indexOf("</section>", html.indexOf('id="card-anticheat"')));
      assert.doesNotMatch(acCard, CJK, `CJK leak in ${lang} anticheat card`);
    }
  }
});

test("translateError localizes the two legacy single-trap rescore detail sentences", () => {
  const { translateError } = appRequire("@/lib/error-i18n");
  const i18n = appRequire("@/lib/i18n");
  const tampered =
    "trap-1（锚点XNWH，前0/后286/要求12）锚点置首、置尾或严重错位；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为正则劫持。";
  const splice =
    "trap-1（锚点QZ7K，gap=3.25）在锚点边界前后检测到独立数字流拼接；该报告生成于确认陷阱上线前，按现行规则会补发确认陷阱，历史重评据此认定为混合劫持。";
  for (const lang of ["en", "ja", "ko", "ru", "zh-Hant"]) {
    const tr = (s, v) => i18n.translate(lang, s, v);
    const a = translateError(tampered, tr);
    const b = translateError(splice, tr);
    assert.notEqual(a, tampered);
    assert.notEqual(b, splice);
    assert.match(a, /trap-1/);
    assert.match(a, /XNWH/);
    assert.match(a, /286/);
    assert.match(b, /QZ7K/);
    assert.match(b, /3\.25/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(a + b, CJK, `CJK leak in ${lang} legacy trap detail`);
    }
  }
});
