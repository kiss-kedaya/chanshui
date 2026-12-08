const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");
const appRequire = require("./app-require.cjs");

function loadComponent(relPath) {
  const file = path.join(__dirname, "..", relPath);
  const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  const scope = { exports: {}, require: (name) => appRequire(name, path.dirname(file)) };
  vm.runInNewContext(compiled, scope, { filename: file });
  return scope.exports;
}

test("estimateAuditTokens adjusts dynamically by model family and toggles", () => {
  const { estimateAuditTokens, formatTokenRange, formatTokenCount, formatTokenTotal, formatCompactTokens } =
    appRequire("@/lib/token-usage");

  const baseGpt = estimateAuditTokens({
    claude: false,
    iqVisionOnly: false,
    cache: false,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(baseGpt.minK, 28);
  assert.equal(baseGpt.maxK, 65);

  const baseClaude = estimateAuditTokens({
    claude: true,
    iqVisionOnly: false,
    cache: false,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(baseClaude.minK, 32);
  assert.equal(baseClaude.maxK, 75);

  const iqOnly = estimateAuditTokens({
    claude: true,
    iqVisionOnly: true,
    cache: true,
    conversation: true,
    claudeDeep: true,
    forceCache: true,
  });
  assert.equal(iqOnly.minK, 12);
  assert.equal(iqOnly.maxK, 28);

  const withCache = estimateAuditTokens({
    claude: false,
    iqVisionOnly: false,
    cache: true,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(withCache.minK, 43);
  assert.equal(withCache.maxK, 90);

  const withConvAndExtras = estimateAuditTokens({
    claude: true,
    iqVisionOnly: false,
    cache: true, // ignored when conversation is enabled
    conversation: true,
    claudeDeep: true,
    forceCache: true,
  });
  assert.equal(withConvAndExtras.minK, 182);
  assert.equal(withConvAndExtras.maxK, 285);

  assert.equal(formatTokenRange(12, 28, "zh"), "≈ 1.2–2.8 万 token");
  assert.equal(formatTokenRange(32, 75, "en"), "~32k–75k tokens");
  assert.equal(formatTokenRange(30, 70, "zh-Hant"), "≈ 3–7 萬 token");
  assert.equal(formatTokenRange(32, 75, "ja"), "約 3.2–7.5 万 token");
  assert.equal(formatTokenRange(32, 75, "ko"), "약 3.2–7.5만 토큰");
  assert.equal(formatTokenRange(32, 75, "ru"), "≈ 32k–75k токенов");

  assert.equal(formatTokenCount(42300, "zh", "zh-CN"), "4.2 万");
  assert.equal(formatTokenCount(42300, "en", "en-US"), "42.3k");
  assert.equal(formatTokenCount(8540, "en", "en-US"), "8,540");

  assert.equal(formatTokenTotal(42300, "zh", "zh-CN"), "4.2 万 token");
  assert.equal(formatTokenTotal(42300, "en", "en-US"), "42.3k tokens");
  assert.equal(formatTokenTotal(42300, "ko", "ko-KR"), "4.2만 토큰");
  assert.equal(formatTokenTotal(42300, "ru", "ru-RU"), "42.3k токенов");

  assert.equal(formatCompactTokens(42300, "zh"), "4.2万 tok");
  assert.equal(formatCompactTokens(42300, "en"), "42.3k tok");
  assert.equal(formatCompactTokens(3850, "zh"), "3.9k tok");
  assert.equal(formatCompactTokens(640, "zh"), "640 tok");
});

test("ScoreHero displays measured token usage breakdown when verdict.usage is present", () => {
  const ScoreHero = loadComponent("components/ScoreHero.tsx").default;
  const baseVerdict = {
    total: {
      score: 94,
      max: 100,
      reason: "",
      parts: [
        { key: "iq", label: "推理表现", applicable: true, known: true, points: 94, max_points: 100, weight: 100, coefficient: 100, contribution: 94 },
      ],
    },
    iq: { score: 94, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
    fingerprint: null,
    injection: null,
    hidden: null,
    thinking: null,
  };

  const withoutUsage = renderToStaticMarkup(
    React.createElement(ScoreHero, {
      verdict: baseVerdict,
      fp: { state: "unknown" },
      claude: false,
      loading: false,
    }),
  );
  assert.ok(!withoutUsage.includes("sh-usage"));

  const withUsage = renderToStaticMarkup(
    React.createElement(ScoreHero, {
      verdict: {
        ...baseVerdict,
        usage: {
          input_tokens: 12400,
          output_tokens: 3200,
          cache_read_tokens: 21000,
          cache_write_tokens: 5800,
          total_tokens: 42400,
          requests: 37,
        },
      },
      fp: { state: "unknown" },
      claude: false,
      loading: false,
    }),
  );
  assert.match(withUsage, /class="sh-usage"/);
  assert.match(withUsage, /4\.2 万 token/);
  assert.match(withUsage, /12,400/);
  assert.match(withUsage, /3,200/);
  assert.match(withUsage, /21,000/);
  assert.match(withUsage, /5,800/);
  assert.match(withUsage, /37 次请求/);
});
