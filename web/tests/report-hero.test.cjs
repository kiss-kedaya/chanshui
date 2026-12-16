const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");

function loadModule(filename) {
  const source = fs.readFileSync(path.join(__dirname, filename), "utf8");
  const compiled = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  const scope = { exports: {}, require: (name) => require("./app-require.cjs")(name) };
  vm.runInNewContext(compiled, scope);
  return scope.exports;
}
const ResultCards = loadModule("../components/ResultCards.tsx").default;

const part = (key, contribution, coefficient, extra = {}) => ({
  key, label: key, applicable: true, known: true, points: 0, max_points: 1,
  weight: coefficient, coefficient, contribution, ...extra,
});
const verdict = (over = {}) => ({
  total: {
    score: 96, max: 100, reason: "",
    parts: [part("fingerprint", 21, 21), part("iq", 28, 28), part("injection", 15, 15), part("tools", 11, 11), part("thinking", 8, 8)],
  },
  fingerprint: { family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-opus-5-5", top_prob: 1, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
  injection: { inj: 0, slope: 0, r2: null, max_residual: null, reliable: true, score: 10, max_score: 10, note: "", points: [], cache_header: "" },
  thinking: { pass: true, score: 12, max_score: 12, signature_present: true, original_replay: true, tamper_rejected: true, tamper_status: 400, think_len: 10, sig_len: 10, reason: "", thinking_text: "", signature: "", answer: "" },
  iq: { score: 100, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
  tools: { status: "pass", pass: true, reason: "", protocol: "anthropic" },
  ...over,
});
const render = (v, props = {}) =>
  renderToStaticMarkup(React.createElement(ResultCards, { verdict: v, model: "claude-opus-5-5", ...props }));

test("the verdict hero leads the report with a headline, number and one row per scored section", () => {
  const html = render(verdict());
  assert.match(html, /<section class="result-card score-hero" data-level="ok"/);
  assert.match(html, /<p class="sh-headline">未发现掺水迹象<\/p>/);
  assert.match(html, /sh-number tone-ok/);
  assert.equal((html.match(/class="sh-part"/g) || []).length, 5);
  assert.ok(html.indexOf("score-hero") < html.indexOf("group-identity"));
});

test("evidence is grouped in a fixed order and the cache group only exists when there is cache evidence", () => {
  const html = render(verdict());
  assert.ok(html.indexOf("group-identity") < html.indexOf("group-ability"));
  assert.ok(!html.includes("group-cache"));
  assert.ok(!html.includes("card-number"));
  const cache = { status: "pass", pass: true, reason: "", first: null, second: null, expected_read: 0, actual_read: 0, delta: 0, protocol: "" };
  const withCache = render(verdict({ cache }));
  assert.ok(withCache.indexOf("group-ability") < withCache.indexOf("group-cache"));
  const forced = render(verdict({ force_cache: { steps: [], forced: true, conclusion: "强制写缓存", note: "" } }));
  assert.ok(forced.includes("group-cache"));
  // Non-Claude models never see Claude-only cards or the channel row.
  const gpt = render(verdict(), { model: "gpt-6-astra" });
  assert.ok(!gpt.includes("sh-channel"));
  assert.ok(!gpt.includes("思维链回传"));
});

test("a confirmed swap turns the hero red and takes the fingerprint points off the row", () => {
  const swapped = verdict({
    fingerprint: { ...verdict().fingerprint, top_model: "claude-haiku-4-5", top_prob: 0.9999 },
  });
  const html = render(swapped, { model: "claude-opus-4-6" });
  assert.match(html, /data-level="fake"/);
  assert.match(html, /<p class="sh-headline">疑似掺水<\/p>/);
  assert.match(html, /指纹显示实际是 claude-haiku-4-5（100\.0%）/);
  assert.match(html, /sh-number tone-bad/);
  assert.match(html, /<span>fingerprint<\/span><b>0\/21<\/b>/);
});

test("while the audit runs the hero slot is reserved; without a total on a finished report it is absent", () => {
  const running = render({ ...verdict(), total: null }, { loading: true });
  assert.match(running, /score-hero is-pending/);
  assert.match(running, /aria-busy="true"/);
  assert.ok(!render({ ...verdict(), total: null }).includes("score-hero"));
  // With probe counts the slot doubles as the progress readout.
  const counted = render({ ...verdict(), total: null }, { loading: true, progress: { done: 12, total: 26 } });
  assert.match(counted, /正在收集证据<span class="sh-count">12 \/ 26<\/span>/);
  assert.match(counted, /aria-valuenow="12"/);
  assert.match(counted, /transform:scaleX\(0\.4615/);
  // Zero probes (not created yet) falls back to the skeleton instead of dividing by zero.
  const empty = render({ ...verdict(), total: null }, { loading: true, progress: { done: 0, total: 0 } });
  assert.ok(!empty.includes("progressbar"));
});

test("Claude reports show the channel line, or tell the reader how to get it", () => {
  const without = render(verdict());
  assert.match(without, /sh-channel-label">Claude 渠道</);
  assert.match(without, /勾选「Claude 深度体检」/);
  const deep = verdict({
    claude_deep: {
      note: "",
      checks: [
        { name: "signature_fresh", title: "现签 / 复签", pass: true },
        { name: "hi_usage", title: "hi 用量指纹", pass: true },
        { name: "injection", title: "行为注入", pass: false, detail: "检出 Claude Code（ccmax）；NOTE=x" },
      ],
    },
  });
  const html = render(deep);
  assert.ok(!html.includes("勾选「Claude 深度体检」"));
  assert.match(html, /data-state="ok"><i>现签<\/i><b>是<\/b>/);
  assert.match(html, /data-state="no"><i>0 注入<\/i><b>否<\/b>/);
  assert.match(html, /data-state="warn"><i>ccmax<\/i><b>是<\/b>/);
  assert.match(html, /data-level="caution"/);
});

test("worst case: many findings are capped, hostile text stays inert, unknown sections show a dash", () => {
  const checks = Array.from({ length: 6 }, (_, i) => ({
    name: "c" + i, title: "检查" + i, pass: false, detail: i === 0 ? "<script>alert(1)</script>" : "x".repeat(300),
  }));
  const html = render(verdict({ claude_deep: { checks, note: "" } }));
  assert.equal((html.match(/data-tone="warn"/g) || []).length, 4);
  assert.match(html, /另有 2 项，见下方各卡片/);
  assert.ok(!html.includes("<script>alert(1)"));
  assert.ok(html.includes("&lt;script&gt;"));
  // The hero clips long upstream text; the full text lives in the card below.
  assert.ok(!html.slice(0, html.indexOf("group-identity")).includes("x".repeat(100)));
  const unknown = verdict();
  unknown.total.parts[1] = part("iq", 0, 28, { known: false });
  const dash = render(unknown);
  assert.match(dash, /data-state="none"[^>]*><span>iq<\/span><b>—<\/b>/);
});

test("a tampered-signature probe that hit an outage is not reported as accepted", () => {
  const outage = verdict({ thinking: { ...verdict().thinking, tamper_rejected: false, tamper_status: 503 } });
  const html = render(outage);
  assert.match(html, /<i>篡改<\/i><b class="skip">HTTP 503<\/b>/);
  assert.ok(!html.includes("被接受"));
  const accepted = verdict({ thinking: { ...verdict().thinking, tamper_rejected: false, tamper_status: 200 } });
  assert.match(render(accepted), /<i>篡改<\/i><b class="no">被接受<\/b>/);
});

test("the protocol checks are their own scored card, with the pass count and one row per probe", () => {
  const strictness = [
    { name: "missing_max_tokens", title: "缺 max_tokens", status: 400, pass: true },
    { name: "zero_max_tokens", title: "max_tokens=0", status: 200, pass: false },
    { name: "system_role", title: "system role 注入", status: 0, pass: false, skipped: true },
  ];
  const v = verdict({ thinking: { ...verdict().thinking, strictness } });
  v.total.parts.push(part("strictness", 6, 8));
  const html = render(v);
  assert.match(html, /<h3>协议校验<\/h3>/);
  assert.match(html, /<strong class="warn">1 \/ 2<\/strong>/);
  assert.match(html, /<i>缺 max_tokens<\/i><b class="ok">已拒绝<\/b>/);
  assert.match(html, /<i>max_tokens=0<\/i><b class="no">未拒绝 200<\/b>/);
  assert.match(html, /<i>system role 注入<\/i><b class="skip">跳过<\/b>/);
  assert.match(html, /score-chip[^>]*>6\/8<\/b>/);
  // The thinking card no longer carries a duplicate chip or fold for them.
  assert.ok(!html.includes("协议校验明细"));
  // No probes recorded, no card.
  assert.ok(!render(verdict()).includes("<h3>协议校验</h3>"));
});

test("deep audit and forced cache show their share of the total and the measured tiers", () => {
  const v = verdict({
    claude_deep: { note: "", checks: [{ name: "hi_usage", title: "hi 用量指纹", pass: true }] },
    force_cache: { steps: [], forced: false, tier_5m: true, tier_1h: false, conclusion: "透传", note: "" },
  });
  v.total.parts.push(part("deep", 8, 10), part("forcecache", 3, 4));
  const html = render(v);
  assert.match(html, /<h3>Claude 深度体检<\/h3><span class="rc-score"><b class="score-chip"[^>]*>8\/10<\/b>/);
  assert.match(html, /<h3>强制缓存检测<\/h3><span class="rc-score"><b class="score-chip"[^>]*>3\/4<\/b>/);
  assert.match(html, /<i>无参数写缓存<\/i><b class="ok">不会<\/b>/);
  assert.match(html, /<i>5 分钟档<\/i><b class="ok">生效<\/b>/);
  assert.match(html, /<i>1 小时档<\/i><b class="no">未生效<\/b>/);
  // A forced upstream has no tier measurements to show.
  const forced = render(verdict({ force_cache: { steps: [], forced: true, conclusion: "强制", note: "" } }));
  assert.match(forced, /<i>无参数写缓存<\/i><b class="no">会（强制）<\/b>/);
  assert.ok(!forced.includes("5 分钟档"));
});

test("anti-cheat verdict switches hero headline and renders dedicated evidence card", () => {
  const v = verdict({
    anticheat: {
      detected: true,
      confirmed_count: 1,
      penalized_parts: ["fingerprint"],
      summary: "检测到 1 项针对性作假证据",
      signals: [
        { code: "fp_static_replay", section: "fingerprint", severity: "confirmed", title: "数字指纹跨样本静态数组回放", detail: "numeric-1 与 numeric-2 出现连续 300 个相同数字" },
      ],
    },
  });
  v.total.parts[0] = part("fingerprint", 0, 21);
  v.total.score = 75;
  const html = render(v);
  assert.match(html, /data-level="fake"/);
  assert.match(html, /<p class="sh-headline">检测到针对性作假<\/p>/);
  assert.match(html, /class="result-card anticheat-card"/);
  assert.ok(!html.includes("/blacklist"));
  assert.match(html, /<span>fingerprint<\/span><b>0\/21<\/b>/);
});

test("blocked-domain zero-request verdict renders cleanly without throwing", () => {
  const blocked = {
    total: {
      score: 0, max: 100, reason: "",
      parts: [part("fingerprint", 0, 36), part("iq", 0, 24), part("vision", 0, 15), part("injection", 0, 13), part("tools", 0, 12)],
    },
    anticheat: {
      detected: true,
      confirmed_count: 1,
      penalized_parts: ["fingerprint", "iq", "vision", "injection", "tools", "web", "thinking", "cache"],
      summary: "目标域名命中已确认针对本站作假规则（jaaak.cc），未发起上游请求，直接按 0 分处置。",
      signals: [{ code: "domain_blocked_zero_score", section: "domain", severity: "confirmed", title: "已知针对性作假站点（直接判 0 分）", detail: "命中域名规则 jaaak.cc" }],
    },
    fingerprint: { basis: "numeric", family: "unknown", family_name: "命中作假站点规则", family_prob: 0, top_model: "", top_prob: 0, results: [], used_outputs: 0, low_confidence: false, evidence: [], note: "已跳过" },
    injection: { inj: 0, slope: 0, r2: null, max_residual: null, cache_header: "", score: 0, max_score: 10, reliable: false, note: "已跳过", points: [] },
    iq: { score: 0, max: 100, paper_max: 0, complete: true, per_question: [], note: "已跳过" },
    vision: { score: 0, max: 100, recognized: false, recognized_score: 0, recognized_max: 50, answer_score: 0, answer_max: 50, correct: false, note: "已跳过" },
    tools: { status: "blocked", pass: false, reason: "已跳过", protocol: "anthropic" },
    thinking: { pass: false, score: 0, max_score: 12, signature_present: false, think_len: 0, sig_len: 0, reason: "已跳过", thinking_text: "", signature: "", answer: "" },
  };
  const html = render(blocked);
  assert.match(html, /data-level="fake"/);
  assert.match(html, /站点规则/);
  assert.match(html, /已知针对性作假站点（直接判 0 分）/);
  assert.ok(!html.includes("/blacklist"));
});

test("iq_vision_only scoped report hides unselected cards and Claude channel bar", () => {
  const scoped = {
    sections: ["iq", "vision"],
    total: {
      score: 92,
      max: 100,
      reason: "",
      parts: [
        part("fingerprint", 0, 0, { applicable: false, known: false }),
        part("iq", 54, 62),
        part("vision", 38, 38),
        part("injection", 0, 0, { applicable: false, known: false }),
        part("tools", 0, 0, { applicable: false, known: false }),
        part("thinking", 0, 0, { applicable: false, known: false }),
      ],
    },
    iq: { score: 87, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
    vision: {
      score: 100,
      max: 100,
      recognized: true,
      recognized_score: 50,
      recognized_max: 50,
      answer_score: 50,
      answer_max: 50,
      correct: true,
    },
    fingerprint: null,
    injection: null,
    hidden: null,
    thinking: null,
  };
  const html = render(scoped, "claude-opus-5-5");
  assert.match(html, /本次仅检测识图与推理，未发现异常。这不是型号证明。/);
  assert.match(html, /推理表现/);
  assert.match(html, /识图能力/);
  assert.ok(!html.includes("group-identity"));
  assert.ok(!html.includes("模型指纹归因"));
  assert.ok(!html.includes("注入大小"));
  assert.ok(!html.includes("思维链回传"));
  assert.ok(!html.includes("工具调用检测"));
  assert.ok(!html.includes("联网检测"));
  assert.ok(!html.includes("知识截止日期"));
  assert.ok(!html.includes("sh-channel"));
});

test("token_inflation card renders 3-tier table and breaks green verdict when inflated", () => {
  const withInflation = verdict({
    token_inflation: {
      status: "inflated",
      reason: "总输入 +50.1%，总输出 +50.0%；存在明显 token 膨胀（暂不计分）。",
      method: "deepseek_heuristic_v1",
      formula: "英文字符 ≈ 0.3 token，中文字符 ≈ 0.6 token",
      total_estimated_input: 3115,
      total_reported_input: 4674,
      input_inflation_pct: 50.0,
      delta_input_inflation_pct: 50.1,
      total_estimated_output: 1952,
      total_reported_output: 2928,
      output_inflation_pct: 50.0,
      rounds: [
        {
          index: 1,
          range: "10-100",
          target_input: 45,
          target_output: 55,
          input_chars: 130,
          estimated_input: 39,
          reported_input: 59,
          input_reported: true,
          input_ratio: 1.5128,
          input_inflation_pct: 51.3,
          output_chars: 240,
          estimated_output: 72,
          reported_output: 108,
          output_reported: true,
          output_ratio: 1.5,
          output_inflation_pct: 50.0,
          ms: 1200,
        },
        {
          index: 2,
          range: "100-1000",
          target_input: 450,
          target_output: 360,
          input_chars: 1493,
          estimated_input: 448,
          reported_input: 672,
          input_reported: true,
          input_ratio: 1.5,
          input_inflation_pct: 50.0,
          delta_estimated_input: 409,
          delta_reported_input: 613,
          delta_input_inflation_pct: 49.9,
          output_chars: 1317,
          estimated_output: 395,
          reported_output: 593,
          output_reported: true,
          output_ratio: 1.5013,
          output_inflation_pct: 50.1,
          ms: 2100,
        },
        {
          index: 3,
          range: "1000-10000",
          target_input: 2600,
          target_output: 1480,
          input_chars: 8760,
          estimated_input: 2628,
          reported_input: 3943,
          input_reported: true,
          input_ratio: 1.5004,
          input_inflation_pct: 50.0,
          delta_estimated_input: 2180,
          delta_reported_input: 3271,
          delta_input_inflation_pct: 50.0,
          output_chars: 4950,
          estimated_output: 1485,
          reported_output: 2227,
          output_reported: true,
          output_ratio: 1.4997,
          output_inflation_pct: 50.0,
          ms: 4800,
        },
      ],
    },
  });
  const html = render(withInflation);
  assert.match(html, /class="result-card inflation-card"/);
  assert.match(html, /Token 膨胀检测/);
  assert.match(html, /暂不计分/);
  assert.match(html, /明显膨胀/);
  assert.match(html, /10-100/);
  assert.match(html, /100-1000/);
  assert.match(html, /1000-10000/);
  assert.match(html, /\+50\.0%/);
  assert.match(html, /data-level="caution"/);
  assert.match(html, /data-tone="warn">Token 计量明显膨胀/);
  // Old reports without token_inflation never render an empty card.
  assert.ok(!render(verdict()).includes("inflation-card"));
});

test("positive strictness probes show 通过/未通过 and detail folds expose evidence", () => {
  const strictness = [
    { name: "bad_image", title: "图片结构校验", status: 200, pass: false, detail: "坏图返回 HTTP 200，未校验图片结构" },
    { name: "count_tokens", title: "count_tokens 端点", status: 200, pass: true, detail: "input_tokens=14" },
    { name: "error_language", title: "报错无中文改写", status: 400, pass: false, detail: "报错含中文，疑似网关改写：参数错误" },
  ];
  const deepChecks = [
    { name: "effort_scaling", title: "effort 实效校验", pass: true, detail: "low=84 high=244 tokens，effort 档位生效" },
    { name: "pdf_billing", title: "PDF 按页计费", pass: false, detail: "input_tokens=48 远低于单页基线，疑似 PDF 被抽成纯文本" },
  ];
  const html = render(verdict({
    thinking: { ...verdict().thinking, strictness },
    claude_deep: { note: "深度体检跑渠道指纹（hi 用量、行为注入、现签/复签、system 透传）加高级能力与 beta 项（结构化输出、effort 实效、上下文清理、PDF 按页计费、thinking 绑定、上下文压缩）。签名解码和协议严格性在常规检测里。", checks: deepChecks },
  }));
  assert.match(html, /<i>图片结构校验<\/i><b class="no">未拒绝 200<\/b>/);
  assert.match(html, /<i>count_tokens 端点<\/i><b class="ok">通过<\/b>/);
  assert.match(html, /<i>报错无中文改写<\/i><b class="no">未通过 400<\/b>/);
  assert.match(html, /查看逐项依据/);
  assert.match(html, /查看体检明细/);
  assert.match(html, /low=84 high=244 tokens/);
  assert.match(html, /data-level="caution"/);
});

test("token_inflation v2 renders normal, inflated, unattributed reasoning, and pool hop cleanly", () => {
  const baseV2 = (over = {}) => ({
    status: "normal",
    reason: "输入标定增量 +3.8%，输出回声守恒 +2.0%；多轮守恒校验在正常范围内（暂不计分）。",
    method: "multiturn_conservation_v2",
    tokenizer_family: "gpt",
    calibrated_rate: 0.178,
    fixed_overhead: 10,
    echo_visible_tokens: 315,
    echo_reported_output: 1349,
    echo_thinking_tokens: 1034,
    echo_effective_output: 315,
    echo_output_inflation_pct: 0.0,
    echo_status: "normal",
    payload_expected_input: 1510,
    payload_reported_delta: 1523,
    payload_input_inflation_pct: 0.9,
    payload_status: "normal",
    total_estimated_input: 1510,
    total_reported_input: 1523,
    input_inflation_pct: 0.9,
    delta_input_inflation_pct: 0.9,
    total_estimated_output: 315,
    total_reported_output: 315,
    output_inflation_pct: 0.0,
    rounds: [
      { index: 1, range: "anchor", role: "anchor", target_input: 1, target_output: 16, input_chars: 2, estimated_input: 1, reported_input: 11, input_reported: true, input_ratio: 11, input_inflation_pct: 1000, output_chars: 20, estimated_output: 7, reported_output: 44, output_reported: true, thinking_tokens: 31, thinking_tokens_reported: true, output_ratio: 1, output_inflation_pct: 0, ms: 900 },
      { index: 2, range: "generate", role: "generate", target_input: 40, target_output: 300, input_chars: 170, estimated_input: 40, reported_input: 57, input_reported: true, delta_reported_input: 46, input_ratio: 1.4, input_inflation_pct: 40, output_chars: 1419, estimated_output: 310, reported_output: 1349, output_reported: true, thinking_tokens: 1034, thinking_tokens_reported: true, output_ratio: 1.0, output_inflation_pct: 0.0, ms: 4200 },
      { index: 3, range: "echo", role: "echo", target_input: 360, target_output: 16, input_chars: 1591, estimated_output: 4, estimated_input: 360, reported_input: 378, input_reported: true, delta_reported_input: 321, input_ratio: 1.05, input_inflation_pct: 5, output_chars: 15, reported_output: 59, output_reported: true, thinking_tokens: 49, thinking_tokens_reported: true, output_ratio: 1, output_inflation_pct: 0, ms: 1100 },
      { index: 4, range: "payload", role: "payload", target_input: 1870, target_output: 16, input_chars: 10462, estimated_input: 1870, reported_input: 1901, input_reported: true, delta_estimated_input: 1510, delta_reported_input: 1523, delta_input_inflation_pct: 0.9, input_ratio: 1.01, input_inflation_pct: 1.0, output_chars: 2, estimated_output: 1, reported_output: 44, output_reported: true, thinking_tokens: 37, thinking_tokens_reported: true, output_ratio: 1, output_inflation_pct: 0, ms: 1400 },
    ],
    ...over,
  });

  const gptFp = { ...verdict().fingerprint, family: "gpt", family_name: "GPT", top_model: "gpt-6.2-sol" };

  // 1) Normal v2 with thinking subtracted
  const okHtml = render(verdict({ fingerprint: gptFp, token_inflation: baseV2() }), { model: "gpt-6.2-sol" });
  assert.match(okHtml, /多轮守恒校验（4 轮）/);
  assert.match(okHtml, /输入倍率（标定增量）/);
  assert.match(okHtml, /输出守恒（回声实测）/);
  assert.match(okHtml, /固定开销（Hi 锚点）/);
  assert.match(okHtml, /已扣思考 1,034/);
  assert.match(okHtml, /锚点\(Hi\)/);
  assert.match(okHtml, /纯回声\(OK\)/);
  assert.match(okHtml, /标定载荷/);
  assert.match(okHtml, /data-level="ok"/);

  // 2) Inflated v2 with Turn 5 confirm stays non-scoring
  const infHtml = render(
    verdict({
      fingerprint: gptFp,
      token_inflation: baseV2({
        status: "inflated",
        payload_input_inflation_pct: 48.5,
        input_inflation_pct: 48.5,
        delta_input_inflation_pct: 48.5,
        payload_status: "inflated",
        confirm_turn_used: true,
        rounds: [
          ...baseV2().rounds,
          { index: 5, range: "confirm", role: "confirm", target_input: 2800, target_output: 16, input_chars: 15500, estimated_input: 2800, reported_input: 4100, input_reported: true, delta_estimated_input: 900, delta_reported_input: 1336, delta_input_inflation_pct: 48.4, input_ratio: 1.46, input_inflation_pct: 46, output_chars: 2, estimated_output: 1, reported_output: 2, output_reported: true, output_ratio: 2, output_inflation_pct: 100, ms: 1200 },
        ],
      }),
    }),
    { model: "gpt-6.2-sol" },
  );
  assert.match(infHtml, /明显膨胀/);
  assert.match(infHtml, /多轮守恒校验（5 轮）/);
  assert.match(infHtml, /切号复核/);
  assert.match(infHtml, /\+48\.5%/);
  assert.match(infHtml, /data-level="caution"/);
  assert.match(infHtml, /建议慎买或重点复核疑点项/);

  // 3) Unattributed reasoning prevents false-positive red output %
  const unattrHtml = render(
    verdict({
      token_inflation: baseV2({
        echo_status: "unattributed_reasoning",
        echo_output_inflation_pct: null,
        output_inflation_pct: null,
        echo_thinking_tokens: 0,
        echo_reported_output: 1427,
        echo_visible_tokens: 316,
        rounds: baseV2().rounds.map((r) =>
          r.role === "generate" ? { ...r, thinking_tokens: 0, thinking_tokens_reported: false, has_reasoning_block: true, reasoning_unattributed: true } : r,
        ),
      }),
    }),
    { model: "gpt-6.2-sol" },
  );
  assert.match(unattrHtml, /含未拆分思考/);
  assert.match(unattrHtml, /上游报 1,427 \/ 回声正文约 316/);
  assert.match(unattrHtml, /未拆分/);
  assert.match(unattrHtml, /该接口未拆分隐藏思考 token/);

  // 4) Pool hop shows neutral account-hop pill and notice
  const hopHtml = render(
    verdict({
      token_inflation: baseV2({
        payload_status: "pool_hop",
        pool_hop_detected: true,
        payload_input_inflation_pct: null,
        input_inflation_pct: null,
        rounds: baseV2().rounds.map((r) => (r.role === "payload" ? { ...r, pool_hop: true } : r)),
      }),
    }),
    { model: "gpt-6.3-astra" },
  );
  assert.match(hopHtml, /号池切号/);
  assert.match(hopHtml, /检测到跨轮路由切号/);
});

test("GPT cache_threshold and visible_injection cards render progress bar and read-triggered points", () => {
  const gptHidden = verdict({
    injection: {
      inj: 254,
      slope: 0,
      r2: null,
      max_residual: null,
      reliable: true,
      score: 8,
      max_score: 10,
      mode: "cache_threshold",
      threshold: 770,
      nominal: 1024,
      note: "GPT 按缓存首写/首读阈值反推：首触 770 token，名义门槛 1024，隐藏 254。",
      points: [
        { n: 2200, input: 750, total: 750, write: 0, read: 0 },
        { n: 2300, input: 515, total: 770, write: 0, read: 255 },
      ],
      cache_header: "",
    },
  });
  const html = render(gptHidden, { model: "gpt-5.6-terra" });
  assert.match(html, /inject-threshold/);
  assert.match(html, /首触<\/span>|首触 <b>770<\/b>/);
  assert.match(html, /名义门槛 <b>1024<\/b>/);
  assert.match(html, /隐藏 <b>254<\/b>/);
  assert.match(html, /缓存触发/);
  assert.match(html, /title="cached_tokens=255"/);
  assert.match(html, /class="good">255<\/b>/);

  const gptVisible = verdict({
    injection: {
      inj: 4340,
      slope: 1.09,
      r2: null,
      max_residual: null,
      reliable: true,
      score: 4,
      max_score: 10,
      mode: "visible_injection",
      threshold: 4350,
      nominal: 1024,
      note: "GPT 探针最短请求（38 字符）总输入已达 4350 token，实测可见注入约 4340 token。",
      points: [
        { n: 38, input: 510, total: 4350, write: 0, read: 3840 },
        { n: 9280, input: 740, total: 5581, write: 0, read: 4841 },
      ],
      cache_header: "",
    },
  });
  const visHtml = render(gptVisible, { model: "gpt-6.3-astra" });
  assert.match(visHtml, /注入 token/);
  assert.match(visHtml, /最短探针 38 字符 → 总输入 4350 token/);
});

test("channel mode renders Channel Authenticity hero, Model Capability sub-card, and v2 20-bar Vision card", () => {
  const channelVerdict = verdict({
    total: {
      mode: "channel",
      score: 100,
      max: 100,
      reason: "渠道真实度总分 100，仅计指纹、注入、工具、联网、思维链、识图连通及原厂/深度协议校验，不因模型原生推理或密图精度扣分；推理与识图精读单独展示在模型能力实测。",
      parts: [
        part("fingerprint", 32, 32, { label: "模型指纹" }),
        part("injection", 22, 22, { label: "注入大小" }),
        part("tools", 16, 16, { label: "工具调用" }),
        part("vision", 12, 12, { label: "识图连通" }),
        part("thinking", 18, 18, { label: "思维链" }),
        part("iq", 0, 0, { label: "推理表现", applicable: false, known: false }),
      ],
    },
    fingerprint: { ...verdict().fingerprint, basis: "numeric", low_confidence: false },
    capability: {
      score: 53,
      max: 100,
      iq_score: 55,
      iq_complete: true,
      vision_score: 50,
      vision_read: 40,
      vision_read_max: 50,
      low_alert: false,
      note: "推理表现与 K 线精读反映模型原生能力，不计入渠道真实度总分；仅当缺少数字指纹核验且推理低于 40 分时触发异常预警。",
    },
    iq: {
      score: 55,
      max: 100,
      paper_max: 100,
      complete: true,
      note: "",
      per_question: [
        {
          id: "Q9",
          title: "夜间过桥",
          max: 12,
          earned: 0,
          half: false,
          tags: ["分批结伴", "版式:internal-only"],
          prompt: "p",
          expected: "10",
          answer: "15",
          thinking_text: "",
          signature: "",
          ms: 500,
          metrics: { Status: 200, Ms: 500, Err: "", Answer: "15", ThinkingText: "", Signature: "", InputTokens: 50, OutputTokens: 10, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
        },
      ],
    },
    vision: {
      score: 90,
      max: 100,
      recognized: true,
      recognized_score: 50,
      recognized_max: 50,
      answer_score: 40,
      answer_max: 50,
      correct: false,
      half: true,
      earned: 16,
      question_max: 20,
      chart_version: "v2-20bar-sum",
      note: "识图连通 50 分看图片是否被接受并读出整数；精读 50 分按 20 根 K 线收盘价之和判分（全对 50，误差 ≤2 记 40，≤5 记 25）。主分仅计识图连通性，精读归入能力实测。",
      question: {
        id: "vision",
        title: "K线读数",
        max: 20,
        earned: 16,
        half: true,
        tags: ["识图+算术", "随机出图", "版式:v2-20bar-sum", "种子:42", "读数误差"],
        prompt: "",
        expected: "2140",
        answer: "2142",
        thinking_text: "",
        signature: "",
        ms: 900,
        metrics: { Status: 200, Ms: 900, Err: "", Answer: "2142", ThinkingText: "", Signature: "", InputTokens: 300, OutputTokens: 20, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
      },
    },
  });

  const html = render(channelVerdict);
  assert.match(html, /class="sh-kicker" id="score-hero-title">渠道真实度/);
  assert.match(html, /data-level="ok"/);
  assert.match(html, /class="sh-capability" data-alert="none"/);
  assert.match(html, /模型能力实测/);
  assert.match(html, /不计入渠道总分/);
  assert.match(html, /class="sh-cap-score">[\s\S]*?>53<\/span>/);
  assert.match(html, /<i>推理表现<\/i><b>55<small> \/ 100<\/small><\/b>/);
  assert.match(html, /<i>识图精读<\/i><b>40<small> \/ 50<\/small><\/b>/);
  assert.match(html, /<span class="basis-chip">能力实测<\/span>/);
  assert.match(html, /<span>识图连通<\/span>/);
  assert.match(html, /<span>识图精读<\/span>/);
  assert.match(html, /<span>20 根 K 线收盘价之和<\/span>/);
  assert.match(html, />40 \/ 50<\/b>/);
  assert.match(html, />分批结伴<\/span>/);
  assert.match(html, />读数误差<\/span>/);
  assert.match(html, />种子:42<\/span>/);
  assert.ok(!html.includes("v2-20bar-sum"), "Internal chart version tag should not leak into UI");
  assert.ok(!html.includes("internal-only"), "Internal 版式:* tag should be filtered out");

  // Low-alert capability switches sub-card tint to warn and adds caution finding.
  const lowAlertHtml = render({
    ...channelVerdict,
    fingerprint: { ...verdict().fingerprint, basis: "behavioral" },
    iq: { ...channelVerdict.iq, score: 30 },
    capability: { ...channelVerdict.capability, score: 36, iq_score: 30, low_alert: true },
  });
  assert.match(lowAlertHtml, /class="sh-capability" data-alert="warn"/);
  assert.match(lowAlertHtml, /data-level="caution"/);
  assert.match(lowAlertHtml, /能力实测异常偏低：推理 30\/100/);

  // Legacy reports (no total.mode) keep 检测结论 and never render .sh-capability.
  const legacyHtml = render(verdict({
    vision: {
      score: 100,
      max: 100,
      recognized: true,
      recognized_score: 50,
      recognized_max: 50,
      answer_score: 50,
      answer_max: 50,
      correct: true,
      earned: 20,
      question_max: 20,
      question: {
        id: "vision",
        title: "K线读数",
        max: 20,
        earned: 20,
        half: false,
        tags: ["识图+算术"],
        prompt: "",
        expected: "180",
        answer: "180",
        thinking_text: "",
        signature: "",
        ms: 600,
        metrics: { Status: 200, Ms: 600, Err: "", Answer: "180", ThinkingText: "", Signature: "", InputTokens: 200, OutputTokens: 10, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
      },
    },
  }));
  assert.match(legacyHtml, /class="sh-kicker" id="score-hero-title">检测结论/);
  assert.ok(!legacyHtml.includes("sh-capability"));
  assert.match(legacyHtml, /<span>K线读数<\/span>/);
});

test("GPT official card, channel chips, buying decision strip, and quick cert actions render cleanly", () => {
  const gptVerdict = verdict({
    total: {
      mode: "channel",
      score: 98,
      max: 100,
      reason: "",
      parts: [part("fingerprint", 40, 40), part("gpt_official", 12, 12)],
    },
    fingerprint: { ...verdict().fingerprint, family: "gpt", family_name: "GPT", top_model: "gpt-5.4" },
    gpt_official: {
      model: "gpt-5.4",
      status: "official",
      service_tier: "priority",
      softland_detected: false,
      hard_passed: 3,
      hard_total: 3,
      summary: "核心协议校验 3/3 全部通过（service_tier=priority），符合 OpenAI Responses 官方协议特征。",
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true, detail: "SSE 协议完整（response.completed，id=resp_1，in=10，out=5）" },
        { name: "param_strictness", title: "参数边界校验", pass: true },
        { name: "reasoning_effort", title: "推理参数支持", pass: true },
        { name: "encrypted_reasoning", title: "加密推理块支持", pass: true, soft: true },
      ],
    },
  });
  const html = render(gptVerdict, {
    model: "gpt-5.4",
    reportId: "a1".repeat(16),
    createdAt: "2026-12-13T02:00:00Z",
    siteAlias: "Official-1P",
    onOpenCertModal: () => {},
  });
  assert.match(html, /class="sh-decision" data-decision="ok"/);
  assert.match(html, /买前建议/);
  assert.match(html, /可放心用于生产/);
  assert.match(html, /sh-channel-label">GPT 渠道</);
  assert.match(html, /<i>GPT 官方协议<\/i><b>原厂官方<\/b>/);
  assert.match(html, /<i>服务档位<\/i><b>priority<\/b>/);
  assert.match(html, /<h3>GPT 官方协议<\/h3>/);
  assert.match(html, /OpenAI 官方通道/);
  assert.match(html, /3 \/ 3/);
  assert.match(html, /class="sh-quick-actions"/);
  assert.match(html, /导出鉴定证书/);
  assert.match(html, /复制战报 MD/);
  assert.match(html, /class="results-disclosure-bar"/);
  assert.match(html, /<path class="sh-arc-ticks" d="M 37\.35 106\.65 A 49 49 0 1 1 106\.65 106\.65"/);
  assert.match(html, /class="sh-part" data-state="full" data-part="fingerprint" role="button" tabindex="0"/);
  assert.match(html, /<section id="card-fingerprint" class="result-card">/);
  assert.match(html, /<section id="card-gpt_official" class="result-card">/);

  const compactHtml = render(gptVerdict, {
    model: "gpt-5.4",
    reportId: "a1".repeat(16),
    createdAt: "2026-12-13T02:00:00Z",
    siteAlias: "Official-1P",
    onOpenCertModal: () => {},
    compactQuickActions: true,
  });
  assert.doesNotMatch(compactHtml, /class="sh-quick-actions"/);
  assert.doesNotMatch(compactHtml, /导出鉴定证书/);
  assert.doesNotMatch(compactHtml, /预览证书/);
  assert.doesNotMatch(compactHtml, /复制战报 MD/);
});

test("preflight-aborted report renders clear failure hero instead of stuck skeleton cards and collapses duplicate timeline errors", () => {
  const err404 =
    "整单失败：上游不支持此模型的 API 路径（HTTP 404）；已尝试 1 次\nHTTP 404 new_api_error Model deepseek-v4.1-flash-1214 is not configured";
  const probes = [
    { id: "fingerprint", name: "模型指纹归因", status: "error", ms: 0, error: err404 },
    { id: "injection", name: "注入大小", status: "error", ms: 0, error: err404 },
    { id: "tools", name: "工具调用检测", status: "error", ms: 0, error: err404 },
  ];
  // Historical preflight-aborted report (no abort_error field, total=null, all probes failed)
  const legacyHtml = render(
    {
      protocol: "auto",
      tools: null,
      web: null,
      injection: null,
      fingerprint: null,
      thinking: null,
      vision: null,
      cache: null,
      knowledge: null,
      iq: null,
      total: null,
    },
    { model: "deepseek-v4.1-flash-1214", status: "partial", loading: false, probes },
  );
  assert.match(legacyHtml, /id="card-aborted"/);
  assert.match(legacyHtml, /检测失败 · 上游拒绝请求/);
  assert.match(legacyHtml, /HTTP 404/);
  assert.match(legacyHtml, /从当前网关拉取/);
  assert.match(legacyHtml, /修改配置重新检测/);
  assert.doesNotMatch(legacyHtml, /result-skeleton/);
  assert.doesNotMatch(legacyHtml, /暂无结果/);

  // New preflight-aborted report with explicit abort_error
  const explicitHtml = render(
    { abort_error: "整单失败：上游拒绝鉴权，请检查密钥与模型权限（HTTP 401）；已尝试 1 次", total: null },
    { model: "gpt-6.3-astra", status: "partial", loading: false, probes: [] },
  );
  assert.match(explicitHtml, /id="card-aborted"/);
  assert.match(explicitHtml, /HTTP 401/);
  assert.match(explicitHtml, /上游拒绝鉴权或余额不足/);

  // ProbeTimeline collapses identical preflight-abort errors into a fold
  const ProbeTimeline = loadModule("../components/ProbeTimeline.tsx").default;
  const tlHtml = renderToStaticMarkup(
    React.createElement(ProbeTimeline, { status: "partial", probes }),
  );
  assert.match(tlHtml, /预检失败，已中止全部探针/);
  assert.match(tlHtml, /timeline-abort-fold/);
  assert.match(tlHtml, /查看被中止的 3 项探针明细/);
  assert.doesNotMatch(tlHtml, /报告已生成，部分请求失败/);

  // Sidebar never renders terminal null-score rows as pending
  const SidebarMod = loadModule("../components/Sidebar.tsx");
  assert.equal(SidebarMod.sidebarBadgeTone({ status: "running", total_score: null, iq_score: null }), " is-pending");
  assert.equal(SidebarMod.sidebarBadgeTone({ status: "partial", total_score: null, iq_score: null }), " is-bad");
  assert.equal(SidebarMod.isLiveHistoryStatus("running"), true);
  assert.equal(SidebarMod.isLiveHistoryStatus("partial"), false);
});

test("anti-cheat soft warnings stay amber/non-punitive when detected=false; identity split and stealth_session render cleanly", () => {
  // 1) Warnings-only report: MUST NOT show red fake seal, red score tone, or #card-anticheat
  const warnOnlyVerdict = verdict({
    anticheat: {
      detected: false,
      confirmed_count: 0,
      signals: [],
      warnings: [
        {
          code: "obs_selective_injection",
          section: "cross_probe",
          severity: "warning",
          title: "疑似选择性注入分流（单点观察）",
          detail: "single-point injection delta observed",
        },
        {
          code: "obs_mixed_envelope",
          section: "upstream",
          severity: "warning",
          title: "同单多上游错误信封混用",
          detail: "two distinct upstream error envelopes observed",
        },
      ],
    },
  });
  const warnHtml = render(warnOnlyVerdict, "claude-opus-5-5");
  assert.match(warnHtml, /data-level="ok"/);
  assert.match(warnHtml, /tone-ok/);
  assert.doesNotMatch(warnHtml, /data-level="fake"/);
  assert.doesNotMatch(warnHtml, /tone-bad/);
  assert.doesNotMatch(warnHtml, /检测到针对性作假/);
  assert.doesNotMatch(warnHtml, /id="card-anticheat"/);
  assert.doesNotMatch(warnHtml, /class="result-card anticheat-card"/);
  assert.match(warnHtml, /id="card-anticheat-warnings"/);
  assert.match(warnHtml, /data-warning-only="1"/);
  assert.match(warnHtml, /待观察 · 软警示/);
  assert.match(warnHtml, /2 项观察/);
  assert.match(warnHtml, /疑似选择性注入分流（单点观察）/);
  assert.match(warnHtml, /同单多上游错误信封混用/);
  // Historical reports without stealth_session never render an empty stealth card
  assert.doesNotMatch(warnHtml, /id="card-stealth_session"/);

  // Certificate export also keeps warnings-only report as pass (never fail)
  const { extractCertificateSections } = require("./app-require.cjs")("@/lib/certificate-export");
  const certSections = extractCertificateSections({
    reportId: "b2".repeat(16),
    model: "claude-opus-5-5",
    verdict: warnOnlyVerdict,
    fp: "match",
  });
  const acCert = certSections.find((s) => s.key === "anticheat");
  assert.ok(acCert);
  assert.equal(acCert.status, "pass");
  assert.match(acCert.headline, /0 实锤 · 2 项待观察/);

  // 2) Identity split + Stealth session split_confirmed + all 5 new confirmed signals
  const splitVerdict = verdict({
    anticheat: {
      detected: true,
      confirmed_count: 5,
      penalized_parts: ["thinking", "fingerprint"],
      summary:
        "检测到 5 项针对性作假证据（伪造篡改拒签垫片、同单物理身份模型分裂、同会话输入 Token 异常负增长、粘性会话中途切池断签、跨探针选择性注入分流），对应板块已按 0 分计入。",
      signals: [
        { code: "thinking_shim_forged_400", section: "thinking", severity: "confirmed", title: "伪造篡改拒签垫片", detail: "shim 400" },
        { code: "jev_identity_model_split", section: "identity_signals", severity: "confirmed", title: "同单物理身份模型分裂", detail: "split" },
        { code: "jev_sticky_token_drop", section: "stealth_session", severity: "confirmed", title: "同会话输入 Token 异常负增长", detail: "drop" },
        { code: "jev_sticky_sig_switch", section: "stealth_session", severity: "confirmed", title: "粘性会话中途切池断签", detail: "sig switch" },
        { code: "jev_selective_injection_split", section: "cross_probe", severity: "confirmed", title: "跨探针选择性注入分流", detail: "inj split" },
      ],
    },
    identity_signals: {
      family: "claude",
      status: "split",
      split_models: ["anthropic/claude-opus-5.5", "anthropic/claude-sonnet-4.6"],
      reason:
        "同次检测不同物理信号暴露多个冲突型号（anthropic/claude-opus-5.5 / anthropic/claude-sonnet-4.6），与单一声称型号 claude-opus-5-5 矛盾，疑似后端双模混路由或分流。",
      checks: [
        { name: "api_behavior", title: "参数校验行为指纹", pass: false, detail: "named opus-5.5" },
        { name: "output_cap", title: "输出上限探针", pass: false, detail: "named sonnet-4.6" },
      ],
    },
    stealth_session: {
      status: "split_confirmed",
      protocol: "messages",
      sticky_established: true,
      negative_token_jump: true,
      sticky_sig_flip: true,
      pool_named_model: "anthropic/claude-sonnet-4.6",
      reason: "同粘性会话同时触发输入 Token 负增长（T2=1620 → T3A=980）与中途切池断签，确认为同会话跨池分流。",
      turns: [
        { turn: 1, role: "t1_review", status: 200, ms: 840, est_in: 1200, billed_in: 1260, input_tokens: 40, cache_read: 0, cache_write: 1220, output_tokens: 180, has_sig: true, sig_len: 512, resp_model: "claude-opus-5-5" },
        { turn: 2, role: "t2_followup", status: 200, ms: 620, est_in: 1580, billed_in: 1620, input_tokens: 380, cache_read: 1220, cache_write: 20, output_tokens: 110, has_sig: true, sig_len: 520 },
        { turn: 3, role: "t3a_checkmate", status: 200, ms: 710, est_in: 1920, billed_in: 980, input_tokens: 980, cache_read: 0, cache_write: 0, output_tokens: 90, has_sig: false },
        { turn: 4, role: "t3b_cap_probe", status: 400, ms: 310, est_in: 2050, billed_in: 0, input_tokens: 0, cache_read: 0, cache_write: 0, output_tokens: 0, err: "max_tokens: 3000000 > 64000 for claude-sonnet-4.6" },
      ],
    },
  });
  const splitHtml = render(splitVerdict, "claude-opus-5-5");
  assert.match(splitHtml, /id="card-anticheat"/);
  assert.match(splitHtml, /data-ac-code="thinking_shim_forged_400"/);
  assert.match(splitHtml, /data-ac-code="jev_identity_model_split"/);
  assert.match(splitHtml, /data-ac-code="jev_sticky_token_drop"/);
  assert.match(splitHtml, /data-ac-code="jev_sticky_sig_switch"/);
  assert.match(splitHtml, /data-ac-code="jev_selective_injection_split"/);
  assert.match(splitHtml, /identity-split-card/);
  assert.match(splitHtml, /同单模型分裂/);
  assert.match(splitHtml, /anthropic\/claude-opus-5\.5 \/ anthropic\/claude-sonnet-4\.6/);
  assert.match(splitHtml, /id="card-stealth_session"/);
  assert.match(splitHtml, /data-stealth-status="split_confirmed"/);
  assert.match(splitHtml, /检出分流/);
  assert.match(splitHtml, /已建立/);
  assert.match(splitHtml, /检出负增长/);
  assert.match(splitHtml, /检出断签/);
  assert.match(splitHtml, /底层池暴露型号/);
  assert.match(splitHtml, /查看各轮会话明细（4 轮）/);
  assert.match(splitHtml, /首轮审查/);
  assert.match(splitHtml, /将杀探针/);
  assert.match(splitHtml, /上限探针/);
  assert.match(splitHtml, /1,260/);
  assert.match(splitHtml, /512 B/);
  assert.match(splitHtml, /HTTP 400/);

  // 3) Stealth session normal and skipped compact variants
  const normalStealthHtml = render(
    verdict({
      stealth_session: {
        status: "normal",
        protocol: "messages",
        sticky_established: true,
        negative_token_jump: false,
        sticky_sig_flip: false,
        reason: "三轮粘性代码审阅会话正常（T2 缓存命中 1200 tok，T2→T3A 计费 1500→1950），未发现切池或负增长。",
        turns: [],
      },
    }),
    "claude-opus-5-5",
  );
  assert.match(normalStealthHtml, /data-stealth-status="normal"/);
  assert.match(normalStealthHtml, /会话粘性正常/);
  assert.doesNotMatch(normalStealthHtml, /stealth-turns-fold/);

  const skippedStealthHtml = render(
    verdict({
      stealth_session: {
        status: "skipped",
        reason: "Stage 0 T1 遇到上游限流或临时错误（HTTP 429），跳过粘性判定（0 误杀）。",
      },
    }),
    "claude-opus-5-5",
  );
  assert.match(skippedStealthHtml, /data-stealth-status="skipped"/);
  assert.match(skippedStealthHtml, /已跳过/);
});
