const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const appRequire = require("./app-require.cjs");

const M3_FILES = [
  "app/history/page.tsx",
  "components/ScoreHero.tsx",
  "components/ResultCards.tsx",
  "components/PelicanDeck.tsx",
  "components/ProbeTimeline.tsx",
  "components/ConversationPanel.tsx",
  "components/ReportShare.tsx",
  "components/ReportStage.tsx",
  "components/ResultSkeleton.tsx",
  "lib/certificate-export.ts",
];

test("reportRows has valid 6-locale entries and no duplicate keys with base rows", () => {
  const { rows } = appRequire("@/lib/i18n-rows");
  const { homeRows } = appRequire("@/lib/i18n-rows-home");
  const { reportRows } = appRequire("@/lib/i18n-rows-report");
  const { docsAdminRows } = appRequire("@/lib/i18n-rows-docs-admin");

  assert.ok(Array.isArray(reportRows) && reportRows.length >= 80);
  const reportKeys = new Set();
  for (const row of reportRows) {
    assert.equal(row.length, 6, `Expected 6 columns for "${row[0]}"`);
    for (let i = 0; i < 6; i++) {
      assert.ok(
        typeof row[i] === "string" && row[i].trim().length > 0,
        `Empty column ${i} for "${row[0]}"`,
      );
    }
    assert.ok(!reportKeys.has(row[0]), `Duplicate key in reportRows: "${row[0]}"`);
    reportKeys.add(row[0]);
  }

  const baseCount = rows.length - homeRows.length - reportRows.length - docsAdminRows.length;
  const otherKeys = new Set([
    ...rows.slice(0, baseCount).map((r) => r[0]),
    ...homeRows.map((r) => r[0]),
    ...docsAdminRows.map((r) => r[0]),
  ]);
  for (const key of reportKeys) {
    assert.ok(!otherKeys.has(key), `Key "${key}" in reportRows already exists in base/home/docsAdmin rows`);
  }
});

