const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const ts = require("typescript");
const React = require("react");
const { renderToStaticMarkup } = require("react-dom/server");
const appRequire = require("./app-require.cjs");

function loadWithLang(filename, lang = "zh", extraImports = {}) {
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
  const source = fs.readFileSync(path.join(__dirname, filename), "utf8");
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
      if (extraImports[name]) return extraImports[name];
      return appRequire(name);
    },
    URL,
    URLSearchParams,
  };
  scope.module.exports = scope.exports;
  vm.runInNewContext(compiled, scope);
  return scope.module.exports;
}

test("cleanApiKey strips Bearer, Authorization, x-api-key, quotes, and whitespace", () => {
  const { cleanApiKey } = appRequire("@/lib/input-clean");

  assert.deepEqual({ ...cleanApiKey("Bearer sk-test-123") }, { value: "sk-test-123", changed: true });
  assert.deepEqual({ ...cleanApiKey("  bearer Bearer 'sk-test-456' \n") }, { value: "sk-test-456", changed: true });
  assert.deepEqual({ ...cleanApiKey('Authorization: Bearer "sk-ant-789"') }, { value: "sk-ant-789", changed: true });
  assert.deepEqual({ ...cleanApiKey("x-api-key: sk-k-111") }, { value: "sk-k-111", changed: true });
  assert.deepEqual({ ...cleanApiKey("`sk-clean-000`") }, { value: "sk-clean-000", changed: true });
  assert.deepEqual({ ...cleanApiKey("sk-already-clean") }, { value: "sk-already-clean", changed: false });
  assert.deepEqual({ ...cleanApiKey("") }, { value: "", changed: false });
});

test("cleanBaseUrl prepends scheme, trims endpoint paths, and strips query/hash", () => {
  const { cleanBaseUrl } = appRequire("@/lib/input-clean");

  const r1 = cleanBaseUrl("api.example.com/v1/chat/completions?foo=bar#frag");
  assert.equal(r1.value, "https://api.example.com");
  assert.equal(r1.protocol, "chat");
  assert.equal(r1.changed, true);

  const r2 = cleanBaseUrl("https://relay.example.com/sub/v1/messages/");
  assert.equal(r2.value, "https://relay.example.com/sub");
  assert.equal(r2.protocol, "anthropic");
  assert.equal(r2.changed, true);

  const r3 = cleanBaseUrl("https://api.openai.com/v1/responses");
  assert.equal(r3.value, "https://api.openai.com");
  assert.equal(r3.protocol, "openai");
  assert.equal(r3.changed, true);

  const r4 = cleanBaseUrl("localhost:8770/v1/");
  assert.equal(r4.value, "http://localhost:8770/v1");
  assert.equal(r4.changed, true);

  const r5 = cleanBaseUrl("https://clean.example.com");
  assert.equal(r5.value, "https://clean.example.com");
  assert.equal(r5.changed, false);
});

test("parseCurlSnippet extracts URL, key, model, and protocol from Unix and Windows cURL snippets", () => {
  const { parseCurlSnippet } = appRequire("@/lib/input-clean");

  const chatCurl = `curl -X POST https://api.relay.dev/v1/chat/completions \\
    -H "Authorization: Bearer sk-relay-123" \\
    -H "Content-Type: application/json" \\
    -d '{"model": "deepseek-v4.1-flash", "messages": [{"role":"user","content":"hi"}]}'`;
  assert.deepEqual({ ...parseCurlSnippet(chatCurl) }, {
    baseUrl: "https://api.relay.dev",
    key: "sk-relay-123",
    model: "deepseek-v4.1-flash",
    protocol: "chat",
  });

  const anthropicCurl = `curl https://claude.relay.dev/v1/messages \\
    -H 'x-api-key: sk-ant-xyz' \\
    -H 'anthropic-version: 2023-06-01' \\
    --data-raw '{"model":"claude-opus-5-5","max_tokens":1024}'`;
  assert.deepEqual({ ...parseCurlSnippet(anthropicCurl) }, {
    baseUrl: "https://claude.relay.dev",
    key: "sk-ant-xyz",
    model: "claude-opus-5-5",
    protocol: "anthropic",
  });

  const responsesCurl = `curl.exe --url "https://gpt.relay.dev/v1/responses" ^
    -H "Authorization: Bearer sk-gpt-999" ^
    -d "{\\"model\\": \\"gpt-5.4\\", \\"input\\": \\"hi\\"}"`;
  assert.deepEqual({ ...parseCurlSnippet(responsesCurl) }, {
    baseUrl: "https://gpt.relay.dev",
    key: "sk-gpt-999",
    model: "gpt-5.4",
    protocol: "openai",
  });

  assert.equal(parseCurlSnippet("https://api.example.com"), null);
  assert.equal(parseCurlSnippet("sk-not-a-curl"), null);
});

