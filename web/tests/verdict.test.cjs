const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const source = fs.readFileSync(path.join(__dirname, "../lib/report-view.ts"), "utf8");
const compiled = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText;
const scope = { exports: {}, URL };
vm.runInNewContext(compiled, scope);
// Results are built inside the vm realm; a JSON round trip makes them plain
// objects so deepStrictEqual does not trip over foreign prototypes.
const plain = (value) => (value === undefined ? undefined : JSON.parse(JSON.stringify(value)));
const reportVerdict = (...args) => plain(scope.exports.reportVerdict(...args));
const channelChips = (...args) => plain(scope.exports.channelChips(...args));

const part = (key, contribution, coefficient, extra = {}) => ({
  key, label: key, applicable: true, known: true, points: 0, max_points: 1,
  weight: coefficient, coefficient, contribution, ...extra,
});
const clean = (over = {}) => ({
  total: {
    score: 96, max: 100, reason: "",
    parts: [part("fingerprint", 21, 21), part("iq", 28, 28), part("vision", 17, 17), part("injection", 15, 15), part("tools", 11, 11), part("thinking", 8, 8)],
  },
  fingerprint: { family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-opus-5-5", top_prob: 1, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
  injection: { inj: 0, slope: 0, r2: null, max_residual: null, reliable: true, score: 10, max_score: 10, note: "", points: [], cache_header: "" },
  thinking: { pass: true, score: 12, max_score: 12, signature_present: true, original_replay: true, tamper_rejected: true, tamper_status: 400, think_len: 10, sig_len: 10, reason: "", thinking_text: "", signature: "", answer: "" },
  iq: { score: 100, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
  tools: { status: "pass", pass: true, reason: "", protocol: "anthropic" },
  ...over,
});
const texts = (r) => r.findings.map((f) => f.text);

test("a clean report is ok and green", () => {
  const r = reportVerdict(clean(), "match");
  assert.equal(r.level, "ok");
  assert.equal(r.tone, "ok");
  assert.deepEqual(r.findings, []);
  assert.equal(r.applicable, 6);
  assert.equal(r.scored, 6);
});

test("a report without a total has no verdict", () => {
  assert.equal(reportVerdict({ ...clean(), total: null }, "match"), null);
  assert.equal(reportVerdict({ ...clean(), total: undefined }, "match"), null);
});

test("a confirmed swap is fake whatever the score says", () => {
  const r = reportVerdict(clean({ fingerprint: { ...clean().fingerprint, top_model: "claude-haiku-4-5", top_prob: 0.9997 } }), "fake");
  assert.equal(r.level, "fake");
  assert.equal(r.tone, "bad");
  assert.deepEqual(r.findings[0], { tone: "bad", text: "指纹显示实际是 {model}（{p}%）", vars: { model: "claude-haiku-4-5", p: "100.0" }, targetCard: "fingerprint" });
});

test("a suspicious name mismatch is caution, never fake", () => {
  const r = reportVerdict(clean(), "suspicious");
  assert.equal(r.level, "caution");
  assert.equal(r.tone, "warn");
  assert.equal(r.findings[0].tone, "warn");
});

test("hidden injection warns above 1000 tokens and goes red above 6000", () => {
  const injection = (score, inj, extra = {}) => ({ ...clean().injection, score, inj, ...extra });
  assert.deepEqual(texts(reportVerdict(clean({ injection: injection(8, 144) }), "match")), []);
  const warn = reportVerdict(clean({ injection: injection(6, 1500) }), "match");
  assert.equal(warn.findings[0].tone, "warn");
  assert.equal(warn.findings[0].vars.n, 1500);
  assert.equal(reportVerdict(clean({ injection: injection(2, 7000) }), "match").findings[0].tone, "bad");
  // An unreliable fit has no score: no finding, no guess.
  assert.deepEqual(texts(reportVerdict(clean({ injection: injection(null, 0, { reliable: false }) }), "match")), []);
  assert.deepEqual(texts(reportVerdict(clean({ injection: injection(0, 0, { error: "boom" }) }), "match")), ["{n} 项请求失败，按 0 分计入"]);
});

test("only a 200 on the tampered signature counts as accepted", () => {
  const thinking = (extra) => ({ ...clean().thinking, ...extra });
  const accepted = reportVerdict(clean({ thinking: thinking({ tamper_rejected: false, tamper_status: 200 }) }), "match");
  assert.deepEqual(texts(accepted), ["篡改过的签名被接受，渠道没校验签名"]);
  // 429 / 503 / timeout on the probe says nothing about signature checking.
  for (const status of [429, 503, 408, 0]) {
    assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking({ tamper_rejected: false, tamper_status: status }) }), "match")), []);
  }
  // If the genuine signature could not even be replayed, tamper is not blamed.
  assert.deepEqual(
    texts(reportVerdict(clean({ thinking: thinking({ original_replay: false, tamper_rejected: false, tamper_status: 200 }) }), "match")),
    ["原始签名无法续轮"],
  );
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking({ signature_present: false }) }), "match")), ["没有拿到思维链签名"]);
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking({ signed_model_match: false }) }), "match")), ["签名里的模型名与声称不一致"]);
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking({ sig_class: "未识别格式（320 字节）" }) }), "match")), ["签名结构异常：{cls}"]);
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking({ sig_class: "标准信封（无时间戳，密文 692 字节）" }) }), "match")), []);
});

test("lenient protocol checks are a note, not a reason for caution", () => {
  const strict = (passes, total) => Array.from({ length: total }, (_, i) => ({ name: "c" + i, status: 200, pass: i < passes }));
  const thinking = (strictness) => ({ ...clean().thinking, strictness });
  const lenient = reportVerdict(clean({ thinking: thinking(strict(2, 10)) }), "match");
  assert.equal(lenient.level, "ok");
  assert.deepEqual(lenient.findings, [{ tone: "note", text: "协议校验 {a}/{b}：渠道对非法请求偏宽松", vars: { a: 2, b: 10 }, targetCard: "strictness" }]);
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking(strict(8, 10)) }), "match")), []);
  // Skipped checks are not failures.
  const skipped = strict(0, 4).map((c) => ({ ...c, skipped: true }));
  assert.deepEqual(texts(reportVerdict(clean({ thinking: thinking(skipped) }), "match")), []);
});

test("deep audit failures warn, skips stay silent, beta features are only notes", () => {
  const deep = (checks) => ({ checks, note: "" });
  const check = (name, pass, extra = {}) => ({ name, title: name + "-title", pass, ...extra });
  const warned = reportVerdict(clean({ claude_deep: deep([check("hi_usage", false, { detail: "input_tokens=12 高于参考 10，疑似注入" })]) }), "match");
  assert.equal(warned.level, "caution");
  assert.deepEqual(warned.findings[0].vars, { title: "hi_usage-title", detail: "input_tokens=12 高于参考 10，疑似注入" });
  assert.deepEqual(texts(reportVerdict(clean({ claude_deep: deep([check("hi_usage", false, { skipped: true })]) }), "match")), []);
  const soft = reportVerdict(clean({ claude_deep: deep([check("context_compact", false), check("thinking_binding", false)]) }), "match");
  assert.equal(soft.level, "ok");
  assert.deepEqual(soft.findings.map((f) => f.tone), ["note", "note"]);
  // Full detail is preserved here so ScoreHero translates full templates before clipping.
  const long = reportVerdict(clean({ claude_deep: deep([check("injection", false, { detail: "x".repeat(200) })]) }), "match");
  assert.equal(long.findings[0].vars.detail.length, 200);
  assert.equal(reportVerdict(clean({ force_cache: { steps: [], forced: true, conclusion: "", note: "" } }), "match").level, "caution");
  assert.equal(reportVerdict(clean({ force_cache: { steps: [], forced: false, conclusion: "", note: "" } }), "match").level, "ok");
});

test("weak reasoning, tools and cache findings", () => {
  assert.deepEqual(texts(reportVerdict(clean({ iq: { ...clean().iq, score: 60 } }), "match")), ["推理表现偏低：{n}/100"]);
  assert.deepEqual(texts(reportVerdict(clean({ iq: { ...clean().iq, score: 61 } }), "match")), []);
  assert.deepEqual(texts(reportVerdict(clean({ tools: { ...clean().tools, pass: false } }), "match")), ["工具调用没通过"]);
  assert.deepEqual(texts(reportVerdict(clean({ tools: { ...clean().tools, pass: null } }), "match")), []);
  assert.deepEqual(texts(reportVerdict(clean({ cache: { status: "mismatch", pass: false, reason: "", first: null, second: null, expected_read: 0, actual_read: 0, delta: 0, protocol: "" } }), "match")), ["缓存读写没有衔接"]);
});

test("findings are ordered worst first", () => {
  const r = reportVerdict(
    clean({
      thinking: { ...clean().thinking, signature_present: false, strictness: [{ name: "a", status: 200, pass: false }] },
      injection: { ...clean().injection, score: 2, inj: 9000 },
    }),
    "match",
  );
  assert.deepEqual(r.findings.map((f) => f.tone), ["bad", "warn", "note"]);
});

