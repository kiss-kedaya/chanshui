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

test("estimateAuditTokens unifies presets, model tiers, USD ranges, and option deltas", () => {
  const {
    AUDIT_PRESETS,
    EXTRA_OPTION_TOKENS,
    modelPriceTier,
    estimateAuditTokens,
    estimateDurationKey,
    formatTokenRange,
    formatTokenRangeCompact,
    formatTokenDelta,
    formatCostRange,
    formatTokenCount,
    formatTokenTotal,
    formatCompactTokens,
  } = appRequire("@/lib/token-usage");

  assert.deepEqual(
    Array.from(AUDIT_PRESETS, (p) => p.id),
    ["fast", "standard", "deep"],
  );

  // Single-source arithmetic invariant: standard + conversation + claudeDeep + forceCache === deep
  assert.equal(
    AUDIT_PRESETS[1].tokens.minK +
      EXTRA_OPTION_TOKENS.conversation.minK +
      EXTRA_OPTION_TOKENS.claudeDeep.minK +
      EXTRA_OPTION_TOKENS.forceCache.minK,
    AUDIT_PRESETS[2].tokens.minK,
  );
  assert.equal(
    AUDIT_PRESETS[1].tokens.maxK +
      EXTRA_OPTION_TOKENS.conversation.maxK +
      EXTRA_OPTION_TOKENS.claudeDeep.maxK +
      EXTRA_OPTION_TOKENS.forceCache.maxK,
    AUDIT_PRESETS[2].tokens.maxK,
  );

  const fastDefault = estimateAuditTokens({
    preset: "fast",
    claude: false,
    iqVisionOnly: false,
    cache: false,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(fastDefault.minK, 15);
  assert.equal(fastDefault.maxK, 30);
  assert.equal(formatCostRange(fastDefault.minUSD, fastDefault.maxUSD, "zh"), "约 $0.05–$0.2");

  const standardDefault = estimateAuditTokens({
    preset: "standard",
    claude: false,
    iqVisionOnly: false,
    cache: false,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(standardDefault.minK, 60);
  assert.equal(standardDefault.maxK, 120);
  assert.equal(formatCostRange(standardDefault.minUSD, standardDefault.maxUSD, "zh"), "约 $0.3–$1.2");

  const deepClaude = estimateAuditTokens({
    preset: "deep",
    model: "claude-sonnet-5-5",
    claude: true,
    iqVisionOnly: false,
    cache: false,
    conversation: true,
    claudeDeep: true,
    forceCache: true,
  });
  assert.equal(deepClaude.minK, 150);
  assert.equal(deepClaude.maxK, 280);
  assert.equal(formatCostRange(deepClaude.minUSD, deepClaude.maxUSD, "zh"), "约 $1.0–$3.5");
  assert.equal(formatCostRange(deepClaude.minUSD, deepClaude.maxUSD, "en"), "~$1.0–$3.5");

  const deepBudgetNonClaude = estimateAuditTokens({
    preset: "deep",
    model: "deepseek-chat",
    claude: false,
    iqVisionOnly: false,
    cache: false,
    conversation: true,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(deepBudgetNonClaude.minK, 85);
  assert.equal(deepBudgetNonClaude.maxK, 165);
  assert.equal(deepBudgetNonClaude.tier, "budget");
  assert.ok(deepBudgetNonClaude.maxUSD < standardDefault.maxUSD);

  const fastFlagship = estimateAuditTokens({
    preset: "fast",
    model: "claude-opus-4-6",
    claude: true,
    iqVisionOnly: false,
    cache: false,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(fastFlagship.tier, "flagship");
  assert.ok(fastFlagship.minUSD > fastDefault.minUSD);

  assert.equal(modelPriceTier(""), "standard");
  assert.equal(modelPriceTier("deepseek-reasoner"), "budget");
  assert.equal(modelPriceTier("kimi-k2.5"), "budget");
  assert.equal(modelPriceTier("claude-haiku-4-5"), "budget");
  assert.equal(modelPriceTier("gpt-4o-mini"), "budget");
  assert.equal(modelPriceTier("claude-sonnet-5-5"), "standard");
  assert.equal(modelPriceTier("gpt-5.4"), "standard");
  assert.equal(modelPriceTier("claude-opus-5"), "flagship");
  assert.equal(modelPriceTier("o3-pro"), "flagship");

  const iqOnly = estimateAuditTokens({
    preset: "fast",
    claude: true,
    iqVisionOnly: true,
    cache: true,
    conversation: true,
    claudeDeep: true,
    forceCache: true,
  });
  assert.equal(iqOnly.minK, 20);
  assert.equal(iqOnly.maxK, 45);

  const withCache = estimateAuditTokens({
    preset: "standard",
    claude: false,
    iqVisionOnly: false,
    cache: true,
    conversation: false,
    claudeDeep: false,
    forceCache: false,
  });
  assert.equal(withCache.minK, 75);
  assert.equal(withCache.maxK, 145);

  const withConvAndExtras = estimateAuditTokens({
    preset: "standard",
    claude: true,
    iqVisionOnly: false,
    cache: true, // ignored when conversation is enabled
    conversation: true,
    claudeDeep: true,
    forceCache: true,
  });
  assert.equal(withConvAndExtras.minK, 150);
  assert.equal(withConvAndExtras.maxK, 280);

  assert.equal(
    estimateDurationKey({ preset: "fast", iqVisionOnly: false, conversation: false, claudeDeep: false, claude: false }),
    "约 30 秒",
  );
  assert.equal(
    estimateDurationKey({ preset: "standard", iqVisionOnly: false, conversation: false, claudeDeep: false, claude: false }),
    "约 2 分钟",
  );
  assert.equal(
    estimateDurationKey({ preset: "deep", iqVisionOnly: false, conversation: true, claudeDeep: true, claude: true }),
    "约 3–5 分钟",
  );
  assert.equal(
    estimateDurationKey({ preset: "standard", iqVisionOnly: true, conversation: false, claudeDeep: false, claude: false }),
    "约 1 分钟",
  );

  assert.equal(formatTokenRangeCompact(15, 30, "zh"), "≈ 1.5–3 万 tok");
  assert.equal(formatTokenRangeCompact(60, 120, "en"), "~60k–120k tok");
  assert.equal(formatTokenDelta(45, 80, "zh"), "+4.5–8 万");
  assert.equal(formatTokenDelta(45, 80, "en"), "+45k–80k");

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
