const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");
const appRequire = require("./app-require.cjs");

function loadPelicanModule(lang = "zh") {
  const i18n = appRequire("@/lib/i18n");
  const mockI18n = {
    ...i18n,
    useI18n: () => ({
      lang,
      follow: false,
      locale: i18n.intlLocale(lang),
      t: (source, vars) => i18n.translate(lang, source, vars),
      setLang: () => {},
    }),
  };
  const mockLink = ({ href, children, ...props }) => React.createElement("a", { href, ...props }, children);
  const source = fs.readFileSync(path.join(__dirname, "../components/PelicanDeck.tsx"), "utf8");
  const compiled = ts.transpileModule(source, {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      jsx: ts.JsxEmit.ReactJSX,
      esModuleInterop: true,
    },
  }).outputText;
  const scope = {
    exports: {},
    module: { exports: {} },
    require: (name) => {
      if (name === "@/lib/i18n") return mockI18n;
      if (name === "next/link") return { __esModule: true, default: mockLink };
      return appRequire(name);
    },
    URL,
    URLSearchParams,
  };
  scope.module.exports = scope.exports;
  vm.runInNewContext(compiled, scope);
  return scope.module.exports;
}

function loadPelicanDeck(lang = "zh") {
  return loadPelicanModule(lang).default;
}

const sampleHTML = `<!DOCTYPE html><html><body><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 640 360"><circle cx="100" cy="100" r="40"/></svg></body></html>`;

const samplePelican = {
  status: "ok",
  has_svg: true,
  has_animation: true,
  element_count: 14,
  html_bytes: 2048,
  viewbox: "0 0 640 360",
  ms: 4820,
  palette: ["#e0f2fe", "#dc2626", "#f59e0b"],
  kline_binding: {
    mode: "kline_vision",
    expected: "1864",
    vision_answer: "1864",
    found: true,
    placement: "integrated",
    status: "integrated",
  },
  jev_flags: [
    {
      code: "template_clone",
      severity: "warn",
      title: "SVG 骨架与历史样本高度雷同",
      detail: "与历史报告 11111111 的 SVG 结构骨架相似度达 97.5%，疑似静态模板或缓存复用。",
    },
  ],
  best_match: {
    report_id: "11111111111111111111111111111111",
    model: "claude-opus-5",
    similarity: 54.0,
    same_model: true,
    score: 96,
  },
  same_model_count: 2,
};

const sampleGallery = {
  report_id: "44444444444444444444444444444444",
  model: "claude-opus-5",
  mine: {
    report_id: "44444444444444444444444444444444",
    model: "claude-opus-5",
    created_at: "2026-12-14T15:00:00Z",
    score: 98,
    same_model: true,
    has_svg: true,
    has_animation: true,
    element_count: 14,
    html_bytes: 2048,
    palette: ["#e0f2fe", "#dc2626"],
    html: sampleHTML,
  },
  best_match: {
    report_id: "11111111111111111111111111111111",
    model: "claude-opus-5",
    created_at: "2026-12-14T14:00:00Z",
    score: 96,
    similarity: 96.4,
    same_model: true,
    has_svg: true,
    has_animation: true,
    element_count: 12,
    html_bytes: 1900,
    palette: ["#bae6fd", "#ef4444"],
    html: sampleHTML,
  },
  peers: [
    // Duplicate of best_match must be deduplicated in slide list
    {
      report_id: "11111111111111111111111111111111",
      model: "claude-opus-5",
      created_at: "2026-12-14T14:00:00Z",
      score: 96,
      similarity: 96.4,
      same_model: true,
      has_svg: true,
      has_animation: true,
      element_count: 12,
      html_bytes: 1900,
      palette: ["#bae6fd", "#ef4444"],
      html: sampleHTML,
    },
    {
      report_id: "22222222222222222222222222222222",
      model: "claude-opus-5",
      created_at: "2026-12-14T13:00:00Z",
      score: 91,
      similarity: 67.8,
      same_model: true,
      has_svg: true,
      has_animation: true,
      element_count: 10,
      html_bytes: 1700,
      palette: ["#fef3c7", "#16a34a"],
      html: sampleHTML,
    },
  ],
  same_model_total: 2,
};