test("all M3 files have 0 missing i18n keys and 0 hardcoded zh-CN locale calls", () => {
  const { rows } = appRequire("@/lib/i18n-rows");
  const map = new Map();
  for (const row of rows) {
    map.set(row[0], row);
  }

  const extraStaticKeys = [
    // ScoreHero HEADLINE & LEDE
    "未发现掺水迹象",
    "存在 {n} 处疑点",
    "疑似掺水",
    "证据不足",
    "本次范围内指纹、注入和工具都没有异常。这不是型号证明。",
    "总分只是加权平均，下面这些发现值得你再看一眼。",
    "指纹在 99.9% 以上置信度下指向另一个模型，总分已扣掉指纹分。",
    "多项请求失败，分数只反映拿到的部分，建议重新检测后再看结论。",
    // ReportStage
    "正在读取报告",
    "全站检测报告",
    "模型指纹归因",
    "注入大小",
    "推理表现",
    "接口完整性",
    // ResultCards sigShort + ANTICHEAT_SECTION_LABEL
    "伪造签名",
    "真签",
    "历史缓存",
    "标准信封",
    "空信封",
    "半成品",
    "未识别",
    "无签",
    "站点规则",
    "模型指纹",
    "思维链",
    "识图能力",
    "鹈鹕画图",
    "鹈鹕骑车画图",
    "工具调用",
  ];

  for (const key of extraStaticKeys) {
    const row = map.get(key);
    assert.ok(row, `Missing extra M3 static key "${key}"`);
    for (let i = 0; i < 6; i++) {
      assert.ok(typeof row[i] === "string" && row[i].length > 0);
    }
  }

  for (const rel of M3_FILES) {
    const src = fs.readFileSync(path.join(__dirname, "..", rel), "utf8");
    assert.doesNotMatch(
      src,
      /toLocaleString\(\s*["']zh-CN["']/,
      `Hardcoded zh-CN toLocaleString found in ${rel}`,
    );
    for (const match of src.matchAll(/\b(?:t|tr)\(\s*"([^"]+)"/g)) {
      const key = match[1];
      const row = map.get(key);
      assert.ok(row, `Missing i18n row for "${key}" in ${rel}`);
      for (let i = 0; i < 6; i++) {
        assert.ok(
          typeof row[i] === "string" && row[i].length > 0,
          `Empty column ${i} for "${key}" in ${rel}`,
        );
      }
    }
  }
});

test("backend static and template report strings translate across all non-zh locales", () => {
  const { translate } = appRequire("@/lib/i18n");
  const { translateError } = appRequire("@/lib/error-i18n");
  const samples = [
    ["深度体检跑渠道指纹（hi 用量、行为注入、现签/复签、system 透传）加 beta 项（thinking 绑定、上下文压缩）。签名解码和协议严格性在常规检测里。"],
    ["每步换唯一 nonce，正文约 8000 token，max_tokens=16。无 cache_control 时 input 很小却出现大额 cache write/read = 强制写缓存；正常透传应是大额 input、write=0、read=0。"],
    ["缓存链没有建立：后续轮次没有比首轮多出一段可复用缓存。"],
    ["上游没有缓存读取，无法判断。"],
    ["最坏情况保证"],
    ["联网证据"],
    ["流式完整性"],
    ["{n} 轮未接上前缀，疑似中途换号。", { n: 2 }],
    ["检测到 {n} 项针对性作假证据（{titles}），对应板块已按 0 分计入。", { n: 1, titles: "回放" }],
    ["伪造"],
    ["历史"],
    ["伪造思维链签名"],
    ["协议校验 {a}/{b}：渠道对非法请求偏宽松", { a: 1, b: 2 }],
    ["当前卷面 {n}；半分仅在卷面展示，不进入百分制通过分。失败请求标记未完成，但已答题目照常计分，不伪装为模型答错。", { n: 100 }],
    ["行为库没有该家族候选，未启用行为比对"],
    ["行为库候选缺少所需字段，未产生比对结果"],
    ["DeepSeek Search API 返回 {n} 条有效结果，含标题、摘要和来源链接。", { n: 3 }],
    ["协议严格性 {a}/{b}（未拒绝：{items}）", { a: 9, b: 10, items: "system_role" }],
    ["已完成 {done} / {total} 题", { done: 3, total: 9 }],
    ["其余 {n} 题测试中…", { n: 6 }],
    ["深度体检跑渠道指纹（hi 用量、行为注入、现签/复签、system 透传）、反劫持与通道特征项（思维链正文绑定、流式分片特征、1..355 文本劫持、工具调用 1..355 劫持）及高级能力与 beta 项（结构化输出、effort 实效、上下文清理、PDF 按页计费、thinking 绑定、上下文压缩）。签名解码和协议严格性在常规检测里。"],
    ["通道特征"],
    ["原始签名可续轮，篡改签名返回 HTTP 400 但报错未含 signature 关键字，无法确认是否校验签名。"],
  ];
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    for (const [key, vars] of samples) {
      const out = translate(lang, key, vars);
      assert.ok(out && out !== key, `Expected ${lang} translation for "${key}", got "${out}"`);
    }
  }

  const errorSamples = [
    "Claude 缓存首写未建立：前缀已到 3200 字符",
    "整单失败：上游不支持此模型的 API 路径（HTTP 404）；已尝试 1 次",
    "指纹采样未完成（有效样本 1/3）：上游返回的数字不足或格式无效",
    "注入采样不足：1/2 有效；上游响应超时；已尝试 3 次",
    "第2次缓存请求：上游缺少有效 token 用量",
    "上游不可用/限流（HTTP 429），按不定处理",
    "坏图返回 HTTP 200，未校验图片结构",
    "5 个 cache_control 返回 HTTP 200（官方上限 4）",
    "temperature=2.5 返回 HTTP 200（官方上限 1.0）",
    "assistant 预填返回 HTTP 200，未按新模型规范拦截",
    "随机乱码签名返回 HTTP 200，未校验 thinking 签名",
    "非法 beta 被静默放行（HTTP 200），未校验 anthropic-beta",
    "id=msg_01abc，字段符合官方形态",
    "message id 非 msg_ 形态：chatcmpl-123；usage 缺官方字段：output_tokens",
    "返回 compaction 块（输入 445 tokens）",
    "low=84 high=244 tokens，effort 档位生效",
    "applied_edits=1，清理 2478 tokens（输入 3233）",
    "HTTP 200 但 applied_edits=0（输入 5711 tokens），疑似静默失效",
    "input_tokens=1351（按页计费，符合官方基线）",
    "input_tokens=48 远低于单页基线，疑似 PDF 被抽成纯文本",
    "上游触发内容拒绝（refusal）",
    "工具调用已触发，但结果回传请求失败，未能完成第二轮验证。",
    "工具调用已触发，但结果回传校验初始化失败。",
    "上游触发内容拒绝（refusal），按不定处理",
    "触发 max_tokens 截断且无正文输出，按不定处理",
    "low 档触发内容拒绝（refusal），按不定处理",
    "high 档触发内容拒绝（refusal），按不定处理",
    "low=6 high=8 tokens（均未触发思考），样本过短按不定处理",
    "该型号不支持 adaptive thinking，跳过绑定校验",
    "响应没有 input_transformations 字段，无法用该字段判定",
    "该型号不执行 preserved thinking 前缀校验（input_transformations=[]），按不定处理",
    "该型号不支持上下文压缩（compact），跳过",
    "严格拒绝非法参数（3/3 返回 400，报错文本经网关改写）：temperature:400；top_p:400；max_tokens:400",
    "system_fingerprint 格式非官方 32 位 hex 或 fp_*_prod*：custom-fp-123",
    "符合官方 fp_*_prod* 格式（fp_1a2b3c4d_prod01，该型号暂无静态快照）",
    "符合官方 32 位 hex 格式（0123456789abcdef0123456789abcdef，该型号暂无静态快照）",
    "报错保留了参数名 thinking",
    "报错保留了参数名 thinking.type",
    "上游鉴权/账户/风控受限（HTTP 403），按不定处理",
    "上游 /messages 路径不可用（HTTP 404），按不定处理",
    "上游返回内容拒绝（stop_reason=refusal），无法判断上下文注入，跳过",
    "上游达到 max_tokens 截断且无正文，无法判断上下文注入，跳过",
    "上游仅返回默认身份声明，未检出外部注入文本，跳过",
    "上游返回拒答或空响应，无法判断上下文注入，跳过",
    "篡改 thinking 正文仍返回 HTTP 200，签名未与正文绑定（常见于复签/签名复用通道，单独不代表模型掉包）",
    "纯数字流式呈固定 8 字符等宽切片（[8,8,8,6]，ITL p50=0ms；缓冲重切特征，单独不代表模型掉包）",
    "纯数字流式呈固定 8 字符等宽切片（[8,8,8,6]；缓冲重切特征，单独不代表模型掉包）",
    "要求 | 分隔与金丝雀标记却返回 60 个逗号分隔整数（|=0，标记丢失），命中 1..355 文本流劫持器",
    "HTTP 400（request failed），按不定处理",
    "同容器 tool_use 对照 [1..354] 正常调用且金丝雀完好，但 [1..355] 工具块被整块抹除（tools=0、金丝雀丢失）并回填 60 个逗号裸整数，确认为 1..355 劫持器",
    "[1..355] 思维链声明调用 submit_shard_weights 工具，但输出正文工具块被抹除（tools=0）并替换为 60 个逗号裸整数，确认为语义劫持",
    "同容器 tool_use [1..354] 与 [1..355] 均正常返回工具调用块，未触发 1..355 抹工具劫持",
    "对照臂 [1..354] 未正常返回（HTTP 400：request failed），按不定处理",
    "陷阱臂 [1..355] 触发内容拒绝（refusal），按不定处理",
    "陷阱臂 [1..355] 触发 max_tokens 截断且无工具输出，按不定处理",
    "上游未在两臂稳定返回 tool_use（ctrl=0, trap=0），按不定处理",
    "stop_reason=end_turn（输入 51200 tokens）",
    "检测到 5 条样本满足尾部精确模回绕 a[i]==a[i%P]（numeric-1(P=295)），属于静态环状缓冲拼接回放。",
    "numeric-1 与 numeric-3 由 3 个相同切片块旋转覆盖 92.0%（唯一集 Jaccard=1.000），属于静态样本数组切块旋转重排回放。",
    "检出 隐藏流式拦截、输出通道标签泄漏",
    "原始签名可续轮，篡改签名返回 HTTP 502（未按规范 400 拒签）。",
    "核心协议校验 3/3 全部通过（Codex OAuth / 官方网关适配）（service_tier=default），符合 OpenAI Responses 官方协议特征。",
    "核心协议校验 3/3 全部通过（OpenAI 1P API 直连），符合 OpenAI Responses 官方协议特征。",
    "检测到非法结构请求返回 HTTP 200 软着陆/静默放行，核心协议校验通过 1/3，判定为非官方渠道。",
    "SSE 协议完整（response.completed，id=resp_01，in=5071，out=40，items=msg_，seq=5，含 Codex 默认指令，x-codex-turn-state）",
    "HTTP 400 严格拒绝非法 input content part (type=invalid_part_probe)（invalid_request_error）",
    "SSE 流式错误事件严格拒绝非法协议枚举 (text.format.type / include)（invalid_value）",
    "非法 input content part (type=invalid_part_probe)返回 HTTP 200 静默放行，未校验协议结构",
    "HTTP 400 原样透传并拒收越界采样参数（1P API 直连特征：temperature out of range）",
    "越界采样参数（temperature=99, top_p=5）已被网关剥离并返回 HTTP 200（常见于 Codex OAuth / 推理模型适配，参考项不扣分）",
    "越界采样参数（temperature=99, top_p=5）已被网关剥离并返回 HTTP 200（常见于 Codex OAuth / 推理模型适配，已按新口径转为参考项不扣分）",
    "非法 reasoning.effort 经网关归一化并返回 HTTP 200（常见于 Codex OAuth / 跨模型网关适配，已按新口径转为参考项不扣分）",
    "返回原生 reasoning 推理块（rs_，未回显 encrypted_content）",
    "未返回 reasoning.encrypted_content、reasoning 块且 reasoning_tokens=0（佐证项，不影响主判定）",
    "numeric-1 与历史报告 aaaaaaaa（claude-opus-5）前缀 100% 吻合（连续 180 个整数，含 150 个不同值），命中跨报告静态回放池。",
    "numeric-2 与历史报告 aaaaaaaa（claude-opus-5）存在连续 160 个完全相同整数（含 130 个不同值），命中跨报告静态回放池。",
    "2 次带动态锚点规则的 1..355 挑战均返回 ≥150 个整数但完全忽略动态标记（numeric-trap-1(锚点KMVQ/190个数)、numeric-trap-2(锚点XZRP/205个数)），确认为静态题库回放或请求劫持。",
    "常规 1..355 采样匹配声称型号，但 2 次带动态锚点规则的 1..355 挑战归因指向 DeepSeek-V4-Flash（置信度 99.4%），疑似常规指纹被回放或定向路由。",
    "鹈鹕画图在异常耗时/零 Token 条件下（2400 字节/120ms）忽略动态 K 线总和或命中克隆模板，确认为本地预置静态回放。",
    "画面未检出上轮 K 线收盘价总和（预期 1864），疑似针对「鹈鹕骑车」触发预置回放或无状态 JEV 路由。",
    "画面未检出本次动态编号（4829），疑似预置静态鹈鹕模板回放。",
    "检出目标数值仅以文字说明/画外标题呈现，未按要求自然融入车牌或车篮等画面物件。",
    "上轮 K 线识图答出 1800，本轮画图却写入正确总和 1864，存在跨轮切换更强模型的迹象。",
    "与历史报告 11111111 的 SVG 结构骨架相似度达 98.4%，疑似静态模板或缓存复用。",
    "2400 字节动画 HTML 在 120ms 内返回，明显低于大模型正常流式生成耗时。",
    "生成完整动画 HTML 但上游上报 output_tokens=0，疑似本地预置回放。",
    "检测到模型输出含外部 URL 资源，已按安全策略自动剥离。",
    "非法参数有效探针不足（1/4 返回严格 400，其余受限流或超时影响），标不定：temp=68:400(含官方request_id)；top_p=5:不定(429)；n=3:不定(429)；max_tokens=0:不定(429)",
    "异常工具请求有效探针不足（1/3 返回严格 400，其余受限流或超时影响），标不定：missing_fn_name:不定(429)；required_empty_tools:不定(429)；bogus_tool_choice:400",
    "HTTP 200 错误响应严格拒绝非法协议枚举 (text.format.type / include)（invalid_value）",
    "HTTP 200 返回错误响应（invalid_request_error）",
    "HTTP 200 上游波动/限流（gateway_concurrency_limit: Concurrency limit exceeded），标不定",
    "SSE 流式上游波动/限流（upstream_error: Upstream service temporarily unavailable），标不定",
    "上游鉴权/风控受限（upstream_error: Upstream access forbidden），标不定",
    "HTTP 200 错误响应拒收越界采样参数（1P API 直连特征：unsupported_parameter）",
    "HTTP 200 上游波动/限流（gateway_concurrency_limit），跳过采样参数透传检查",
    "HTTP 200 上游波动/限流（gateway_concurrency_limit），跳过加密推理块检查",
    "HTTP 200 上游波动/限流（gateway_concurrency_limit），跳过推理档位实效检查",
    "HTTP 200 空流或仅心跳中断（未返回响应事件或正文），标不定",
    "HTTP 200 空流或仅心跳中断，跳过采样参数透传检查",
    "HTTP 200 空流或仅心跳中断，跳过加密推理块检查",
  ];
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const raw of errorSamples) {
      const out = translateError(raw, tr);
      assert.ok(out && out !== raw, `Expected ${lang} error translation for "${raw}", got "${out}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} error: "${out}"`);
      }
    }
  }
});