test("reportVerdict attaches targetCard to findings and maps anti-cheat + failed probes", () => {
  const { reportVerdict, antiCheatCodeMeta, channelChips, channelChipTip } = appRequire("@/lib/report-view");

  const v = {
    total: {
      score: 40,
      max: 100,
      reason: "",
      parts: [
        { key: "fingerprint", label: "模型指纹归因", applicable: true, known: true, coefficient: 30, contribution: 0 },
        { key: "injection", label: "注入大小", applicable: true, known: true, coefficient: 20, contribution: 4 },
        { key: "tools", label: "工具调用", applicable: true, known: false, coefficient: 20, contribution: 0 },
      ],
    },
    anticheat: {
      detected: true,
      confirmed_count: 2,
      penalized_parts: ["fingerprint"],
      signals: [
        {
          code: "fp_dynamic_trap_tampered",
          section: "fingerprint",
          severity: "confirmed",
          title: "数字指纹动态锚点遭篡改或错位",
          detail: "2 次带动态锚点规则的 1..355 挑战失败且出现锚点置首/置尾/严重错位或未反转抓取特征（trap-1(锚点XNWH,锚点置首(前0/后286))），确认为针对动态陷阱的正则劫持或篡改。",
        },
        {
          code: "fp_dynamic_trap_splice",
          section: "fingerprint",
          severity: "confirmed",
          title: "数字指纹动态陷阱流拼接劫持",
          detail: "动态锚点边界前后检测到独立数字流拼接碰撞（trap-1(锚点QMVK,preInPost=88%,hpInTp=4%,gap=0.84,postDup=1.0%)[首行换行断层]），确认为先放行锚点前缀再拼入伪造数字流的混合劫持。",
        },
      ],
    },
    injection: { inj: 5000, score: 4, reliable: true, points: [] },
    tools: { error: "timeout" },
    token_inflation: { status: "inflated", input_inflation_pct: 42.5, output_inflation_pct: 5.0 },
  };

  const res = reportVerdict(v, "match", "claude-opus-5-5");
  assert.ok(res);
  assert.equal(res.level, "fake");
  const targets = new Map(res.findings.map((f) => [f.text, f.targetCard]));
  assert.equal(targets.get("{title}：{detail}"), "anticheat");
  assert.equal(targets.get("隐藏注入约 {n} token"), "injection");
  assert.equal(targets.get("Token 计量明显膨胀（输入 {inPct} / 输出 {outPct}，暂不计分）"), "token_inflation");
  assert.equal(targets.get("{n} 项请求失败，按 0 分计入"), "probe-timeline");

  const tamperedMeta = antiCheatCodeMeta("fp_dynamic_trap_tampered");
  const spliceMeta = antiCheatCodeMeta("fp_dynamic_trap_splice");
  assert.equal(tamperedMeta?.tier, "B");
  assert.equal(spliceMeta?.tier, "B");
  assert.ok(tamperedMeta?.tip && spliceMeta?.tip);

  const chips = channelChips({
    thinking: { aws_b: true, sig_fresh: true },
    claude_deep: {
      note: "",
      checks: [
        { name: "signature_fresh", title: "现签 / 复签", pass: true },
        { name: "injection", title: "行为注入", pass: false, detail: "ccmax" },
      ],
    },
  });
  for (const chip of chips) {
    const tip = channelChipTip("claude", chip.key);
    assert.ok(tip && tip.length > 0, `Missing tooltip on chip ${chip.key}`);
  }
});