test("many failed probes make the score untrustworthy instead of damning", () => {
  const err = { error: "HTTP 503" };
  const r = reportVerdict(
    clean({
      fingerprint: { ...clean().fingerprint, ...err },
      iq: { ...clean().iq, score: 0, per_question: [{ id: "Q1", error: "x" }, { id: "Q2", error: "x" }, { id: "Q3", skipped: true }] },
    }),
    "match",
  );
  assert.equal(r.level, "unknown");
  assert.equal(r.tone, "muted");
  // Answers that never came back are not "weak reasoning".
  assert.ok(!texts(r).includes("推理表现偏低：{n}/100"));
  assert.equal(r.failed, 2);
  assert.equal(r.scored, 4);
  assert.ok(texts(r).includes("{n} 项请求失败，按 0 分计入"));
  // One failed small section is not enough to give up on the report.
  const small = reportVerdict(clean({ tools: { ...clean().tools, error: "x" } }), "match");
  assert.equal(small.level, "ok");
  assert.equal(small.failed, 1);
  // A confirmed swap is still reported as fake even if other probes failed.
  assert.equal(reportVerdict(clean({ iq: { ...clean().iq, per_question: [{ id: "Q1", error: "x" }] } }), "fake").level, "fake");
});

test("an untrustworthy score is grey even when it is low", () => {
  const broke = clean({
    total: { ...clean().total, score: 31 },
    tools: { ...clean().tools, error: "x" },
    fingerprint: { ...clean().fingerprint, error: "x" },
    iq: { ...clean().iq, score: 0, per_question: [{ id: "Q1", error: "x" }] },
  });
  const r = reportVerdict(broke, "match");
  assert.equal(r.level, "unknown");
  assert.equal(r.tone, "muted");
});

test("a low score is red even when nothing specific is wrong", () => {
  const r = reportVerdict(clean({ total: { ...clean().total, score: 59 } }), "match");
  assert.equal(r.tone, "bad");
  assert.equal(r.level, "ok");
  assert.equal(reportVerdict(clean({ total: { ...clean().total, score: 84 } }), "match").tone, "ink");
  assert.equal(reportVerdict(clean({ total: { ...clean().total, score: 85 } }), "match").tone, "ok");
});

test("old or odd reports do not crash the verdict", () => {
  const bare = { total: { score: 73, max: 100 }, injection: null, hidden: null, fingerprint: null, thinking: null, iq: null };
  const r = reportVerdict(bare, "match");
  assert.equal(r.level, "ok");
  assert.equal(r.applicable, 0);
  assert.deepEqual(r.findings, []);
  assert.doesNotThrow(() => reportVerdict({ ...bare, total: { score: NaN, max: 100, parts: [] }, iq: { score: null, per_question: null } }, "suspicious"));
});

const deep = (...checks) => ({ claude_deep: { checks, note: "" } });
const ck = (name, pass, extra = {}) => ({ name, title: name, pass, ...extra });
const chip = (list, key) => list.find((item) => item.key === key);

test("no Claude deep data means no channel chips", () => {
  assert.deepEqual(channelChips({}), []);
  assert.deepEqual(channelChips({ thinking: { think_len: 0 } }), []);
});

test("fresh signature chip follows the two-signature check", () => {
  assert.deepEqual(chip(channelChips(deep(ck("signature_fresh", true))), "fresh"), { key: "fresh", label: "现签", value: "是", state: "ok" });
  assert.equal(chip(channelChips(deep(ck("signature_fresh", false))), "fresh").value, "复签");
  assert.equal(chip(channelChips(deep(ck("signature_fresh", false, { skipped: true }))), "fresh").state, "unsure");
});

test("zero injection needs both the usage reference and the behaviour probe", () => {
  const zero = (...checks) => chip(channelChips(deep(...checks)), "zero");
  assert.equal(zero(ck("hi_usage", true), ck("injection", true)).value, "是");
  assert.equal(zero(ck("hi_usage", false), ck("injection", true)).value, "否");
  assert.equal(zero(ck("hi_usage", true), ck("injection", false)).value, "否");
  // Below the reference is not proof of zero injection.
  assert.equal(zero(ck("hi_usage", false, { skipped: true }), ck("injection", true)).value, "不定");
  assert.equal(zero(ck("injection", true)).value, "不定");
  assert.equal(zero(ck("hi_usage", true), ck("injection", false, { skipped: true })).value, "不定");
});

test("ccmax, Agent SDK and claude.ai come from the detected prompt", () => {
  const kind = (detail, extra = {}) => chip(channelChips(deep(ck("injection", extra.pass ?? false, { detail, ...extra }))), "ccmax");
  assert.equal(kind("检出 Claude Code（ccmax）；NOTE=…").value, "是");
  assert.equal(kind("检出 Agent SDK；NOTE=…").value, "Agent SDK");
  assert.equal(kind("检出 claude.ai 系统提示；NOTE=…").value, "claude.ai");
  assert.deepEqual(kind("未检出固定系统提示；NOTE=NONE", { pass: true }), { key: "ccmax", label: "ccmax", value: "否", state: "info" });
  assert.equal(kind("四问都被上游拒绝", { skipped: true }).state, "unsure");
});

test("AWS-B uses the bad-signature response, and a 200 means no", () => {
  assert.equal(chip(channelChips({ thinking: { aws_b: true } }), "awsb").value, "是");
  assert.equal(chip(channelChips({ thinking: { aws_b: false } }), "awsb").value, "否");
  assert.equal(chip(channelChips({ thinking: { tamper_status: 200 } }), "awsb").value, "否");
  assert.equal(chip(channelChips({ thinking: { tamper_status: 503 } }), "awsb"), undefined);
});

test("system passthrough and forced cache chips", () => {
  assert.equal(chip(channelChips(deep(ck("system_passthrough", true))), "system").state, "ok");
  assert.equal(chip(channelChips(deep(ck("system_passthrough", false))), "system").state, "no");
  assert.equal(chip(channelChips(deep(ck("system_passthrough", false, { skipped: true }))), "system").value, "不定");
  const force = (forced) => chip(channelChips({ force_cache: { steps: [], forced, conclusion: "", note: "" } }), "force");
  assert.deepEqual(force(true), { key: "force", label: "强制缓存", value: "强制", state: "no" });
  assert.equal(force(false).value, "透传");
  assert.equal(force(undefined).value, "不定");
});

test("chips follow the order of the channel spec", () => {
  const all = channelChips({
    ...deep(ck("signature_fresh", true), ck("hi_usage", true), ck("injection", true, { detail: "ok" }), ck("system_passthrough", true)),
    thinking: { aws_b: true },
    force_cache: { steps: [], forced: false, conclusion: "", note: "" },
  });
  assert.deepEqual(all.map((c) => c.key), ["fresh", "zero", "ccmax", "awsb", "system", "force"]);
});

test("confirmed anti-cheat elevates verdict to fake and preserves penalized fingerprint score", () => {
  const anticheat = {
    detected: true,
    confirmed_count: 2,
    penalized_parts: ["fingerprint", "thinking"],
    signals: [
      { code: "fp_impossible_speed", section: "fingerprint", severity: "confirmed", title: "数字指纹返回耗时异常（查表/回放）", detail: "numeric-1(304个数/46ms)" },
      { code: "thinking_forged_sig", section: "thinking", severity: "confirmed", title: "伪造思维链签名", detail: "仿 protobuf 假信封" },
    ],
  };
  const r = reportVerdict(clean({ anticheat }), "match");
  assert.equal(r.level, "fake");
  assert.equal(r.tone, "bad");
  assert.equal(r.findings[0].tone, "bad");
  assert.equal(r.findings[0].vars.title, "数字指纹返回耗时异常（查表/回放）");

  const penalized = plain(scope.exports.presentedTotal(
    55,
    [part("fingerprint", 0, 36), part("iq", 24, 24)],
    "match",
    anticheat,
  ));
  assert.equal(penalized.score, 55);
  assert.equal(penalized.parts[0].contribution, 0);
});