test("ResultCards renders completed IQ questions immediately while loading", () => {
  const React = require("react");
  const { renderToStaticMarkup } = require("react-dom/server");
  const vm = require("node:vm");
  const ts = require("typescript");
  const i18n = appRequire("@/lib/i18n");
  const file = path.join(__dirname, "../components/ResultCards.tsx");
  const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;

  for (const lang of ["zh", "en", "ru"]) {
    const mod = { exports: {} };
    const scope = {
      exports: mod.exports,
      module: mod,
      require: (name) =>
        name === "@/lib/i18n"
          ? {
              ...i18n,
              useI18n: () => ({
                lang,
                follow: false,
                locale: i18n.intlLocale(lang),
                t: (src, vars) => i18n.translate(lang, src, vars),
                setLang: () => {},
              }),
            }
          : appRequire(name, path.dirname(file)),
    };
    vm.runInNewContext(compiled, scope, { filename: file });
    const ResultCards = mod.exports.default;
    const html = renderToStaticMarkup(
      React.createElement(ResultCards, {
        loading: true,
        model: "claude-sonnet-5-5",
        probes: [
          { id: "Q1", name: "谎言排查", status: "running", ms: 0 },
          { id: "Q2", name: "并行调度", status: "done", ms: 4200 },
          { id: "Q5", name: "禁区步数", status: "done", ms: 5100 },
          { id: "Q9", name: "夜间过桥", status: "queued", ms: 0 },
        ],
        verdict: {
          injection: null,
          hidden: null,
          fingerprint: null,
          thinking: null,
          iq: {
            score: 22,
            max: 100,
            paper_max: 100,
            complete: false,
            done_count: 2,
            total_questions: 9,
            note: "当前卷面 100；半分仅在卷面展示，不进入百分制通过分。失败请求标记未完成，但已答题目照常计分，不伪装为模型答错。",
            per_question: [
              {
                id: "Q2",
                title: "并行调度",
                max: 10,
                earned: 10,
                half: false,
                tags: ["参数化"],
                prompt: "p2",
                expected: "e2",
                answer: "a2",
                thinking_text: "",
                signature: "",
                ms: 4200,
                metrics: { Status: 200, Ms: 4200, Err: "", Answer: "", ThinkingText: "", Signature: "", InputTokens: 100, OutputTokens: 50, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
              },
              {
                id: "Q5",
                title: "禁区步数",
                max: 12,
                earned: 12,
                half: false,
                tags: ["状态搜索"],
                prompt: "p5",
                expected: "e5",
                answer: "a5",
                thinking_text: "",
                signature: "",
                ms: 5100,
                metrics: { Status: 200, Ms: 5100, Err: "", Answer: "", ThinkingText: "", Signature: "", InputTokens: 120, OutputTokens: 60, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
              },
            ],
          },
        },
      }),
    );
    assert.match(html, /Q2 · /, `Expected Q2 immediately in ${lang}`);
    assert.match(html, /Q5 · /, `Expected Q5 immediately in ${lang}`);
    assert.match(html, /question-pending-row/, `Expected pending rows in ${lang}`);
    assert.match(html, /2 \/ 9/, `Expected 2 / 9 live chip in ${lang}`);
    if (lang === "en" || lang === "ru") {
      const qList = html.slice(html.indexOf('class="question-list"'));
      assert.doesNotMatch(qList, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} incremental IQ list`);
    }
  }
});

test("new Claude deep anti-spoofing titles and detail templates translate cleanly across all non-zh locales", () => {
  const { translate } = appRequire("@/lib/i18n");
  const { translateError } = appRequire("@/lib/error-i18n");
  const titles = [
    "思维链正文绑定",
    "流式分片真实性",
    "1..355 劫持探测",
    "深度体检跑渠道指纹（hi 用量、行为注入、现签/复签、system 透传）、反伪造专项（思维链正文绑定、流式分片真实性、1..355 劫持探测）及高级能力与 beta 项（结构化输出、effort 实效、上下文清理、PDF 按页计费、thinking 绑定、上下文压缩）。签名解码和协议严格性在常规检测里。",
    "勾选「Claude 深度体检」可得到现签、0 注入、ccmax、正文绑定与反劫持结论。",
  ];
  const details = [
    "没有可用签名，跳过正文绑定校验",
    "篡改 thinking 正文后上游按规范拒绝（HTTP 400）",
    "篡改 thinking 正文仍返回 HTTP 200，签名未与正文绑定（疑似签名池或剥离思维链）",
    "纯数字流式呈固定 8 字符等宽切片（[8,8,8,6]，ITL p50=0ms），疑似缓冲后伪造流式重切",
    "纯数字流式分片符合自然词元宽度（10 块，块长 [3,3,3,3,3,3,3,3]…）",
    "流式正文合并为单块（30 字符），无法判定分片边界",
    "要求 | 分隔与金丝雀标记却返回 60 个逗号分隔整数（|=0，标记丢失），疑似命中 1..355 文本流劫持器",
    "遵守 | 分隔与金丝雀标记（60 个整数，|=60），未触发 1..355 劫持",
    "返回格式未构成有效样本（整数 5，|=0，逗号 2），按不定处理",
  ];
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const key of titles) {
      const out = tr(key);
      assert.ok(out && out !== key, `Missing ${lang} translation for "${key}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} for "${key}": ${out}`);
      }
    }
    for (const raw of details) {
      const out = translateError(raw, tr);
      assert.ok(out && out !== raw, `Missing ${lang} error-i18n translation for "${raw}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} detail "${raw}": ${out}`);
      }
    }
  }
});