test("new Tier-B anti-cheat codes and unattributed_reasoning translate cleanly across all 6 locales with zero CJK leaks in en/ru", () => {
  const { translate } = appRequire("@/lib/i18n");
  const { translateError } = appRequire("@/lib/error-i18n");

  const tamperedDetail =
    "2 次带动态锚点规则的 1..355 挑战失败且出现锚点置首/置尾/严重错位或未反转抓取特征（trap-1(锚点XNWH,锚点置首(前0/后286))、trap-2(锚点RMZK,原序未反转命中KZMR)），确认为针对动态陷阱的正则劫持或篡改。";
  const spliceDetail =
    "动态锚点边界前后检测到独立数字流拼接碰撞（trap-1(锚点QMVK,preInPost=88%,hpInTp=4%,gap=0.84,postDup=1.0%)[首行换行断层]），确认为先放行锚点前缀再拼入伪造数字流的混合劫持。";
  const ignoredNewDetail =
    "2 次带动态锚点规则的 1..355 挑战均返回 ≥150 个整数但未遵守动态标记规则（trap-1(锚点ABCD/220个数)），确认为静态题库回放或请求劫持。";

  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const detail of [tamperedDetail, spliceDetail, ignoredNewDetail]) {
      const out = translateError(detail, tr);
      assert.ok(out && out !== detail, `Expected ${lang} translation for anti-cheat detail`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `CJK leaked in ${lang}: ${out}`);
      }
    }
    for (const toolName of ["submit_shard_weights", "report_node_weights", "record_bucket_samples", "upload_queue_priorities"]) {
      const toolDetail = `[1..355] 思维链声明调用 ${toolName} 工具，但输出正文工具块被抹除（tools=0）并替换为 180 个逗号裸整数，确认为语义劫持`;
      const out = translateError(toolDetail, tr);
      assert.ok(out.includes(toolName), `Expected tool name ${toolName} in ${lang}: ${out}`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `CJK leaked for tool ${toolName} in ${lang}: ${out}`);
      }
    }
  }

  for (const lang of ["en", "ru"]) {
    const HintMock = loadWithLang("../components/Hint.tsx", lang);
    const ScoreHeroMock = loadWithLang("../components/ScoreHero.tsx", lang, {
      "@/components/Hint": HintMock,
    });
    const ConvMock = loadWithLang("../components/ConversationPanel.tsx", lang);
    const ResultCards = loadWithLang("../components/ResultCards.tsx", lang, {
      "@/components/ScoreHero": ScoreHeroMock,
      "@/components/ConversationPanel": ConvMock,
      "@/components/Hint": HintMock,
    }).default;
    const html = renderToStaticMarkup(
      React.createElement(ResultCards, {
        model: "claude-opus-5-5",
        loading: false,
        verdict: {
          total: {
            score: 70,
            max: 100,
            reason: "",
            parts: [{ key: "fingerprint", label: "模型指纹归因", applicable: true, known: true, coefficient: 30, contribution: 0 }],
          },
          anticheat: {
            detected: true,
            confirmed_count: 2,
            penalized_parts: ["fingerprint"],
            signals: [
              {
                code: "fp_dynamic_trap_tampered",
                section: "fingerprint",
                severity: "confirmed",
                title: "数字指纹动态锚点遭篡改或错位",
                detail: tamperedDetail,
              },
              {
                code: "fp_dynamic_trap_splice",
                section: "fingerprint",
                severity: "confirmed",
                title: "数字指纹动态陷阱流拼接劫持",
                detail: spliceDetail,
              },
            ],
          },
          token_inflation: {
            method: "multiturn_conservation_v2",
            status: "unattributed_reasoning",
            echo_status: "unattributed_reasoning",
            payload_status: "normal",
            payload_input_inflation_pct: 1.2,
            reason: "unattributed",
            rounds: [],
          },
        },
      }),
    );
    assert.match(html, /data-ac-code="fp_dynamic_trap_tampered"/);
    assert.match(html, /data-ac-code="fp_dynamic_trap_splice"/);
    assert.match(html, /class="ac-tier is-pill" data-tier="B"/);
    // unattributed_reasoning renders neutral (muted), never bad/error
    assert.match(html, /id="card-token_inflation"[\s\S]*?<strong class="muted">/);
    const visible = html.replace(/<pre>[\s\S]*?<\/pre>/g, "");
    assert.doesNotMatch(visible, /[\u4e00-\u9fff]/, `CJK leaked in ${lang} rendered report`);
  }
});