test("PelicanDeck enforces opaque sandbox iframe, >90% code-similarity threshold, live header sync, and zero CJK leaks in en/ru", () => {
  for (const lang of ["zh", "en", "ru"]) {
    const PelicanDeck = loadPelicanDeck(lang);
    const html = renderToStaticMarkup(
      React.createElement(PelicanDeck, {
        reportId: sampleGallery.report_id,
        model: "claude-opus-5",
        pelican: samplePelican,
        initialGallery: sampleGallery,
      }),
    );

    assert.match(html, /id="card-pelican"/);
    assert.match(html, /sandbox="allow-scripts"/);
    assert.doesNotMatch(html, /allow-same-origin/);
    assert.match(html, /referrerPolicy="no-referrer"|referrerpolicy="no-referrer"/i);
    // Deduplicated slide count: mine + best_match (>90%) + 1 distinct peer = 3 (not 4)
    assert.match(html, /1 \/ 3/);
    // Header must use live gallery best_match (96%) instead of stale pelican.best_match (54%)
    assert.match(html, /96%/);
    assert.doesNotMatch(html, /54%/);
    // Peer with <=90% similarity (67.8%) must NOT render a noisy 68% similarity chip
    assert.doesNotMatch(html, /68%/);
    assert.match(html, /1864/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(html, /[\u4e00-\u9fff]/, `Unexpected CJK leak in ${lang} PelicanDeck HTML`);
    }
  }
});

test("PelicanDeck hides best_match header pill and slide when all peers are <=90% code similarity", () => {
  const PelicanDeck = loadPelicanDeck("zh");
  const html = renderToStaticMarkup(
    React.createElement(PelicanDeck, {
      reportId: sampleGallery.report_id,
      model: "claude-opus-5",
      pelican: samplePelican, // carries stale 54% best_match
      initialGallery: {
        ...sampleGallery,
        best_match: { ...sampleGallery.best_match, similarity: 78.4 },
        peers: [{ ...sampleGallery.peers[1], similarity: undefined }],
      },
    }),
  );
  assert.doesNotMatch(html, /最高相似|54%|78%/);
  // Same-model peer still appears in slide deck as slide 2 (mine + 1 peer)
  assert.match(html, /1 \/ 2/);
  assert.match(html, /同模型/);
});

test("PelicanDeck renders invalid_svg state and single-slide empty-peer notice cleanly", () => {
  const PelicanDeck = loadPelicanDeck("en");
  const invalidHtml = renderToStaticMarkup(
    React.createElement(PelicanDeck, {
      model: "claude-opus-5",
      pelican: {
        status: "invalid_svg",
        has_svg: false,
        has_animation: false,
        element_count: 0,
        html_bytes: 0,
        ms: 1200,
        kline_binding: { mode: "kline_vision", found: false, placement: "missing", status: "missing" },
        same_model_count: 0,
        note: "模型未返回有效的内联 SVG 鹈鹕动画代码。",
      },
    }),
  );
  assert.match(invalidHtml, /No valid inline SVG returned/);
  assert.doesNotMatch(invalidHtml, /[\u4e00-\u9fff]/);

  const soloHtml = renderToStaticMarkup(
    React.createElement(PelicanDeck, {
      reportId: sampleGallery.report_id,
      model: "claude-opus-5",
      pelican: { ...samplePelican, best_match: null, jev_flags: [], same_model_count: 0 },
      initialGallery: { ...sampleGallery, best_match: null, peers: [], same_model_total: 0 },
    }),
  );
  assert.match(soloHtml, /No other public pelican artworks yet/);
  assert.doesNotMatch(soloHtml, /[\u4e00-\u9fff]/);
});