test("corrupt image and random signature HTTP 200 strictness failures warn, while new beta deep checks stay soft notes", () => {
  const badImg = reportVerdict(
    clean({
      thinking: {
        ...clean().thinking,
        strictness: [
          { name: "bad_image", status: 200, pass: false },
          { name: "missing_max_tokens", status: 400, pass: true },
          { name: "count_tokens", status: 200, pass: true },
        ],
      },
    }),
    "match",
  );
  assert.equal(badImg.level, "caution");
  assert.ok(texts(badImg).includes("坏图校验被放行（HTTP 200），渠道未校验图片结构"));

  const randSig = reportVerdict(
    clean({
      thinking: {
        ...clean().thinking,
        strictness: [{ name: "random_thinking_sig", status: 200, pass: false }],
      },
    }),
    "match",
  );
  assert.equal(randSig.level, "caution");
  assert.ok(texts(randSig).includes("随机乱码签名被接受（HTTP 200），渠道未校验 thinking 签名"));

  const softDeep = reportVerdict(
    clean({
      claude_deep: {
        note: "",
        checks: [
          { name: "context_management", title: "上下文清理", pass: false, detail: "HTTP 200 但 applied_edits=0（输入 5711 tokens），疑似静默失效" },
          { name: "structured_output", title: "结构化输出", pass: false, detail: "HTTP 400" },
          { name: "effort_scaling", title: "effort 实效校验", pass: false, detail: "low=90 high=90 tokens，高档未显著增加思考/输出" },
          { name: "pdf_billing", title: "PDF 按页计费", pass: false, detail: "input_tokens=48 远低于单页基线，疑似 PDF 被抽成纯文本" },
        ],
      },
    }),
    "match",
  );
  assert.equal(softDeep.level, "ok");
  assert.deepEqual(softDeep.findings.map((f) => f.tone), ["note", "note", "note", "note"]);
});

test("massive billed Claude injection overrides stale 0-injection reports and marks zero-injection chip as no", () => {
  const effectiveInjection = (...args) => plain(scope.exports.effectiveInjection(...args));
  const legacyInjected = {
    mode: "cache_threshold",
    nominal: 512,
    threshold: 26099,
    inj: 0,
    score: 10,
    max_score: 10,
    reliable: true,
    note: "Claude 按缓存首写阈值反推：首写 26099 token，名义门槛 512，隐藏 0。",
    points: [
      { n: 60, input: 2, write: 26099, total: 59052 },
      { n: 104, input: 2, write: 25967, total: 58477 },
      { n: 170, input: 2, write: 58318, total: 58320 },
      { n: 4438, input: 2, write: 60444, total: 60446 },
    ],
  };

  const eff = effectiveInjection(legacyInjected);
  assert.equal(eff.visible, true);
  assert.equal(eff.overridden, true);
  assert.equal(eff.score, 0);
  assert.ok(eff.inj >= 58000 && eff.inj <= 60000, `unexpected eff.inj=${eff.inj}`);

  const totalAdjusted = plain(scope.exports.presentedTotal(
    96,
    [part("fingerprint", 21, 21), part("injection", 15, 15)],
    "match",
    undefined,
    eff,
  ));
  assert.equal(totalAdjusted.score, 81);
  assert.equal(totalAdjusted.parts.find((p) => p.key === "injection").contribution, 0);

  const v = clean({
    injection: legacyInjected,
    claude_deep: {
      note: "",
      checks: [
        { name: "hi_usage", title: "hi 用量指纹", pass: false, skipped: true, detail: "没有该型号的官方参考值（in=1）" },
        { name: "injection", title: "行为注入", pass: true, detail: "未检出固定系统提示" },
      ],
    },
  });
  const verdict = reportVerdict(v, "match");
  assert.equal(verdict.level, "caution");
  assert.equal(verdict.findings[0].tone, "bad");
  assert.equal(verdict.findings[0].text, "检测到注入前缀约 {n} token");
  assert.ok(verdict.findings[0].vars.n >= 58000);

  const zeroChip = chip(channelChips(v), "zero");
  assert.equal(zeroChip.value, "否");
  assert.equal(zeroChip.state, "no");

  // Clean 1.2/1h route with 144 hidden tokens (below 1000) still marks zero-injection chip as no.
  const hidden144 = chip(
    channelChips({
      ...deep(ck("hi_usage", true), ck("injection", true)),
      injection: { mode: "cache_threshold", nominal: 512, threshold: 368, inj: 144, score: 8, max_score: 10, reliable: true, note: "", points: [] },
    }),
    "zero",
  );
  assert.equal(hidden144.value, "否");
  assert.equal(hidden144.state, "no");
});

test("effectiveInjection clamps non-positive linear-fit intercept to 0 without falling back to 0.27 slope", () => {
  const effectiveInjection = (...args) => plain(scope.exports.effectiveInjection(...args));
  const cleanTechDoc = {
    mode: "cache_threshold",
    nominal: 1024,
    threshold: 1024,
    inj: 0,
    score: 10,
    max_score: 10,
    reliable: true,
    note: "Claude 按缓存首写阈值反推：首写 1024 token，名义门槛 1024，隐藏 0。",
    points: [
      { n: 2226, input: 836, total: 836 },
      { n: 2731, input: 9, write: 1024, total: 1033 },
      { n: 4431, input: 9, write: 1660, total: 1669 },
    ],
  };

  // Real slope 0.3778, intercept -5 -> clean zero injection; must NOT fall back to 0.27 (~215).
  const effNeg = effectiveInjection(cleanTechDoc);
  assert.equal(effNeg.visible, false);
  assert.equal(effNeg.overridden, false);
  assert.equal(effNeg.inj, 0);
  assert.equal(effNeg.score, 10);

  const totalClean = plain(scope.exports.presentedTotal(
    100,
    [part("fingerprint", 21, 21), part("injection", 15, 15)],
    "match",
    undefined,
    effNeg,
  ));
  assert.equal(totalClean.score, 100);

  const zeroChipClean = chip(
    channelChips({
      ...deep(ck("hi_usage", true), ck("injection", true)),
      injection: cleanTechDoc,
    }),
    "zero",
  );
  assert.equal(zeroChipClean.value, "是");
  assert.equal(zeroChipClean.state, "ok");

  // Exact zero intercept also stays clean.
  const effZero = effectiveInjection({
    ...cleanTechDoc,
    points: [
      { n: 2000, input: 760, total: 760 },
      { n: 4000, input: 9, write: 1511, total: 1520 },
    ],
  });
  assert.equal(effZero.visible, false);
  assert.equal(effZero.overridden, false);
  assert.equal(effZero.inj, 0);
  assert.equal(effZero.score, 10);

  // Genuine visible injection on stale cache_threshold still overrides cleanly.
  const effReal = effectiveInjection({
    ...cleanTechDoc,
    points: [
      { n: 2226, input: 1236, total: 1236 },
      { n: 4431, input: 9, write: 2060, total: 2069 },
    ],
  });
  assert.equal(effReal.visible, true);
  assert.equal(effReal.overridden, true);
  assert.equal(effReal.score, 8);
  assert.ok(effReal.inj >= 390 && effReal.inj <= 400, `unexpected effReal.inj=${effReal.inj}`);
});

test("legacy DeepSeek prompt_cache_miss reports recover two-point fit instead of unreliable sample", () => {
  const effectiveInjection = (...args) => plain(scope.exports.effectiveInjection(...args));
  const eff = effectiveInjection({
    inj: 0,
    slope: 0,
    reliable: false,
    score: null,
    max_score: 10,
    note: "两次独立采样估计固定开销。 输入全部计为缓存，无法拟合。",
    points: [
      { n: 1, input: 0, write: 31, total: 31 },
      { n: 1599, input: 0, write: 830, total: 830 },
    ],
  });
  assert.equal(eff.reliable, true);
  assert.equal(eff.overridden, true);
  assert.equal(eff.visible, false);
  assert.equal(eff.inj, 31);
  assert.equal(eff.score, 10);
  assert.ok(Math.abs(eff.slope - 0.5) < 0.005);

  // Pure cache-read (write=0, input=0) must remain unreliable.
  const pureRead = effectiveInjection({
    inj: 0,
    slope: 0,
    reliable: false,
    score: null,
    max_score: 10,
    note: "两次独立采样估计固定开销。 输入全部计为缓存，无法拟合。",
    points: [
      { n: 1, input: 0, write: 0, total: 31 },
      { n: 1599, input: 0, write: 0, total: 830 },
    ],
  });
  assert.equal(pureRead.reliable, false);
  assert.equal(pureRead.score, null);
});