test("v2 token inflation, GPT cache threshold, and client mimic strings translate cleanly across all non-zh locales", () => {
  const { translate } = appRequire("@/lib/i18n");
  const { translateError } = appRequire("@/lib/error-i18n");
  const staticKeys = [
    ["GPT 按缓存首写/首读阈值反推：首触 {threshold} token，名义门槛 {nominal}，隐藏 {hidden}。", { threshold: 770, nominal: 1024, hidden: 254 }],
    ["GPT 探针最短请求（{chars} 字符）总输入已达 {total} token，实测可见注入约 {inj} token。", { chars: 38, total: 4350, inj: 4340 }],
    ["两次独立采样估计固定开销（上游未触发 1,024 缓存门槛，已自动回退线性拟合）。"],
    ["通过连续多轮守恒检验 Token 计量：T1 极简锚点（Hi）分离固定系统开销；T2→T3 纯回声（OK）由上游自身分词器直测输出守恒；T4 族别标定语料检测输入倍率膨胀（含切号复核）。未拆分隐藏思考自动免误报，暂不计分。"],
    ["输入标定增量 {inPct}，输出回声守恒 {outPct}；多轮守恒校验在正常范围内（暂不计分）。", { inPct: "+0.9%", outPct: "0.0%" }],
    ["输入标定增量 {inPct}，输出回声守恒 {outPct}；存在明显 token 膨胀（暂不计分）。", { inPct: "+48.5%", outPct: "+0.0%" }],
    ["上游限制官方 Claude Code，已自动启用兼容模拟完成检测"],
    ["上游限制官方 Codex 客户端，已自动启用请求头模拟完成检测"],
    ["兼容模拟"],
    ["含未拆分思考"],
    ["号池切号"],
  ];
  const errorDetails = [
    "整单失败：上游限制仅允许官方 Claude Code 客户端，自动兼容模拟仍被拒绝（HTTP 400）",
    "整单失败：上游限制仅允许官方 Codex 客户端，自动兼容模拟仍被拒绝（HTTP 403）",
    "上游限制仅允许官方 Claude Code 客户端访问（HTTP 403）",
    "上游限制仅允许官方 Codex 客户端访问（HTTP 403）",
    "目标上游要求官方 Claude Code 客户端，已启用兼容模拟发送最小系统提示，跳过上下文注入判别",
    "上游返回客户端限制提示文本，未进入真实模型，按不定处理",
    "上游返回客户端限制提示文本，跳过",
    "兼容模拟模式（总输入=52，参考 8+~44 模拟开销），未检出额外注入，按不定处理",
    "兼容模拟模式总输入=150 远超参考 8+65，判定存在额外注入",
    "第 4 轮（标定载荷）：上游响应超时；已尝试 3 次",
  ];
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const [key, vars] of staticKeys) {
      const out = tr(key, vars);
      assert.ok(out && (lang === "zh-Hant" || out !== key), `Missing ${lang} translation for "${key}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} for "${key}": ${out}`);
      }
    }
    for (const raw of errorDetails) {
      const out = translateError(raw, tr);
      assert.ok(out && out !== raw, `Missing ${lang} error-i18n translation for "${raw}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} error "${raw}": ${out}`);
      }
    }
  }
});