test("stepPelicanSlideIndex cycles peers without getting stuck at index 0 in compare mode", () => {
  const { stepPelicanSlideIndex } = loadPelicanModule("zh");
  // Single mode cycles 0 -> 1 -> 2 -> 0 and 0 -> 2 -> 1 -> 0.
  assert.equal(stepPelicanSlideIndex(0, 3, 1, false), 1);
  assert.equal(stepPelicanSlideIndex(2, 3, 1, false), 0);
  assert.equal(stepPelicanSlideIndex(0, 3, -1, false), 2);
  // Compare mode cycles strictly among peers 1..len-1 (never landing on 0).
  assert.equal(stepPelicanSlideIndex(1, 3, -1, true), 2);
  assert.equal(stepPelicanSlideIndex(2, 3, 1, true), 1);
  assert.equal(stepPelicanSlideIndex(1, 3, 1, true), 2);
  assert.equal(stepPelicanSlideIndex(0, 3, 1, true), 2);
  assert.equal(stepPelicanSlideIndex(1, 2, 1, true), 1);
  assert.equal(stepPelicanSlideIndex(0, 1, 1, true), 0);
});

test("PelicanDeck renders blocked status and integrated_model_sum chip cleanly without CJK leaks", () => {
  for (const lang of ["zh", "en", "ru"]) {
    const PelicanDeck = loadPelicanDeck(lang);
    const blockedHtml = renderToStaticMarkup(
      React.createElement(PelicanDeck, {
        model: "claude-opus-5",
        pelican: {
          status: "blocked",
          has_svg: false,
          has_animation: false,
          element_count: 0,
          html_bytes: 0,
          ms: 0,
          same_model_count: 0,
          note: "目标域名命中已确认针对本站作假规则（evil.example），未发起上游请求，直接按 0 分处置。",
        },
      }),
    );
    assert.doesNotMatch(blockedHtml, /Pending check|待核验|No valid inline SVG/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(blockedHtml, /[\u4e00-\u9fff]/, `Unexpected CJK leak in ${lang} blocked PelicanDeck`);
    }

    const carriedHtml = renderToStaticMarkup(
      React.createElement(PelicanDeck, {
        reportId: sampleGallery.report_id,
        model: "claude-opus-5",
        pelican: {
          ...samplePelican,
          kline_binding: {
            mode: "kline_vision",
            expected: "1900",
            vision_answer: "1864",
            found: true,
            placement: "integrated",
            status: "integrated_model_sum",
          },
        },
        initialGallery: sampleGallery,
      }),
    );
    assert.match(carriedHtml, /1864 \/ 1900/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(carriedHtml, /[\u4e00-\u9fff]/, `Unexpected CJK leak in ${lang} carried-sum PelicanDeck`);
    }
  }
});

test("PelicanDeck renders randomized prompt_elements strip cleanly across all 6 locales with zero CJK leaks in en/ko/ru", () => {
  const sampleElements = [
    { category: "头饰", label: "复古飞行员护目镜" },
    { category: "载物", label: "探出头的橘色小猫" },
    { category: "场景", label: "霓虹闪烁的赛博雨夜街头" },
    { category: "车饰", label: "车把垂挂的彩纸风车" },
    { category: "动态", label: "随风向后飘动的长围巾" },
  ];
  for (const lang of ["zh", "en", "zh-Hant", "ja", "ko", "ru"]) {
    const PelicanDeck = loadPelicanDeck(lang);
    const html = renderToStaticMarkup(
      React.createElement(PelicanDeck, {
        reportId: sampleGallery.report_id,
        model: "gpt-6.3-astra",
        pelican: { ...samplePelican, prompt_elements: sampleElements },
        initialGallery: sampleGallery,
      }),
    );
    assert.match(html, /pelican-elements/);
    assert.match(html, /pelican-el-chip/);
    if (lang === "zh") {
      assert.match(html, /复古飞行员护目镜/);
      assert.match(html, /探出头的橘色小猫/);
    }
    if (lang === "en") {
      assert.match(html, /Vintage aviator goggles/);
      assert.match(html, /Peeking ginger kitten/);
    }
    if (lang === "en" || lang === "ko" || lang === "ru") {
      assert.doesNotMatch(html, /[\u4e00-\u9fff]/, `Unexpected CJK leak in ${lang} PelicanDeck prompt_elements`);
    }
  }
});