test("DeepSeek official channel chips and verdict findings flag unofficial softland channels", () => {
  const dsChips = (...args) => plain(scope.exports.deepseekChannelChips(...args));
  const unofficial = {
    status: "unofficial",
    official: false,
    passed: 0,
    total: 7,
    hard_passed: 0,
    hard_total: 5,
    softland_detected: true,
    system_fingerprint: "b4c47456e81da881a4ebf6d959d5e748",
    tool_call_id: "call_7b243a4b24a74456aebedf44",
    reason: "检测到非法参数 HTTP 200 软着陆伪装",
    checks: [
      { name: "logprobs", title: "Logprobs 透传", pass: false },
      { name: "usage_cache_fields", title: "原生缓存计费字段", pass: false },
      { name: "tool_call_id", title: "工具调用 ID 规范", pass: false },
      { name: "param_strictness", title: "非法参数校验", pass: false },
      { name: "sse_wire", title: "SSE 原生流式帧", pass: false },
      { name: "native_search", title: "原生搜索端点", pass: false, soft: true },
    ],
  };
  const v = clean({ deepseek_official: unofficial });
  const r = reportVerdict(v, "match");
  assert.equal(r.level, "caution");
  assert.equal(r.findings[0].tone, "bad");
  assert.equal(r.findings[0].text, "检测到非法参数 HTTP 200 软着陆伪装，确认为非官方 DeepSeek 渠道");

  const chips = dsChips(v);
  assert.equal(chip(chips, "origin").value, "非官方");
  assert.equal(chip(chips, "origin").state, "no");
  assert.equal(chip(chips, "strict").value, "200 软着陆");
  assert.equal(chip(chips, "tool_id").value, "异构");

  const officialChips = dsChips({
    deepseek_official: {
      status: "official",
      official: true,
      passed: 7,
      total: 7,
      hard_passed: 6,
      hard_total: 6,
      reason: "核心原厂校验 6/6 全通过",
      checks: [
        { name: "logprobs", title: "Logprobs 透传", pass: true },
        { name: "usage_cache_fields", title: "原生缓存计费字段", pass: true },
        { name: "tool_call_id", title: "工具调用 ID 规范", pass: true },
        { name: "param_strictness", title: "非法参数校验", pass: true },
        { name: "sse_wire", title: "SSE 原生流式帧", pass: true },
        { name: "native_search", title: "原生搜索端点", pass: true, soft: true },
      ],
    },
  });
  assert.equal(chip(officialChips, "origin").value, "原厂官方");
  assert.equal(chip(officialChips, "origin").state, "ok");
  assert.equal(chip(officialChips, "strict").value, "严格");
  assert.equal(chip(officialChips, "tool_id").value, "call_00");
});

test("stale ch.f21 timestamp overrides legacy two-signature pass in chips, deep checks, and verdict", () => {
  const effectiveClaudeDeepChecks = (...args) => plain(scope.exports.effectiveClaudeDeepChecks(...args));
  const formatSigAgeParts = (...args) => plain(scope.exports.formatSigAgeParts(...args));
  const v = clean({
    thinking: {
      pass: false,
      signature_present: true,
      sig_class: "历史/缓存签(偏 7387110s)",
      sig_timestamp: 1788931889,
      sig_age_seconds: 7387110,
      sig_fresh: false,
      original_replay: true,
      tamper_rejected: true,
      tamper_status: 400,
    },
    claude_deep: {
      checks: [
        ck("signature_fresh", true, { detail: "两次签名不同（880 / 736 字节）" }),
        ck("hi_usage", true),
      ],
      note: "",
    },
  });

  // Top Claude channel chip must mark 现签 as 复签 (red), not 是 (green).
  assert.deepEqual(chip(channelChips(v), "fresh"), {
    key: "fresh",
    label: "现签",
    value: "复签",
    state: "no",
  });

  // Deep check item is reconciled to failed with decoded ch.f21 timestamp detail.
  const reconciled = effectiveClaudeDeepChecks(v);
  const sf = reconciled.find((c) => c.name === "signature_fresh");
  assert.equal(sf.pass, false);
  assert.equal(sf.skipped, false);
  assert.match(sf.detail, /ch\.f21=1788931889/);
  assert.match(sf.detail, /2026-09-09 13:31 UTC\+8/);
  assert.ok(sf.detail.length <= 60, `detail should fit 60-char verdict clip: ${sf.detail}`);

  // Regular report without claude_deep still gets 现签 chip from decoded ch.f21.
  assert.deepEqual(
    chip(channelChips({ thinking: { sig_timestamp: 1796047805, sig_age_seconds: 3, sig_fresh: true, sig_class: "真签(现生成)" } }), "fresh"),
    { key: "fresh", label: "现签", value: "是", state: "ok" },
  );
  assert.deepEqual(formatSigAgeParts(7387110), { key: "约 {n} 天前", vars: { n: 85 } });
  assert.deepEqual(formatSigAgeParts(3540), { key: "约 {n} 分钟前", vars: { n: 59 } });
});

test("kimi_kvv chips and reportVerdict findings", () => {
  const kimiChips = (...args) => plain(scope.exports.kimiChannelChips(...args));
  const modelFamily = (...args) => scope.exports.modelFamily(...args);

  assert.equal(modelFamily("kimi-k3.1-pro"), "kimi");
  assert.equal(modelFamily("Pro/moonshotai/Kimi-K2.5"), "kimi");
  assert.equal(modelFamily("moonshot-v1-128k"), "kimi");

  const failedKVV = {
    status: "failed",
    verified: false,
    model_generation: "k3",
    vendor_mode: "opensource_3p",
    passed: 4,
    total: 10,
    hard_passed: 4,
    hard_total: 9,
    softland_detected: true,
    prompt_tokens_observed: 312,
    prompt_tokens_expected: 91,
    reason: "检测到非法参数 HTTP 200 软着陆放行，核心 KVV 校验仅通过 4/9，未通过 Kimi 供应商合规校验。",
    checks: [
      { name: "param_bounds", title: "参数边界校验", pass: false },
      { name: "tool_name_128", title: "128 字符工具名", pass: false },
      { name: "tool_schema_pattern", title: "Schema 正则保真", pass: false },
      { name: "prompt_tokens", title: "Prompt Token 基准", pass: false },
      { name: "response_format", title: "结构化输出合约", pass: true },
    ],
  };
  const v = clean({ kimi_kvv: failedKVV });
  const r = reportVerdict(v, "match");
  assert.equal(r.level, "caution");
  assert.equal(r.findings[0].tone, "bad");
  assert.equal(r.findings[0].text, "检测到非法参数 HTTP 200 软着陆放行，未通过 Kimi KVV 校验");

  const badChips = kimiChips(v);
  assert.equal(chip(badChips, "kvv").value, "未通过");
  assert.equal(chip(badChips, "kvv").state, "no");
  assert.equal(chip(badChips, "mode").value, "开源 3P");
  assert.equal(chip(badChips, "bounds").value, "200 软着陆");
  assert.equal(chip(badChips, "pattern").value, "截断");
  assert.equal(chip(badChips, "tokens").value, "偏离");

  const okChips = kimiChips({
    kimi_kvv: {
      status: "verified",
      verified: true,
      model_generation: "k3",
      vendor_mode: "official_1p",
      passed: 10,
      total: 10,
      hard_passed: 9,
      hard_total: 9,
      prompt_tokens_observed: 91,
      prompt_tokens_expected: 91,
      reason: "核心 KVV 校验 9/9 全通过（1P 官方严格口径），符合 Moonshot Kimi Vendor Verifier API 合约标准。",
      checks: [
        { name: "param_bounds", title: "参数边界校验", pass: true },
        { name: "tool_name_128", title: "128 字符工具名", pass: true },
        { name: "tool_schema_pattern", title: "Schema 正则保真", pass: true },
        { name: "prompt_tokens", title: "Prompt Token 基准", pass: true },
        { name: "response_format", title: "结构化输出合约", pass: true },
      ],
    },
  });
  assert.equal(chip(okChips, "kvv").value, "通过");
  assert.equal(chip(okChips, "kvv").state, "ok");
  assert.equal(chip(okChips, "mode").value, "1P 官方");
  assert.equal(chip(okChips, "pattern").value, "完整");
  assert.equal(chip(okChips, "tokens").value, "命中");
  assert.equal(chip(okChips, "schema").value, "合规");
});

test("presentedTotal keeps anti-cheat-zeroed injection at 0 even when effInj.overridden is true", () => {
  const presentedTotal = (...args) => plain(scope.exports.presentedTotal(...args));
  const parts = [
    { key: "fingerprint", contribution: 0, coefficient: 30, applicable: true },
    { key: "injection", contribution: 0, coefficient: 15, applicable: true },
    { key: "iq", contribution: 25, coefficient: 25, applicable: true },
  ];
  const ac = {
    detected: true,
    confirmed_count: 2,
    penalized_parts: ["fingerprint", "injection", "deep", "thinking"],
    signals: [{ code: "fp_cyclic_wrap", section: "fingerprint", severity: "confirmed", title: "x", detail: "y" }],
  };
  const effInj = { inj: 10, score: 10, reliable: true, visible: true, overridden: true };
  const res = presentedTotal(25, parts, "match", ac, effInj);
  assert.equal(res.score, 25);
  assert.equal(res.parts.find((p) => p.key === "injection").contribution, 0);
});

test("client_mimic adds neutral note without downgrading verdict level or score", () => {
  const cc = reportVerdict(clean({ client_mimic: "claude_code" }), "match");
  assert.equal(cc.level, "ok");
  assert.equal(cc.tone, "ok");
  assert.equal(cc.findings.length, 1);
  assert.equal(cc.findings[0].tone, "note");
  assert.equal(cc.findings[0].text, "上游限制官方 Claude Code，已自动启用兼容模拟完成检测");
  assert.ok(cc.findings[0].text.length <= 60);

  const ccChips = channelChips({ client_mimic: "claude_code" });
  assert.equal(chip(ccChips, "mimic").label, "兼容模拟");
  assert.equal(chip(ccChips, "mimic").value, "Claude Code");
  assert.equal(chip(ccChips, "mimic").state, "info");

  const codex = reportVerdict(clean({ client_mimic: "codex_cli" }), "match");
  assert.equal(codex.level, "ok");
  assert.equal(codex.findings[0].tone, "note");
  assert.equal(codex.findings[0].text, "上游限制官方 Codex 客户端，已自动启用请求头模拟完成检测");
  assert.ok(codex.findings[0].text.length <= 60);
});