test("retryDetect is exported, ProbeTimeline uses updated active copy, and SiteOverview/Docs align on 30d + fast + pelican", () => {
  const api = appRequire("@/lib/api");
  assert.equal(typeof api.retryDetect, "function");

  for (const lang of ["zh", "en", "zh-Hant", "ja", "ko", "ru"]) {
    const ProbeTimeline = loadWithLang("../components/ProbeTimeline.tsx", lang).default;
    const html = renderToStaticMarkup(
      React.createElement(ProbeTimeline, {
        status: "running",
        probes: [{ id: "fp", name: "模型指纹归因", status: "running", ms: 0 }],
      }),
    );
    assert.match(html, /id="probe-timeline"/);
    assert.doesNotMatch(html, /Job 已创建/);
    if (lang === "en" || lang === "ru") {
      assert.doesNotMatch(html, /[\u4e00-\u9fff]/);
    }
  }

  const SiteOverview = loadWithLang("../components/SiteOverview.tsx", "en", {
    "next/link": {
      __esModule: true,
      default: ({ href, children, ...rest }) => React.createElement("a", { href, ...rest }, children),
    },
  }).default;
  const overviewHtml = renderToStaticMarkup(React.createElement(SiteOverview));
  assert.match(overviewHtml, /30 days/);
  assert.doesNotMatch(overviewHtml, /24 hours/);

  const DocsPage = loadWithLang("../app/docs/page.tsx", "zh").default;
  const docsHtml = renderToStaticMarkup(React.createElement(DocsPage));
  assert.match(docsHtml, /&quot;preset&quot;: &quot;fast&quot;/);
  const docsSrc = fs.readFileSync(path.join(__dirname, "../app/docs/page.tsx"), "utf8");
  assert.match(docsSrc, /\["pelican",\s*"鹈鹕骑车画图"\]/);
  const docsLayoutSrc = fs.readFileSync(path.join(__dirname, "../app/docs/layout.tsx"), "utf8");
  assert.match(docsLayoutSrc, /14 个检测板块/);
  assert.match(docsLayoutSrc, /30 天/);
  assert.doesNotMatch(docsLayoutSrc, /24 小时|12 个检测板块/);
});

test("RetryFailedBar.tsx and all touched files have complete 6-locale i18n coverage with zero CJK leaks in en/ru", () => {
  const { rows } = appRequire("@/lib/i18n-rows");
  const map = new Map();
  for (const row of rows) map.set(row[0], row);

  const files = [
    "components/RetryFailedBar.tsx",
    "components/SiteOverview.tsx",
    "components/ModelPicker.tsx",
    "components/ScoreHero.tsx",
    "components/ProbeTimeline.tsx",
    "components/ReportShare.tsx",
    "app/page.tsx",
    "app/history/page.tsx",
  ];
  for (const rel of files) {
    const src = fs.readFileSync(path.join(__dirname, "..", rel), "utf8");
    for (const match of src.matchAll(/\b(?:t|tr)\(\s*"([^"]+)"/g)) {
      const key = match[1];
      const row = map.get(key);
      assert.ok(row, `Missing i18n row for "${key}" in ${rel}`);
      assert.equal(row.length, 6, `Row length != 6 for "${key}"`);
      assert.doesNotMatch(row[1], /[\u4e00-\u9fff]/, `CJK in en column for "${key}": ${row[1]}`);
      assert.doesNotMatch(row[5], /[\u4e00-\u9fff]/, `CJK in ru column for "${key}": ${row[5]}`);
    }
  }
});