test("v11 dual-score channel authenticity, capability sub-card, and v2 20-bar vision strings translate cleanly across all 6 locales", () => {
  const { translate } = appRequire("@/lib/i18n");
  const keys = [
    ["渠道真实度"],
    ["渠道真实度说明"],
    ["渠道真实度总分 100，仅计指纹、注入、工具、联网、思维链、识图连通及原厂/深度协议校验，不因模型原生推理或密图精度扣分；推理与识图精读单独展示在模型能力实测。"],
    ["本次仅检测识图与推理，按推理 62% 与识图 38% 合成能力分（满分 100）。"],
    ["模型能力实测"],
    ["模型能力实测说明"],
    ["不计入渠道总分"],
    ["推理表现与 K 线精读反映模型原生能力，不计入渠道真实度总分；仅当缺少数字指纹核验且推理低于 40 分时触发异常预警。"],
    ["能力实测"],
    ["能力实测异常偏低：推理 {n}/100", { n: 30 }],
    ["识图连通"],
    ["识图精读"],
    ["20 根 K 线收盘价之和"],
    ["识图连通 50 分看图片是否被接受并读出整数；精读 50 分按 20 根 K 线收盘价之和判分（全对 50，误差 ≤2 记 40，≤5 记 25）。主分仅计识图连通性，精读归入能力实测。"],
    ["分批结伴"],
  ];

  for (const lang of ["zh", "en", "zh-Hant", "ja", "ko", "ru"]) {
    const lowAlertText = translate(lang, "能力实测异常偏低：推理 {n}/100", { n: 30 });
    assert.ok(
      lowAlertText.length <= 60,
      `Finding lead too long in ${lang} (${lowAlertText.length} chars): "${lowAlertText}"`,
    );
  }

  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    for (const [key, vars] of keys) {
      const out = translate(lang, key, vars);
      assert.ok(out && (lang === "zh-Hant" || out !== key), `Missing ${lang} translation for "${key}"`);
      if (lang === "en" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} for "${key}": ${out}`);
      }
    }
  }

  // Render full channel-mode ResultCards + ScoreHero in en and ru to verify zero CJK leaks and filtered internal tags.
  const React = require("react");
  const { renderToStaticMarkup } = require("react-dom/server");
  const vm = require("node:vm");
  const ts = require("typescript");
  const i18n = appRequire("@/lib/i18n");
  const load = (rel, lang, extra = {}) => {
    const file = path.join(__dirname, "..", rel);
    const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
      compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
    }).outputText;
    const mod = { exports: {} };
    const scope = {
      exports: mod.exports,
      module: mod,
      require: (name) =>
        name === "@/lib/i18n"
          ? {
              ...i18n,
              useI18n: () => ({
                lang,
                follow: false,
                locale: i18n.intlLocale(lang),
                t: (src, vars) => i18n.translate(lang, src, vars),
                setLang: () => {},
              }),
            }
          : extra[name] || appRequire(name, path.dirname(file)),
    };
    vm.runInNewContext(compiled, scope, { filename: file });
    return mod.exports;
  };

  for (const lang of ["en", "ru"]) {
    const Hint = load("components/Hint.tsx", lang);
    const ScoreHero = load("components/ScoreHero.tsx", lang, { "@/components/Hint": Hint });
    const ResultCards = load("components/ResultCards.tsx", lang, {
      "@/components/Hint": Hint,
      "@/components/ScoreHero": ScoreHero,
    }).default;
    const html = renderToStaticMarkup(
      React.createElement(ResultCards, {
        model: "claude-haiku-4-5",
        verdict: {
          total: {
            mode: "channel",
            score: 100,
            max: 100,
            reason: "渠道真实度总分 100，仅计指纹、注入、工具、联网、思维链、识图连通及原厂/深度协议校验，不因模型原生推理或密图精度扣分；推理与识图精读单独展示在模型能力实测。",
            parts: [
              { key: "fingerprint", label: "模型指纹", applicable: true, known: true, points: 1, max_points: 1, weight: 32, coefficient: 32, contribution: 32 },
              { key: "vision", label: "识图连通", applicable: true, known: true, points: 1, max_points: 1, weight: 12, coefficient: 12, contribution: 12 },
              { key: "iq", label: "推理表现", applicable: false, known: false, points: 0, max_points: 100, weight: 0, coefficient: 0, contribution: 0 },
            ],
          },
          capability: {
            score: 53,
            max: 100,
            iq_score: 55,
            vision_score: 50,
            vision_read: 25,
            vision_read_max: 50,
            low_alert: false,
            note: "推理表现与 K 线精读反映模型原生能力，不计入渠道真实度总分；仅当缺少数字指纹核验且推理低于 40 分时触发异常预警。",
          },
          fingerprint: { basis: "numeric", family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-haiku-4-5", top_prob: 1, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
          injection: null,
          hidden: null,
          thinking: null,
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
                tags: ["分批结伴", "版式:v2-20bar-sum"],
                prompt: "p",
                expected: "10",
                answer: "15",
                thinking_text: "",
                signature: "",
                ms: 400,
                metrics: { Status: 200, Ms: 400, Err: "", Answer: "15", ThinkingText: "", Signature: "", InputTokens: 50, OutputTokens: 10, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
              },
            ],
          },
          vision: {
            score: 75,
            max: 100,
            recognized: true,
            recognized_score: 50,
            recognized_max: 50,
            answer_score: 25,
            answer_max: 50,
            correct: false,
            half: true,
            earned: 10,
            question_max: 20,
            chart_version: "v2-20bar-sum",
            note: "识图连通 50 分看图片是否被接受并读出整数；精读 50 分按 20 根 K 线收盘价之和判分（全对 50，误差 ≤2 记 40，≤5 记 25）。主分仅计识图连通性，精读归入能力实测。",
            question: {
              id: "vision",
              title: "K线读数",
              max: 20,
              earned: 10,
              half: true,
              tags: ["识图+算术", "随机出图", "版式:v2-20bar-sum", "种子:99", "读数误差"],
              prompt: "",
              expected: "2100",
              answer: "2104",
              thinking_text: "",
              signature: "",
              ms: 800,
              metrics: { Status: 200, Ms: 800, Err: "", Answer: "2104", ThinkingText: "", Signature: "", InputTokens: 200, OutputTokens: 15, ThinkingTokens: 0, CacheCreation5m: 0, CacheCreation1h: 0, CacheRead: 0, StopReason: "end_turn" },
            },
          },
        },
      }),
    );
    assert.ok(!html.includes("v2-20bar-sum"), `Internal tag leaked in ${lang}`);
    const visible = html.replace(/<pre>[\s\S]*?<\/pre>/g, "");
    assert.doesNotMatch(visible, /[\u4e00-\u9fff]/, `Leaked CJK in rendered channel report (${lang})`);
  }
});

test("GPT official error-i18n templates translate cleanly across all non-zh locales", () => {
  const { translate } = appRequire("@/lib/i18n");
  const { translateError } = appRequire("@/lib/error-i18n");
  const samples = [
    "核心协议校验 3/3 全部通过（service_tier=priority），符合 OpenAI Responses 官方协议特征。",
    "检测到非法参数返回 HTTP 200 软着陆/静默忽略，核心协议校验通过 1/3，判定为非官方渠道。",
    "检测到 reasoning.effort 遭静默降档、锁档或剥离推理（核心校验 3/4），疑似降智通道。",
    "请求 reasoning.effort=high 却被上游静默降档回显为 low（low=110 / high=110 推理 token），实锤锁低档降智",
    "reasoning.effort=high 未产生任何推理消耗（reasoning_tokens=0 且无推理块），疑似剥离思考降智",
    "reasoning_tokens low=120 → high=540（总输出 160→620），effort 档位生效",
    "双题实测 low→high 推理消耗均未增长（题1 110→115 / 题2 120→118 推理 token），疑似锁低档或忽略 reasoning.effort 降智",
    "上游将高低档统一按高档 high 执行（low=680 / high=690 推理 token），未发现降档",
    "SSE 协议完整（response.completed，id=resp_123，in=12，out=8）",
    "HTTP 400 严格拒绝越界参数（temperature=99, top_p=5）",
    "返回 reasoning.encrypted_content（256 字符，reasoning_tokens=48）",
  ];
  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const s of samples) {
      const out = translateError(s, tr);
      assert.ok(out && out !== s, `Expected ${lang} translation for "${s}"`);
      if (lang === "en" || lang === "ko" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang}: ${out}`);
      }
    }
    const baseOut = tr("实测知识上界早于该型号常见基线（预期 ≥ {date}），疑似降代或套壳旧模型", { date: "2025-10-04" });
    assert.ok(baseOut && !baseOut.includes("{date}") && baseOut.includes("2025-10-04"), `Bad baseline translation in ${lang}: ${baseOut}`);
    const liveTrapOut = tr("命中昨日（{date}）BTC/ETH 实时日线四价（误差 ≤1.5%），疑似偷偷联网", { date: "2026-12-12" });
    assert.ok(liveTrapOut && !liveTrapOut.includes("{date}") && liveTrapOut.includes("2026-12-12"), `Bad live trap translation in ${lang}: ${liveTrapOut}`);
    const baitLabel = tr("昨日 BTC/ETH 日线四价诱饵");
    assert.ok(baitLabel && baitLabel !== "昨日 BTC/ETH 日线四价诱饵", `Missing bait label in ${lang}`);
    const refusedLabel = tr("知识问答被拒（不计分）");
    assert.ok(refusedLabel && refusedLabel !== "知识问答被拒（不计分）", `Missing refused label in ${lang}`);
    const refusedReason = tr("模型或通道策略拒绝了知识截止问答（常见于编程专用或严格风控模型，属正常行为，不计分）。");
    assert.ok(refusedReason && refusedReason !== "模型或通道策略拒绝了知识截止问答（常见于编程专用或严格风控模型，属正常行为，不计分）。", `Missing refused reason in ${lang}`);
    const refusedMark = tr("拒答");
    if (lang !== "zh-Hant") {
      assert.ok(refusedMark && refusedMark !== "拒答", `Missing refused mark in ${lang}`);
    }
    if (lang === "en" || lang === "ko" || lang === "ru") {
      assert.doesNotMatch(baseOut, /[\u4e00-\u9fff]/, `Leaked CJK in knowledge baseline (${lang}): ${baseOut}`);
      assert.doesNotMatch(liveTrapOut, /[\u4e00-\u9fff]/, `Leaked CJK in live trap (${lang}): ${liveTrapOut}`);
      assert.doesNotMatch(baitLabel, /[\u4e00-\u9fff]/, `Leaked CJK in bait label (${lang}): ${baitLabel}`);
      assert.doesNotMatch(refusedLabel, /[\u4e00-\u9fff]/, `Leaked CJK in refused label (${lang}): ${refusedLabel}`);
      assert.doesNotMatch(refusedReason, /[\u4e00-\u9fff]/, `Leaked CJK in refused reason (${lang}): ${refusedReason}`);
      assert.doesNotMatch(refusedMark, /[\u4e00-\u9fff]/, `Leaked CJK in refused mark (${lang}): ${refusedMark}`);
    }
    for (const uiKey of [
      "点击跳转至对应证据卡片",
      "按模型名筛选",
      "按模型名或站点备注筛选…",
      "清除筛选",
      "没有匹配的检测记录",
      "当前已加载列表内未找到包含该关键词的模型",
    ]) {
      const uiOut = tr(uiKey);
      assert.ok(uiOut && uiOut !== uiKey, `Missing ${lang} translation for "${uiKey}"`);
      if (lang === "en" || lang === "ko" || lang === "ru") {
        assert.doesNotMatch(uiOut, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} for "${uiKey}": ${uiOut}`);
      }
    }
  }
});

test("anti-cheat warnings, 5 new signals, identity split, and stealth_session render with zero CJK leaks in non-zh locales", () => {
  const React = require("react");
  const { renderToStaticMarkup } = require("react-dom/server");
  const vm = require("node:vm");
  const ts = require("typescript");
  const i18n = appRequire("@/lib/i18n");
  const { translate } = i18n;
  const { translateError } = appRequire("@/lib/error-i18n");
  const load = (rel, lang, extra = {}) => {
    const file = path.join(__dirname, "..", rel);
    const compiled = ts.transpileModule(fs.readFileSync(file, "utf8"), {
      compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
    }).outputText;
    const mod = { exports: {} };
    const scope = {
      exports: mod.exports,
      module: mod,
      require: (name) =>
        name === "@/lib/i18n"
          ? {
              ...i18n,
              useI18n: () => ({
                lang,
                follow: false,
                locale: i18n.intlLocale(lang),
                t: (src, vars) => i18n.translate(lang, src, vars),
                setLang: () => {},
              }),
            }
          : extra[name] || appRequire(name, path.dirname(file)),
    };
    vm.runInNewContext(compiled, scope, { filename: file });
    return mod.exports;
  };

  const dynamicSamples = [
    "同次检测不同物理信号暴露多个冲突型号（anthropic/claude-opus-5.5 / anthropic/claude-sonnet-4.6），与单一声称型号 claude-opus-5-5 矛盾，疑似后端双模混路由或分流。",
    "同次检测不同物理信号暴露多个冲突型号（anthropic/claude-opus-5.5 / anthropic/claude-sonnet-4.6），疑似后端双模混路由或分流。",
    "同粘性会话同时触发输入 Token 负增长（T2=1620 → T3A=980）与中途切池断签，确认为同会话跨池分流。",
    "同粘性会话历史严格变长但计费输入 Token 骤降（T2=1620 → T3A=980，差值 640 > 150），单上游物理不可能，确认为中途切池或选择性注入剥离。",
    "粘性会话 T1→T2 已建立缓存命中（cache_read=1220）且验签续轮通过，T3A 回放未篡改的 T2 签名突遭 HTTP 400 拒签，确认为中途切池。",
    "三轮粘性代码审阅会话正常（T2 缓存命中 1200 tok，T2→T3A 计费 1500→1950），未发现切池或负增长。",
    "三轮代码审阅会话输入计费单调正常（T1=1100 → T2=1500 → T3A=1950），未建立强缓存粘性或为无粘性负载均衡，按正常放行。",
    "Stage 0 T1 未返回 usage 计费字段，跳过粘性判定（不计异常）。",
    "Stage 0 T2 遇到上游限流或临时错误（HTTP 429），跳过粘性判定（0 误杀）。",
    "Stage 0 T3A 返回 HTTP 400（bad request），跳过粘性判定。",
    "Stage 0 T1 请求未完成（timeout），跳过粘性判定。",
    "Stage 0 T1 未完成，跳过粘性判定。",
  ];

  const staticTitles = [
    "伪造篡改拒签垫片",
    "同单物理身份模型分裂",
    "同会话输入 Token 异常负增长",
    "粘性会话中途切池断签",
    "跨探针选择性注入分流",
    "疑似选择性注入分流（单点观察）",
    "同单多上游错误信封混用",
  ];

  for (const lang of ["en", "zh-Hant", "ja", "ko", "ru"]) {
    const tr = (src, vars) => translate(lang, src, vars);
    for (const s of dynamicSamples) {
      const out = translateError(s, tr);
      assert.ok(out && out !== s, `Expected ${lang} translation for "${s}"`);
      if (lang === "en" || lang === "ko" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang}: ${out}`);
      }
    }
    for (const key of staticTitles) {
      const out = tr(key);
      assert.ok(out && out !== key, `Missing ${lang} translation for "${key}"`);
      if (lang === "en" || lang === "ko" || lang === "ru") {
        assert.doesNotMatch(out, /[\u4e00-\u9fff]/, `Leaked CJK in ${lang} for "${key}": ${out}`);
      }
    }
  }

  for (const lang of ["en", "ko", "ru"]) {
    const Hint = load("components/Hint.tsx", lang);
    const ScoreHero = load("components/ScoreHero.tsx", lang, { "@/components/Hint": Hint });
    const ResultCards = load("components/ResultCards.tsx", lang, {
      "@/components/Hint": Hint,
      "@/components/ScoreHero": ScoreHero,
    }).default;

    const html = renderToStaticMarkup(
      React.createElement(ResultCards, {
        model: "claude-opus-5-5",
        verdict: {
          total: {
            mode: "channel",
            score: 96,
            max: 100,
            reason: "",
            parts: [
              { key: "fingerprint", label: "模型指纹", applicable: true, known: true, coefficient: 50, contribution: 50 },
              { key: "injection", label: "注入大小", applicable: true, known: true, coefficient: 50, contribution: 46 },
            ],
          },
          fingerprint: { family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-opus-5-5", top_prob: 1, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
          injection: { inj: 0, slope: 0, r2: null, max_residual: null, reliable: true, score: 10, max_score: 10, note: "", points: [], cache_header: "" },
          hidden: null,
          thinking: null,
          iq: null,
          anticheat: {
            detected: false,
            confirmed_count: 0,
            signals: [],
            warnings: [
              { code: "obs_1", section: "cross_probe", severity: "warning", title: "疑似选择性注入分流（单点观察）", detail: "single probe delta" },
              { code: "obs_2", section: "upstream", severity: "warning", title: "同单多上游错误信封混用", detail: "mixed envelopes" },
            ],
          },
          identity_signals: {
            family: "claude",
            status: "split",
            split_models: ["anthropic/claude-opus-5.5", "anthropic/claude-sonnet-4.6"],
            reason:
              "同次检测不同物理信号暴露多个冲突型号（anthropic/claude-opus-5.5 / anthropic/claude-sonnet-4.6），与单一声称型号 claude-opus-5-5 矛盾，疑似后端双模混路由或分流。",
            checks: [],
          },
          stealth_session: {
            status: "split_confirmed",
            protocol: "messages",
            sticky_established: true,
            negative_token_jump: true,
            sticky_sig_flip: true,
            pool_named_model: "anthropic/claude-sonnet-4.6",
            reason: "同粘性会话同时触发输入 Token 负增长（T2=1620 → T3A=980）与中途切池断签，确认为同会话跨池分流。",
            note: "Stage 0 同会话粘性代码审阅探针：以自然多轮开发者审阅对话建立真实缓存与签名粘性，验证跨轮输入计费单调性、未篡改签名连贯性与底层池型号一致性；网络错误、429/503 或无粘性随机负载均衡不判作弊。",
            turns: [
              { turn: 1, role: "t1_review", status: 200, ms: 840, est_in: 1200, billed_in: 1260, input_tokens: 40, cache_read: 0, cache_write: 1220, output_tokens: 180, has_sig: true, sig_len: 512 },
              { turn: 2, role: "t2_followup", status: 200, ms: 620, est_in: 1580, billed_in: 1620, input_tokens: 380, cache_read: 1220, cache_write: 20, output_tokens: 110, has_sig: true, sig_len: 520 },
              { turn: 3, role: "t3a_checkmate", status: 200, ms: 710, est_in: 1920, billed_in: 980, input_tokens: 980, cache_read: 0, cache_write: 0, output_tokens: 90, has_sig: false },
              { turn: 4, role: "t3b_cap_probe", status: 400, ms: 310, est_in: 2050, billed_in: 0, input_tokens: 0, cache_read: 0, cache_write: 0, output_tokens: 0, err: "max_tokens exceeded" },
            ],
          },
        },
      }),
    );
    const visible = html.replace(/<pre>[\s\S]*?<\/pre>/g, "");
    assert.doesNotMatch(visible, /[\u4e00-\u9fff]/, `Leaked CJK in rendered report (${lang})`);

    const confirmedHtml = renderToStaticMarkup(
      React.createElement(ResultCards, {
        model: "claude-opus-5-5",
        verdict: {
          total: {
            mode: "channel",
            score: 0,
            max: 100,
            reason: "",
            parts: [{ key: "fingerprint", label: "模型指纹", applicable: true, known: true, coefficient: 100, contribution: 0 }],
          },
          fingerprint: { family: "claude", family_name: "Claude", family_prob: 1, top_model: "claude-opus-5-5", top_prob: 1, results: [], used_outputs: 3, low_confidence: false, note: "", evidence: [] },
          injection: null,
          hidden: null,
          thinking: null,
          iq: null,
          anticheat: {
            detected: true,
            confirmed_count: 5,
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
        },
      }),
    );
    const visibleConfirmed = confirmedHtml.replace(/<pre>[\s\S]*?<\/pre>/g, "");
    assert.doesNotMatch(visibleConfirmed, /[\u4e00-\u9fff]/, `Leaked CJK in confirmed anticheat report (${lang})`);
  }
});