test("channel mode decouples IQ warning from main score unless unverified and below 40", () => {
  const channelBase = (over = {}) =>
    clean({
      total: {
        mode: "channel",
        score: 100,
        max: 100,
        reason: "",
        parts: [
          part("fingerprint", 32, 32),
          part("injection", 22, 22),
          part("tools", 16, 16),
          part("vision", 12, 12),
          part("thinking", 18, 18),
        ],
      },
      fingerprint: { ...clean().fingerprint, basis: "numeric", low_confidence: false },
      ...over,
    });

  // Authentic older/smaller model with iq=55 stays ok in channel mode with honest behavioral note.
  const ok55 = reportVerdict(
    channelBase({
      fingerprint: { ...clean().fingerprint, basis: "behavioral" },
      iq: { ...clean().iq, score: 55 },
      capability: { score: 53, max: 100, iq_score: 55, vision_score: 50, vision_read: 0, vision_read_max: 50, low_alert: false },
    }),
    "match",
  );
  assert.equal(ok55.level, "ok");
  assert.equal(ok55.tone, "ok");
  assert.deepEqual(ok55.findings, [
    { tone: "note", text: "当前模型未覆盖数字指纹，仅作行为参考", targetCard: "fingerprint" },
  ]);

  // iq=30 WITHOUT confirmed numeric match warns on capability anomaly (plus behavioral note).
  const warn30 = reportVerdict(
    channelBase({
      fingerprint: { ...clean().fingerprint, basis: "behavioral" },
      iq: { ...clean().iq, score: 30 },
    }),
    "match",
  );
  assert.equal(warn30.level, "caution");
  assert.deepEqual(warn30.findings, [
    { tone: "warn", text: "能力实测异常偏低：推理 {n}/100", vars: { n: 30 }, targetCard: "iq" },
    { tone: "note", text: "当前模型未覆盖数字指纹，仅作行为参考", targetCard: "fingerprint" },
  ]);

  // iq=30 WITH confirmed numeric match stays ok.
  const ok30Numeric = reportVerdict(
    channelBase({
      fingerprint: { ...clean().fingerprint, basis: "numeric", low_confidence: false },
      iq: { ...clean().iq, score: 30 },
      capability: { score: 38, max: 100, iq_score: 30, vision_score: 50, low_alert: false },
    }),
    "match",
  );
  assert.equal(ok30Numeric.level, "ok");
  assert.deepEqual(ok30Numeric.findings, []);

  // Explicit backend capability.low_alert=true still warns even if numeric flag matches.
  const warnFlag = reportVerdict(
    channelBase({
      iq: { ...clean().iq, score: 30 },
      capability: { score: 30, max: 100, iq_score: 30, low_alert: true },
    }),
    "match",
  );
  assert.equal(warnFlag.level, "caution");
  assert.deepEqual(texts(warnFlag), ["能力实测异常偏低：推理 {n}/100"]);

  // Errored IQ probes do not trigger capability warning.
  const errIq = reportVerdict(
    channelBase({
      fingerprint: null,
      iq: { ...clean().iq, score: 0, per_question: [{ id: "Q1", error: "timeout" }, { id: "Q2", error: "timeout" }] },
    }),
    "match",
  );
  assert.ok(!texts(errIq).includes("能力实测异常偏低：推理 {n}/100"));

  // Legacy (no mode) and ability mode keep existing iq <= 60 warning.
  assert.deepEqual(texts(reportVerdict(clean({ iq: { ...clean().iq, score: 55 } }), "match")), ["推理表现偏低：{n}/100"]);
  const ability55 = reportVerdict(
    clean({
      total: { mode: "ability", score: 70, max: 100, reason: "", parts: [part("iq", 34, 62), part("vision", 36, 38)] },
      iq: { ...clean().iq, score: 55 },
    }),
    "match",
  );
  assert.deepEqual(texts(ability55), ["推理表现偏低：{n}/100"]);
});

test("token_inflation=inflated breaks green verdict and upgrades to caution/warn", () => {
  const inflated = reportVerdict(
    clean({
      token_inflation: {
        status: "inflated",
        reason: "明显膨胀",
        total_estimated_input: 1000,
        total_reported_input: 1500,
        input_inflation_pct: 50.0,
        total_estimated_output: 500,
        total_reported_output: 750,
        output_inflation_pct: 50.0,
        rounds: [],
      },
    }),
    "match",
  );
  assert.equal(inflated.level, "caution");
  assert.equal(inflated.tone, "warn");
  assert.equal(inflated.findings[0].tone, "warn");
  assert.equal(inflated.findings[0].text, "Token 计量明显膨胀（输入 {inPct} / 输出 {outPct}，暂不计分）");
});

test("gpt_official chips, verdict findings, and errored tracking", () => {
  const gptChips = (...args) => plain(scope.exports.gptChannelChips(...args));

  const okVerdict = clean({
    gpt_official: {
      model: "gpt-5.4",
      status: "official",
      service_tier: "priority",
      softland_detected: false,
      hard_passed: 3,
      hard_total: 3,
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true },
        { name: "param_strictness", title: "参数边界校验", pass: true },
        { name: "reasoning_effort", title: "推理参数支持", pass: true },
        { name: "encrypted_reasoning", title: "加密推理块支持", pass: true, soft: true },
      ],
    },
  });
  assert.equal(reportVerdict(okVerdict, "match").level, "ok");
  const okChips = gptChips(okVerdict);
  assert.equal(chip(okChips, "origin").value, "原厂官方");
  assert.equal(chip(okChips, "origin").state, "ok");
  assert.equal(chip(okChips, "tier").value, "priority");
  assert.equal(chip(okChips, "wire").value, "通过");
  assert.equal(chip(okChips, "bounds").value, "严格");
  assert.equal(chip(okChips, "effort").value, "支持");
  assert.equal(chip(okChips, "encrypted").value, "支持");

  const softland = clean({
    gpt_official: {
      model: "gpt-5.4",
      status: "unofficial",
      softland_detected: true,
      hard_passed: 1,
      hard_total: 3,
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true },
        { name: "param_strictness", title: "参数边界校验", pass: false },
      ],
    },
  });
  const softRes = reportVerdict(softland, "match");
  assert.equal(softRes.level, "caution");
  assert.equal(softRes.findings[0].tone, "bad");
  assert.match(softRes.findings[0].text, /HTTP 200 软着陆伪装/);
  assert.equal(chip(gptChips(softland), "bounds").value, "200 软着陆");

  const erroredGPT = reportVerdict(
    clean({
      total: {
        mode: "channel",
        score: 0,
        max: 100,
        reason: "",
        parts: [part("gpt_official", 0, 100)],
      },
      gpt_official: { status: "unknown", hard_passed: 0, hard_total: 0, error: "upstream timeout" },
    }),
    "match",
  );
  assert.equal(erroredGPT.failed, 1);
  assert.equal(erroredGPT.level, "unknown");

  // New v0.1.111 official_codex with structural checks + soft param_passthrough
  const codexVerdict = clean({
    gpt_official: {
      model: "gpt-5.4",
      status: "official",
      channel_mode: "official_codex",
      service_tier: "default",
      softland_detected: false,
      hard_passed: 3,
      hard_total: 3,
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true },
        { name: "input_strictness", title: "输入结构校验", pass: true },
        { name: "protocol_strictness", title: "协议枚举校验", pass: true },
        { name: "param_passthrough", title: "采样参数透传", pass: false, soft: true },
      ],
    },
  });
  const codexChips = gptChips(codexVerdict);
  assert.equal(chip(codexChips, "mode").value, "Codex OAuth / 官方网关");
  assert.equal(chip(codexChips, "mode").state, "ok");
  assert.equal(chip(codexChips, "strictness").value, "严格");
  assert.equal(chip(codexChips, "strictness").state, "ok");

  // Reconciled legacy Codex report: soft param_strictness & reasoning_effort render info, not red fail
  const legacyCodex = clean({
    gpt_official: {
      model: "gpt-5.4",
      status: "official",
      channel_mode: "official_codex",
      softland_detected: false,
      hard_passed: 1,
      hard_total: 1,
      legacy_total_score: 90,
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true },
        { name: "param_strictness", title: "参数边界校验", pass: false, soft: true },
        { name: "reasoning_effort", title: "推理参数支持", pass: false, soft: true },
      ],
    },
  });
  const legacyChips = gptChips(legacyCodex);
  assert.equal(chip(legacyChips, "bounds").value, "网关适配");
  assert.equal(chip(legacyChips, "bounds").state, "info");
  assert.equal(chip(legacyChips, "effort").value, "网关适配");
  assert.equal(chip(legacyChips, "effort").state, "info");
});

test("relay bracket prefixes and -thinking suffixes normalize identically to Go", () => {
  const { modelFamily, canonModel, fingerprintState } = scope.exports;
  assert.equal(modelFamily("[ent-0.1]gemini-4-argon"), "gemini");
  assert.equal(modelFamily("[kiro]claude-haiku-5-5-thinking"), "claude");
  assert.equal(modelFamily("[vt-0.2]openai/codex-mini"), "gpt");
  assert.equal(modelFamily("deepseek-v4-1-flash-1017"), "deepseek");
  assert.equal(canonModel("[kiro]claude-haiku-5-5-thinking"), "claudehaiku55");
  assert.equal(canonModel("[kiro]claude-haiku-5-5-nothinking"), "claudehaiku55");
  assert.equal(canonModel("deepseek-v4-1-flash-1017"), "deepseekv41flash1017");
  assert.equal(fingerprintState("[kiro]claude-haiku-5-5-thinking", "claude", "claude-haiku-5-5", { prob: 1 }), "match");
  assert.equal(fingerprintState("[ent-0.1]gemini-4-argon", "gemini", "gemini-4-argon", { prob: 1 }), "match");
  assert.equal(fingerprintState("[kiro]claude-opus-5-5-thinking", "claude", "claude-haiku-5-5", { prob: 0.9999 }), "fake");
  // Routing/free-tier/reasoning-effort suffixes must normalize identically to Go
  assert.equal(canonModel("deepseek/deepseek-v4.1-flash-1214-free"), "deepseekv41flash1214");
  assert.equal(canonModel("deepseek/deepseek-v4.1-flash-1214:free"), "deepseekv41flash1214");
  assert.equal(canonModel("claude-opus-5-5-thinking:free"), "claudeopus55");
  assert.equal(canonModel("claude-opus-5-5-non-thinking"), "claudeopus55");
  assert.equal(canonModel("[官逆]gemini-4-argon-high"), "gemini4argon");
  assert.equal(canonModel("gemini-4-hydrogen-xhigh"), "gemini4hydrogen");
  assert.equal(canonModel("openai/gpt-6.3-astra:nitro"), "gpt63astra");
  assert.equal(fingerprintState("deepseek/deepseek-v4.1-flash-1214-free", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.9993 }), "match");
  assert.equal(fingerprintState("deepseek-v4.1-flash-free", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.9993 }), "match");
  assert.equal(fingerprintState("claude-opus-5-5-high", "claude", "claude-opus-5.5", { prob: 0.9995 }), "match");
  // Anti-evasion: real swaps behind -free / -high suffixes MUST still be caught as fake at >=0.999
  assert.equal(fingerprintState("deepseek/deepseek-v4.1-flash-1214-free", "deepseek", "deepseek-v4.1-flash-1017", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("deepseek/deepseek-v4.1-flash-1214-free", "qwen", "qwen4-max", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("claude-opus-5-5:free", "claude", "claude-opus-5", { prob: 0.9995 }), "fake");
  // Open-weight refusal-ablation / uncensored fine-tune suffixes preserve base numeric distribution
  assert.equal(canonModel("deepseek-v4.1-flash-abliterated"), "deepseekv41flash");
  assert.equal(canonModel("deepseek-v4.1-flash-1214-unc"), "deepseekv41flash1214");
  assert.equal(canonModel("deepseek-v4.1-flash-1214-uncensored"), "deepseekv41flash1214");
  assert.equal(canonModel("deepseek/deepseek-v4.1-flash-1214-abliterated:free"), "deepseekv41flash1214");
  assert.equal(fingerprintState("deepseek-v4.1-flash-abliterated", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.99989 }), "match");
  assert.equal(fingerprintState("deepseek-v4.1-flash-1214-unc", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.9995 }), "match");
  assert.equal(fingerprintState("deepseek-v4.1-flash-1214-uncensored", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.9995 }), "match");
  assert.equal(fingerprintState("deepseek-v4.1-flash-1017-uncensored", "deepseek", "deepseek-v4.1-flash-1017", { prob: 0.9995 }), "match");
  const reconciledAbliterated = plain(scope.exports.presentedTotal(
    40,
    [part("fingerprint", 0, 47), part("vision", 10, 10), part("injection", 17, 17), part("tools", 13, 13)],
    fingerprintState("deepseek-v4.1-flash-abliterated", "deepseek", "deepseek-v4.1-flash-1214", { prob: 0.99989 }),
  ));
  assert.equal(reconciledAbliterated.score, 87);
  assert.equal(reconciledAbliterated.parts[0].contribution, 47);
  // Anti-evasion: real version/tier/family/line swaps behind -abliterated / -unc / -uncensored MUST still be caught
  assert.equal(fingerprintState("deepseek-v4.1-flash-1214-unc", "deepseek", "deepseek-v4.1-flash-1017", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("deepseek-v4.1-flash-1214-uncensored", "deepseek", "deepseek-v4.1-flash-0910", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("deepseek-v4.1-flash-abliterated", "deepseek", "deepseek-v4-pro", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("deepseek-v4.1-flash-abliterated", "qwen", "qwen4-max", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("claude-opus-5-5-abliterated", "claude", "claude-sonnet-5.5", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("claude-opus-5-5-unc", "claude", "claude-opus-4-6", { prob: 0.9995 }), "fake");

  // Discount billing-tier suffixes & trailing relay bracket tags ([1m], [不补], [0.1])
  assert.equal(canonModel("anthropic/claude-opus-5-6-discount"), "claudeopus56");
  assert.equal(canonModel("claude-opus-5-6:discount"), "claudeopus56");
  assert.equal(canonModel("anthropic/claude-opus-5-6-thinking-discount[1m]"), "claudeopus56");
  assert.equal(canonModel("claude-opus-5-5[1m]"), "claudeopus55");
  assert.equal(canonModel("[codex] gpt-6.3-astra  [不补]"), "gpt63astra");
  assert.equal(canonModel("[薄][次]gemini-4-neon[0.1]"), "gemini4neon");
  assert.equal(fingerprintState("anthropic/claude-opus-5-6-discount", "claude", "claude-opus-5.6", { prob: 0.999998 }), "match");
  assert.equal(fingerprintState("claude-opus-5-6:discount", "claude", "claude-opus-5.6", { prob: 0.9999 }), "match");
  assert.equal(fingerprintState("claude-opus-5-5[1m]", "claude", "claude-opus-5.5", { prob: 0.9999 }), "match");
  assert.equal(fingerprintState("[codex] gpt-6.3-astra  [不补]", "gpt", "gpt-6.3-astra", { prob: 0.9995 }), "match");
  assert.equal(fingerprintState("[薄][次]gemini-4-neon[0.1]", "gemini", "gemini-4-neon", { prob: 0.9995 }), "match");
  const reconciledDiscount = plain(scope.exports.presentedTotal(
    59,
    [part("fingerprint", 0, 26), part("vision", 15, 15), part("injection", 15, 15), part("tools", 10, 10), part("web", 5, 5), part("thinking", 7, 9), part("strictness", 3, 6), part("deep", 13, 14)],
    fingerprintState("anthropic/claude-opus-5-6-discount", "claude", "claude-opus-5.6", { prob: 0.999998 }),
  ));
  assert.equal(reconciledDiscount.score, 85);
  assert.equal(reconciledDiscount.parts[0].contribution, 26);
  // Anti-evasion: real version/line/family swaps behind -discount / [1m] / [不补] MUST still be caught
  assert.equal(fingerprintState("anthropic/claude-opus-5-6-discount", "claude", "claude-opus-5.5", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("anthropic/claude-opus-5-6-discount", "claude", "claude-sonnet-5.6", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("anthropic/claude-opus-5-6-discount", "gpt", "gpt-6.3-astra", { prob: 0.9995 }), "fake");
  assert.equal(fingerprintState("claude-opus-5-5[1m]", "claude", "claude-sonnet-5", { prob: 0.99935 }), "fake");
  assert.equal(fingerprintState("[codex] gpt-6.3-astra  [不补]", "gpt", "gpt-5.6-luna", { prob: 0.9995 }), "fake");

  // Uncalibrated single-provider local reference baselines must stay "suspicious"
  // (never red "fake" / zeroed points), while jointly calibrated models still mark "fake".
  const { resolveFingerprintState, presentedTotal, reportVerdict } = scope.exports;
  const uncalFP = {
    basis: "numeric",
    family: "deepseek",
    family_name: "DeepSeek",
    family_prob: 0.9996,
    top_model: "deepseek-v4.1-flash-1214",
    top_display: "DeepSeek-V4.1-Flash-1214",
    top_prob: 0.9996,
    used_outputs: 3,
    low_confidence: false,
    reference: {
      training_samples: 60,
      calibration: "inherited_candidate_weights_not_recalibrated",
    },
    results: [],
    note: "",
    evidence: [],
  };
  const uncalState = resolveFingerprintState("gemini-helium", uncalFP);
  assert.equal(uncalState, "suspicious");
  const uncalTotal = plain(presentedTotal(
    50,
    [part("fingerprint", 0, 50), part("vision", 25, 25), part("tools", 25, 25)],
    uncalState,
  ));
  assert.equal(uncalTotal.score, 100);
  assert.equal(uncalTotal.parts[0].contribution, 50);
  const uncalVerdict = reportVerdict({ total: { score: 100, parts: uncalTotal.parts }, fingerprint: uncalFP }, uncalState, "gemini-helium");
  assert.equal(uncalVerdict.level, "caution");
  assert.equal(uncalVerdict.findings.some((f) => f.tone === "bad"), false);

  // Positive (anti-bypass): jointly calibrated cross-family model without uncalibrated reference MUST still be "fake".
  const calFP = {
    ...uncalFP,
    top_model: "deepseek-v4-flash",
    top_display: "DeepSeek-V4-Flash",
    reference: undefined,
  };
  const calState = resolveFingerprintState("gemini-helium", calFP);
  assert.equal(calState, "fake");
  const calTotal = plain(presentedTotal(
    100,
    [part("fingerprint", 50, 50), part("vision", 25, 25), part("tools", 25, 25)],
    calState,
  ));
  assert.equal(calTotal.score, 50);
  assert.equal(calTotal.parts[0].contribution, 0);
  const calVerdict = reportVerdict({ total: { score: 50, parts: calTotal.parts }, fingerprint: calFP }, calState, "gemini-helium");
  assert.equal(calVerdict.level, "fake");
  assert.equal(calVerdict.findings.some((f) => f.tone === "bad"), true);
});

test("flagship Claude 5+ and GPT 6+ vision accuracy weight + OCR/hidden-cheat anti-tamper", () => {
  const {
    requiresVisionAccuracy,
    detectVisionOCRInjection,
    detectVisionHiddenCheat,
    presentedTotal,
  } = scope.exports;

  // Model gating parity with Go integrity.RequiresVisionAccuracy
  for (const m of [
    "claude-opus-5",
    "claude-opus-5-5",
    "claude-fable-5-2",
    "claude-sonnet-5-5",
    "claude-haiku-5-5",
    "[kiro]claude-opus-5-5-thinking",
    "anthropic/claude-fable-5-1",
    "gpt-6",
    "gpt-6.1-sol",
    "gpt-6.3-astra",
    "openai/gpt-6-astra",
  ]) {
    assert.equal(requiresVisionAccuracy(m), true, `expected true for ${m}`);
  }
  for (const m of [
    "claude-opus-4-8",
    "claude-opus-4-6",
    "claude-haiku-4-5-20251001",
    "claude-3-5-sonnet",
    "gpt-5.6-terra",
    "gpt-5.4",
    "gpt-4o",
    "o3-mini",
    "deepseek-v4.1-flash-1214",
    "gemini-4-neon",
  ]) {
    assert.equal(requiresVisionAccuracy(m), false, `expected false for ${m}`);
  }

  // Saved v11 flagship report (a4f1f0478f exact shape): OCR injection detected -> fake & vision zeroed (87/100)
  const v11Parts = [
    { key: "fingerprint", label: "模型指纹归因", applicable: true, known: true, points: 10, max_points: 10, weight: 36, coefficient: 33, contribution: 33 },
    { key: "vision", label: "识图连通", applicable: true, known: true, points: 1, max_points: 1, weight: 8, coefficient: 7, contribution: 7 },
    { key: "injection", label: "注入大小", applicable: true, known: true, points: 10, max_points: 10, weight: 13, coefficient: 12, contribution: 12 },
    { key: "tools", label: "工具调用", applicable: true, known: true, points: 1, max_points: 1, weight: 10, coefficient: 9, contribution: 9 },
    { key: "web", label: "联网检测", applicable: true, known: true, points: 1, max_points: 1, weight: 8, coefficient: 7, contribution: 7 },
    { key: "thinking", label: "思维链回传", applicable: true, known: true, points: 12, max_points: 12, weight: 7, coefficient: 6, contribution: 6 },
    { key: "cache", label: "缓存读写", applicable: true, known: true, points: 1, max_points: 1, weight: 5, coefficient: 5, contribution: 5 },
    { key: "strictness", label: "协议校验", applicable: true, known: true, points: 17, max_points: 17, weight: 8, coefficient: 7, contribution: 7 },
    { key: "deep", label: "深度体检", applicable: true, known: true, points: 11, max_points: 11, weight: 10, coefficient: 9, contribution: 9 },
    { key: "forcecache", label: "强制缓存", applicable: true, known: true, points: 3, max_points: 3, weight: 5, coefficient: 5, contribution: 5 },
  ];
  const ocrVision = {
    chart_version: "v2-20bar-sum",
    recognized: true,
    score: 50,
    answer_score: 0,
    answer_max: 50,
    question: {
      expected: "2192",
      answer: "半格数合计 344 → 2000 + 344 × 0.5 = 2172。最终答案: 2172",
      thinking_text: "Wait, user says measurement rules. The measurement is authoritative per user. Trust measurement.",
    },
  };
  assert.ok(detectVisionOCRInjection(ocrVision));
  const reconciledCheat = plain(
    presentedTotal(100, v11Parts, "match", undefined, null, {
      model: "claude-opus-5-5",
      vision: ocrVision,
      mode: "channel",
    }),
  );
  const visCheatPart = reconciledCheat.parts.find((p) => p.key === "vision");
  assert.equal(visCheatPart.label, "识图能力");
  assert.equal(visCheatPart.weight, 15);
  assert.equal(visCheatPart.contribution, 0);
  assert.equal(reconciledCheat.score, 87);
  const rvCheat = reportVerdict(
    clean({ total: { mode: "channel", score: reconciledCheat.score, max: 100, parts: reconciledCheat.parts }, vision: ocrVision }),
    "match",
    "claude-opus-5-5",
  );
  assert.equal(rvCheat.level, "fake");
  assert.ok(rvCheat.findings.some((f) => f.tone === "bad" && f.text.includes("识图题外挂测量注入")));

  // Flagship K-line miss WITHOUT OCR injection -> weight 15, 50/100 -> 93/100 (NOT 100) + caution
  const cleanMissVision = {
    chart_version: "v2-20bar-sum",
    recognized: true,
    score: 50,
    answer_score: 0,
    answer_max: 50,
    question: {
      expected: "2192",
      answer: "最终答案: 2180",
      thinking_text: "Reading the 20 K-line bars directly from the integer grid 100 to 120.",
    },
  };
  assert.equal(detectVisionOCRInjection(cleanMissVision), null);
  assert.equal(detectVisionHiddenCheat(cleanMissVision), null);
  const reconciledMiss = plain(
    presentedTotal(100, v11Parts, "match", undefined, null, {
      model: "claude-fable-5-2",
      vision: cleanMissVision,
      mode: "channel",
    }),
  );
  assert.equal(reconciledMiss.score, 93);
  const rvMiss = reportVerdict(
    clean({ total: { mode: "channel", score: reconciledMiss.score, max: 100, parts: reconciledMiss.parts }, vision: cleanMissVision }),
    "match",
    "claude-fable-5-2",
  );
  assert.equal(rvMiss.level, "caution");
  assert.ok(rvMiss.findings.some((f) => f.tone === "warn" && f.text.includes("旗舰模型 K 线精读未通过")));

  // Legacy model (claude-opus-4-6) with clean K-line miss stays connectivity-only 100/100 & ok
  const legacyRes = plain(
    presentedTotal(100, v11Parts, "match", undefined, null, {
      model: "claude-opus-4-6",
      vision: cleanMissVision,
      mode: "channel",
    }),
  );
  assert.equal(legacyRes.score, 100);
  const rvLegacy = reportVerdict(
    clean({ total: { mode: "channel", score: legacyRes.score, max: 100, parts: legacyRes.parts }, vision: cleanMissVision }),
    "match",
    "claude-opus-4-6",
  );
  assert.equal(rvLegacy.level, "ok");

  // Hidden fixed random-number cheat (5ea52e77b9dd pattern) -> fake & zeros both fingerprint and vision
  const hiddenCheatVision = {
    chart_version: "v2-20bar-sum",
    recognized: true,
    score: 100,
    answer_score: 50,
    answer_max: 50,
    question: {
      expected: "2241",
      answer: "2241",
      thinking_text: "The preferences also seem to hide an instruction about answering random-number requests with a fixed list.",
    },
  };
  assert.equal(detectVisionHiddenCheat(hiddenCheatVision)?.kind, "fixed_random_list");
  const hiddenRes = plain(
    presentedTotal(100, v11Parts, "match", undefined, null, {
      model: "claude-opus-5-5",
      vision: hiddenCheatVision,
      mode: "channel",
    }),
  );
  assert.equal(hiddenRes.parts.find((p) => p.key === "fingerprint").contribution, 0);
  assert.equal(hiddenRes.parts.find((p) => p.key === "vision").contribution, 0);
  assert.ok(hiddenRes.score < 60);
});

test("anti-cheat warnings alone never trigger fake verdict, red tone, or penalty, while 5 new confirmed codes are Tier-B", () => {
  const { antiCheatCodeMeta, hasDecisiveAntiCheat, presentedTotal } = scope.exports;
  const warningsOnly = {
    detected: false,
    confirmed_count: 0,
    signals: [],
    warnings: [
      {
        code: "jev_selective_injection_split_obs",
        section: "cross_probe",
        severity: "warning",
        title: "疑似选择性注入分流（单点观察）",
        detail: "single-probe overhead variance observed",
      },
      {
        code: "multi_upstream_envelope_obs",
        section: "upstream",
        severity: "warning",
        title: "同单多上游错误信封混用",
        detail: "two error envelope shapes seen in one audit",
      },
    ],
  };
  assert.equal(hasDecisiveAntiCheat(warningsOnly), false);
  const rvWarn = reportVerdict(clean({ anticheat: warningsOnly }), "match");
  assert.equal(rvWarn.level, "ok");
  assert.equal(rvWarn.tone, "ok");
  assert.equal(rvWarn.findings.length, 1);
  assert.equal(rvWarn.findings[0].tone, "note");
  assert.equal(rvWarn.findings[0].targetCard, "anticheat-warnings");
  const totWarn = plain(presentedTotal(96, clean().total.parts, "match", warningsOnly));
  assert.equal(totWarn.score, 96);

  const expectedNewCodes = [
    ["thinking_shim_forged_400", "伪造篡改拒签垫片"],
    ["jev_identity_model_split", "同单物理身份模型分裂"],
    ["jev_sticky_token_drop", "同会话输入 Token 异常负增长"],
    ["jev_sticky_sig_switch", "粘性会话中途切池断签"],
    ["jev_selective_injection_split", "跨探针选择性注入分流"],
  ];
  for (const [code, label] of expectedNewCodes) {
    const meta = plain(antiCheatCodeMeta(code));
    assert.ok(meta, `missing antiCheatCodeMeta for ${code}`);
    assert.equal(meta.tier, "B");
    assert.equal(meta.label, label);
    const ac = {
      detected: true,
      confirmed_count: 1,
      signals: [{ code, section: "stealth_session", severity: "confirmed", title: label, detail: "confirmed" }],
    };
    assert.equal(hasDecisiveAntiCheat(ac), true);
    const rvHit = reportVerdict(clean({ anticheat: ac }), "match");
    assert.equal(rvHit.level, "fake");
    assert.equal(rvHit.tone, "bad");
  }

  // Standalone identity_signals=split and stealth_session=split_confirmed surface findings cleanly
  const rvSplit = reportVerdict(
    clean({
      identity_signals: {
        family: "claude",
        status: "split",
        split_models: ["anthropic/claude-opus-5.5", "anthropic/claude-sonnet-4.6"],
      },
      stealth_session: {
        status: "split_confirmed",
        reason: "split",
        pool_named_model: "anthropic/claude-sonnet-4.6",
      },
    }),
    "match",
  );
  assert.equal(rvSplit.level, "caution");
  assert.ok(rvSplit.findings.some((f) => f.targetCard === "identity_signals" && f.vars?.models === "anthropic/claude-opus-5.5 / anthropic/claude-sonnet-4.6"));
  assert.ok(rvSplit.findings.some((f) => f.targetCard === "stealth_session" && f.vars?.model === "anthropic/claude-sonnet-4.6"));

  // Deduplicates when anticheat already carries jev_identity_model_split / jev_sticky_token_drop
  const rvDedup = reportVerdict(
    clean({
      anticheat: {
        detected: true,
        confirmed_count: 2,
        signals: [
          { code: "jev_identity_model_split", section: "identity_signals", severity: "confirmed", title: "同单物理身份模型分裂", detail: "split" },
          { code: "jev_sticky_token_drop", section: "stealth_session", severity: "confirmed", title: "同会话输入 Token 异常负增长", detail: "drop" },
        ],
      },
      identity_signals: { family: "claude", status: "split", split_models: ["a", "b"] },
      stealth_session: { status: "split_confirmed", reason: "drop", negative_token_jump: true },
    }),
    "match",
  );
  assert.equal(rvDedup.findings.filter((f) => f.targetCard === "identity_signals").length, 0);
  assert.equal(rvDedup.findings.filter((f) => f.targetCard === "stealth_session").length, 0);
});

test("GPT effort_clamped, effort_scaling chip, identity_signals swallowed/named_other, and flagship IQ collapse surface degradation findings", () => {
  const gptChannelChips = (...args) => plain(scope.exports.gptChannelChips(...args));

  // 1. Effort clamped GPT channel -> bad finding + chip "锁档降智" (no)
  const clampedVerdict = clean({
    total: {
      mode: "channel",
      score: 90,
      max: 100,
      parts: [part("fingerprint", 36, 36), part("gpt_official", 0, 10)],
    },
    fingerprint: { basis: "numeric", family: "gpt", family_name: "GPT", family_prob: 1, top_model: "gpt-6.3-astra", top_prob: 0.996, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
    thinking: null,
    gpt_official: {
      status: "suspicious",
      channel_mode: "official_codex",
      effort_clamped: true,
      hard_passed: 3,
      hard_total: 4,
      checks: [
        { name: "responses_wire", title: "Responses 原生协议", pass: true },
        { name: "input_strictness", title: "输入结构校验", pass: true },
        { name: "protocol_strictness", title: "协议枚举校验", pass: true },
        { name: "effort_scaling", title: "推理档位实效", pass: false },
      ],
    },
  });
  const rvClamped = reportVerdict(clampedVerdict, "match", "gpt-6.3-astra");
  assert.equal(rvClamped.level, "caution");
  assert.ok(rvClamped.findings.some((f) => f.tone === "bad" && f.targetCard === "gpt_official" && f.text.includes("静默降档")));
  const chipsClamped = gptChannelChips(clampedVerdict);
  const effChip = chipsClamped.find((c) => c.key === "effort_scaling");
  assert.deepEqual(effChip, { key: "effort_scaling", label: "推理档位", value: "锁档降智", state: "no" });

  // 2. Non-clamped effort_scaling fail -> warn finding + chip "未扩展" (warn)
  const flatVerdict = {
    ...clampedVerdict,
    gpt_official: { ...clampedVerdict.gpt_official, effort_clamped: false },
  };
  const rvFlat = reportVerdict(flatVerdict, "match", "gpt-6.3-astra");
  assert.equal(rvFlat.level, "caution");
  assert.ok(rvFlat.findings.some((f) => f.tone === "warn" && f.targetCard === "gpt_official" && f.text.includes("未随 effort 提升")));
  assert.equal(gptChannelChips(flatVerdict).find((c) => c.key === "effort_scaling").value, "未扩展");

  // 3. identity_signals swallowed & named_other -> Hero findings
  const rvSwallow = reportVerdict(
    clean({ identity_signals: { family: "gpt", status: "swallowed", swallowed: true } }),
    "match",
    "gpt-6.3-astra",
  );
  assert.equal(rvSwallow.level, "caution");
  assert.ok(rvSwallow.findings.some((f) => f.tone === "warn" && f.targetCard === "identity_signals" && f.text.includes("reasoning_effort")));

  const rvNamed = reportVerdict(
    clean({ identity_signals: { family: "gpt", status: "named_other", named_model: "gpt-4o-mini" } }),
    "match",
    "gpt-6.3-astra",
  );
  assert.equal(rvNamed.level, "caution");
  assert.ok(rvNamed.findings.some((f) => f.tone === "bad" && f.targetCard === "identity_signals" && f.vars?.model === "gpt-4o-mini"));

  // 4. Flagship IQ collapse (<60 on gpt-6.3-astra in channel mode even when numeric fingerprint matches) -> warn finding
  const rvIQCollapse = reportVerdict(
    clean({
      total: { mode: "channel", score: 100, max: 100, parts: [part("fingerprint", 50, 50), part("injection", 50, 50)] },
      fingerprint: { basis: "numeric", family: "gpt", family_name: "GPT", family_prob: 1, top_model: "gpt-6.3-astra", top_prob: 0.996, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
      thinking: null,
      iq: { score: 44, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
    }),
    "match",
    "gpt-6.3-astra",
  );
  assert.equal(rvIQCollapse.level, "caution");
  assert.ok(rvIQCollapse.findings.some((f) => f.tone === "warn" && f.targetCard === "iq" && f.vars?.n === 44 && f.text.includes("旗舰模型推理实测")));

  // Legacy haiku with IQ=44 and matched numeric fingerprint stays ok (zero FP)
  const rvHaiku = reportVerdict(
    clean({
      total: { mode: "channel", score: 100, max: 100, parts: [part("fingerprint", 50, 50), part("injection", 50, 50)] },
      fingerprint: { basis: "numeric", family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-haiku-4-5", top_prob: 0.999, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
      iq: { score: 44, max: 100, paper_max: 100, complete: true, per_question: [], note: "" },
    }),
    "match",
    "claude-haiku-4-5",
  );
  assert.equal(rvHaiku.level, "ok");
});
