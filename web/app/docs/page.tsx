"use client";
import Icon from "@/components/Icon";
import { KeyboardEvent as ReactKeyboardEvent, useEffect, useMemo, useRef, useState } from "react";
import { formatLocaleNumber, useI18n } from "@/lib/i18n";

type Param = { name: string; type: string; required: boolean; note: string };
type Resp = { code: string; title: string; note: string; example: string; fields: Param[] };
type SnippetLang = "json" | "curl" | "python" | "node";
type PresetId = "all" | "fast" | "identity" | "inflation" | "iq_vision";
type Item = {
  id: string;
  method?: "GET" | "POST";
  name: string;
  path?: string;
  summary: string;
  paramsLabel?: string;
  params: Param[];
  hasSnippets?: boolean;
  responses: Resp[];
};

type PublicCountState =
  | { status: "loading" }
  | { status: "ready"; value: number }
  | { status: "error" };

const DEFAULT_ORIGIN = "https://chanshui.dev";

const PRESETS: { id: PresetId; label: string; sections: "all" | string[]; preset?: "fast" | "standard" | "deep" }[] = [
  { id: "fast", label: "极速验真", sections: ["fingerprint", "injection", "tools", "thinking", "deepseek_official", "kimi_kvv", "gpt_official"], preset: "fast" },
  { id: "all", label: "全量检测", sections: "all" },
  { id: "identity", label: "指纹 + 注入", sections: ["fingerprint", "injection"] },
  { id: "inflation", label: "仅 Token 膨胀", sections: ["token_inflation"] },
  { id: "iq_vision", label: "仅识图与推理", sections: ["iq", "vision"] },
];

const SECTION_META: Record<string, { badge: "scored" | "ability" | "unscored" | "claude" | "deepseek" | "kimi" | "gpt"; desc: string }> = {
  fingerprint: { badge: "scored", desc: "数字或行为基线比对，99.9% 以上确认异型才扣分" },
  injection: { badge: "scored", desc: "估算隐藏系统提示词偏移（Claude 走缓存首写阈值）" },
  cache: { badge: "scored", desc: "6 轮串行验证前缀缓存命中率与衔接" },
  tools: { badge: "scored", desc: "校验原生工具调用与结果回传链路" },
  web: { badge: "scored", desc: "验证原生联网搜索（DeepSeek 直调 /v1/tools/search）" },
  knowledge: { badge: "unscored", desc: "客观事件阶梯探测知识时间边界，仅展示不计分" },
  token_inflation: { badge: "unscored", desc: "连续 3 轮（10–100 / 100–1000 / 1000–10000）对比输入输出计量，暂不计分" },
  thinking: { badge: "claude", desc: "审计思考摘要、签名真伪、篡改拒绝与协议严格性" },
  deepseek_official: { badge: "deepseek", desc: "核验 Logprobs 透传、原生缓存计费字段、call_00_ 工具 ID、非法参数严格性与 SSE 帧，鉴别官方原厂 Key" },
  kimi_kvv: { badge: "kimi", desc: "依据 Moonshot 官方 KVV 套件，核验参数边界、128 字符工具名、Schema 正则防截断、异常工具拒收、严格 json_schema、流式 Prompt Token 基准与 K3 特性" },
  gpt_official: { badge: "gpt", desc: "核验 OpenAI /v1/responses 原生流式事件、非法参数边界防 200 软着陆、推理参数校验、service_tier 回显与加密推理块" },
  iq: { badge: "ability", desc: "9 道随机编码防背题精确求解推理题，归入模型能力实测（不计入渠道总分）" },
  vision: { badge: "scored", desc: "20 根 K 线收盘价求和；Claude 5+ / GPT 6+ 旗舰模型两项全额计入主分（权重 15），其余模型主分仅计识图连通性" },
  pelican: { badge: "unscored", desc: "复用前序 K 线识图上下文生成单文件内联 SVG 鹈鹕骑车循环动画并融入收盘价总和，支持沙箱 PPT 相册相似度匹配与反特调/JEV 诊断（暂不计分）" },
};

const samplePayload = (sections: "all" | string[], preset?: "fast" | "standard" | "deep") =>
  JSON.stringify(
    preset
      ? {
          base_url: "https://example.com/v1",
          api_key: "sk-replace-me",
          model: "claude-sonnet-5",
          protocol: "auto",
          timeout: 360,
          preset,
        }
      : {
          base_url: "https://example.com/v1",
          api_key: "sk-replace-me",
          model: "claude-sonnet-5",
          protocol: "auto",
          timeout: 360,
          sections,
        },
    null,
    2,
  );

function buildSnippet(
  itemId: string,
  lang: SnippetLang,
  origin: string,
  sections: "all" | string[],
  preset?: "fast" | "standard" | "deep",
): string {
  const base = origin || DEFAULT_ORIGIN;
  if (itemId === "create") {
    const jsonBody = samplePayload(sections, preset);
    if (lang === "json") return jsonBody;
    if (lang === "curl") {
      return [
        `curl -sS -X POST "${base}/api/v1/audits" \\`,
        `  -H "Content-Type: application/json" \\`,
        `  -d '${jsonBody}'`,
      ].join("\n");
    }
    if (lang === "python") {
      const pyField = preset
        ? `    "preset": "${preset}",`
        : `    "sections": ${sections === "all" ? '"all"' : JSON.stringify(sections)},`;
      return [
        "import time, requests",
        "",
        `BASE = "${base}"`,
        'r = requests.post(f"{BASE}/api/v1/audits", json={',
        '    "base_url": "https://example.com/v1",',
        '    "api_key": "sk-replace-me",',
        '    "model": "claude-sonnet-5",',
        '    "protocol": "auto",',
        '    "timeout": 360,',
        pyField,
        "}, timeout=30)",
        "r.raise_for_status()",
        'poll_url = BASE + r.json()["poll_url"]',
        "",
        "while True:",
        "    res = requests.get(poll_url, timeout=30).json()",
        '    if res["status"] not in ("queued", "running"):',
        "        print(res[\"verdict\"].get(\"total\"), res[\"verdict\"].get(\"token_inflation\"))",
        "        break",
        "    time.sleep(3)",
      ].join("\n");
    }
    const jsField = preset
      ? `    preset: "${preset}",`
      : `    sections: ${sections === "all" ? '"all"' : JSON.stringify(sections)},`;
    return [
      `const BASE = "${base}";`,
      'const created = await fetch(`${BASE}/api/v1/audits`, {',
      '  method: "POST",',
      '  headers: { "Content-Type": "application/json" },',
      "  body: JSON.stringify({",
      '    base_url: "https://example.com/v1",',
      '    api_key: "sk-replace-me",',
      '    model: "claude-sonnet-5",',
      '    protocol: "auto",',
      "    timeout: 360,",
      jsField,
      "  }),",
      "}).then((r) => r.json());",
      "",
      "for (;;) {",
      "  const res = await fetch(`${BASE}${created.poll_url}`).then((r) => r.json());",
      '  if (res.status !== "queued" && res.status !== "running") {',
      "    console.log(res.verdict.total, res.verdict.token_inflation);",
      "    break;",
      "  }",
      "  await new Promise((r) => setTimeout(r, 3000));",
      "}",
    ].join("\n");
  }
  const path =
    itemId === "poll"
      ? "/api/v1/audits/b6c1d0e29f4a4780a1b2c3d4e5f60718"
      : itemId === "verify"
        ? "/api/reports/b6c1d0e29f4a4780a1b2c3d4e5f60718/verify?sig=0123456789abcdef"
        : itemId === "badge"
          ? "/api/reports/b6c1d0e29f4a4780a1b2c3d4e5f60718/badge.svg"
          : itemId === "spec"
            ? "/api/v1/openapi.json"
            : "/api/v1";
  if (lang === "curl") return `curl -sS "${base}${path}"`;
  if (itemId === "badge") {
    if (lang === "python") {
      return ["import requests", `svg = requests.get("${base}${path}", timeout=30).text`, "print(svg)"].join("\n");
    }
    return [`const svg = await fetch("${base}${path}").then((r) => r.text());`, "console.log(svg);"].join("\n");
  }
  if (lang === "python") {
    return ["import requests", `res = requests.get("${base}${path}", timeout=30).json()`, "print(res)"].join("\n");
  }
  return [`const res = await fetch("${base}${path}").then((r) => r.json());`, "console.log(res);"].join("\n");
}

const items: Item[] = [
  {
    id: "guide",
    name: "约定",
    summary: "密钥放在请求体里。只限制创建。结果保留 30 天，不进全站公共历史流。",
    params: [
      { name: "api_key", type: "string", required: true, note: "上游密钥放在 JSON 里，不要放进 Authorization 头" },
      { name: "频率", type: "string", required: true, note: "每个 IP 每 60 秒只能创建 1 次。轮询、验签和规范不计数" },
      { name: "preset", type: "string", required: false, note: "可选 fast（极速验真）、standard（完整体检）、deep（深度取证）；省略 sections 时生效" },
      { name: "sections", type: "string | array", required: false, note: "不传、all，或板块数组。all 包含缓存、识图、厂商原厂协议与 Token 膨胀检测" },
      { name: "thinking", type: "string", required: false, note: "只适用于 claude- 前缀。全量检测会跳过其他模型；只选它会返回 400" },
      { name: "保留", type: "string", required: true, note: "持久化保留 30 天（重启不丢），可通过 report_url 分享和扫码验签，不入全站公共历史" },
      { name: "总分", type: "number", required: true, note: "全量检测为渠道真实度总分（Claude 5+ / GPT 6+ 含 20 根 K 线识图能力权重 15，其余模型仅计识图连通；推理单列在 verdict.capability）；仅测 iq/vision 时返回能力分。知识截止日期与 Token 膨胀检测不进总分" },
    ],
    responses: [],
  },
  {
    id: "meta",
    method: "GET",
    name: "服务信息",
    path: "/api/v1",
    summary: "看频率、板块和公益检测次数。不消耗创建额度。",
    paramsLabel: "无请求参数",
    params: [],
    hasSnippets: true,
    responses: [
      {
        code: "200",
        title: "服务信息",
        note: "",
        example: `{
  "name": "chanshui",
  "version": "v1",
  "public_audits": 128,
  "rate_limit": {"limit": 1, "window_seconds": 60, "scope": "client_ip", "counts": "POST /api/v1/audits"},
  "sections": ["fingerprint", "injection", "cache", "tools", "web", "knowledge", "token_inflation", "thinking", "deepseek_official", "kimi_kvv", "gpt_official", "iq", "vision"],
  "presets": ["fast", "standard", "deep"],
  "docs": "/docs",
  "openapi": "/api/v1/openapi.json",
  "history": false,
  "retention": "30d"
}`,
        fields: [
          { name: "public_audits", type: "integer", required: true, note: "已完成的公共检测次数" },
          { name: "rate_limit", type: "object", required: true, note: "只约束创建请求" },
          { name: "sections", type: "string[]", required: true, note: "可检测板块，顺序固定" },
          { name: "presets", type: "string[]", required: true, note: "支持的快捷预设挡位（fast / standard / deep）" },
          { name: "history", type: "boolean", required: true, note: "固定为 false，不进全站历史" },
          { name: "retention", type: "string", required: true, note: "固定为 30d，结果持久化留存 30 天" },
        ],
      },
      {
        code: "503",
        title: "次数暂时读不到",
        note: "",
        example: `{ "error": "公益次数暂时读不到" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
    ],
  },
  {
    id: "spec",
    method: "GET",
    name: "OpenAPI",
    path: "/api/v1/openapi.json",
    summary: "OpenAPI 3.1。给 Agent 读取，不消耗创建额度。",
    paramsLabel: "无请求参数",
    params: [],
    hasSnippets: true,
    responses: [
      {
        code: "200",
        title: "OpenAPI 3.1",
        note: "",
        example: `{ "openapi": "3.1.0", "info": {"title": "掺水？公共检测 API", "version": "v1"}, "paths": {} }`,
        fields: [
          { name: "openapi", type: "string", required: true, note: "固定为 3.1.0" },
          { name: "paths", type: "object", required: true, note: "与本页四个接口一致" },
        ],
      },
    ],
  },
  {
    id: "create",
    method: "POST",
    name: "创建检测",
    path: "/api/v1/audits",
    summary: "提交一次检测。202 之后用 poll_url 轮询。",
    paramsLabel: "Body",
    params: [
      { name: "base_url", type: "string", required: true, note: "上游地址，要带协议。末尾可以有 /v1，也可以没有" },
      { name: "api_key", type: "string", required: true, note: "上游密钥。只放在这个 JSON 里" },
      { name: "model", type: "string", required: true, note: "要检测的模型名" },
      { name: "protocol", type: "string", required: false, note: "auto、chat、anthropic、openai。不传就是 auto" },
      { name: "timeout", type: "integer", required: false, note: "单请求超时，10 到 600 秒。不传是 360" },
      { name: "preset", type: "string", required: false, note: "fast（极速验真）、standard（完整体检）或 deep（深度取证）；省略 sections 时生效" },
      { name: "sections", type: "string | array", required: false, note: "不传、all，或板块数组。可选 fingerprint、injection、cache、tools、web、knowledge、token_inflation、thinking、deepseek_official、kimi_kvv、gpt_official、iq、vision。DeepSeek 的 web 会直接调用 /v1/tools/search" },
      { name: "claude_deep", type: "boolean", required: false, note: "仅 Claude 模型；开启深度反劫持与通道指纹体检" },
      { name: "force_cache", type: "boolean", required: false, note: "仅 Claude 模型；检测未带 cache_control 时是否被强制写缓存" },
      { name: "conversation", type: "boolean", required: false, note: "开启多轮对话上下文缓存连续性与切池检测" },
    ],
    hasSnippets: true,
    responses: [
      {
        code: "202",
        title: "已接受，去轮询",
        note: "",
        example: `{
  "id": "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "report_id": "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "status": "queued",
  "sections": ["fingerprint", "injection", "token_inflation"],
  "skipped": [],
  "poll_url": "/api/v1/audits/b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "report_url": "/history?id=b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "expires_at": 1798804800
}`,
        fields: [
          { name: "id", type: "string", required: true, note: "检测编号" },
          { name: "report_id", type: "string", required: true, note: "与 id 相同，可用于分享或调用验签接口" },
          { name: "status", type: "string", required: true, note: "queued、running、done、partial 或 cancelled" },
          { name: "sections", type: "string[]", required: true, note: "实际会跑的板块" },
          { name: "skipped", type: "object[]", required: true, note: "被跳过的板块和原因" },
          { name: "poll_url", type: "string", required: true, note: "轮询路径" },
          { name: "report_url", type: "string", required: true, note: "独立可视化报告地址（30 天内有效）" },
          { name: "expires_at", type: "integer", required: true, note: "过期时间，Unix 秒（30 天后过期）" },
        ],
      },
      {
        code: "400",
        title: "参数不合法",
        note: "",
        example: `{ "error": "至少选择一个检测板块" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
      {
        code: "429",
        title: "超过频率或队列已满",
        note: "响应头 Retry-After 是秒",
        example: `{ "error": "请稍后再提交" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
      {
        code: "503",
        title: "服务暂不接收",
        note: "平滑切换或计数失败时返回，响应头可能带 Retry-After",
        example: `{ "error": "服务正在平滑切换，当前不接收新检测" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
    ],
  },
  {
    id: "poll",
    method: "GET",
    name: "查询检测",
    path: "/api/v1/audits/{id}",
    summary: "用创建时返回的 id 取结果。不消耗创建额度。",
    paramsLabel: "Path",
    params: [{ name: "id", type: "string", required: true, note: "创建检测返回的检测编号" }],
    hasSnippets: true,
    responses: [
      {
        code: "200",
        title: "当前结果",
        note: "",
        example: `{
  "id": "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "report_id": "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "report_url": "/history?id=b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "status": "done",
  "model": "claude-sonnet-5",
  "created_at": "2026-12-13T12:00:00Z",
  "expires_at": 1798804800,
  "cert": {
    "cert_no": "CS-20261213-B6C1D0E2",
    "sig": "0123456789abcdef",
    "verify_url": "https://chanshui.dev/history?id=b6c1d0e29f4a4780a1b2c3d4e5f60718&verify=0123456789abcdef",
    "issued_at": "2026-12-13T12:00:00Z",
    "expires_at": 1798804800,
    "issuer": "chanshui.dev"
  },
  "probes": [
    { "id": "fingerprint", "name": "模型指纹归因", "status": "done", "ms": 3120 },
    { "id": "token_inflation", "name": "Token 膨胀检测", "status": "done", "ms": 14800 }
  ],
  "verdict": {
    "total": { "mode": "channel", "score": 96, "max": 100, "parts": [] },
    "capability": { "score": 82, "max": 100, "iq_score": 88, "vision_score": 75, "vision_read": 40, "vision_read_max": 50 },
    "fingerprint": { "family": "anthropic", "top_model": "claude-sonnet-5", "top_prob": 0.998 },
    "gpt_official": null,
    "token_inflation": {
      "status": "normal",
      "input_inflation_pct": 6.4,
      "output_inflation_pct": 8.1,
      "rounds": [
        { "index": 1, "range": "10-100", "estimated_input": 48, "reported_input": 54, "input_inflation_pct": 12.5, "estimated_output": 52, "reported_output": 57, "output_inflation_pct": 9.6 }
      ]
    }
  }
}`,
        fields: [
          { name: "status", type: "string", required: true, note: "queued、running、done、partial 或 cancelled" },
          { name: "created_at", type: "string", required: true, note: "任务创建时间（RFC3339）" },
          { name: "expires_at", type: "integer", required: true, note: "过期时间，Unix 秒（30 天后过期）" },
          { name: "cert", type: "object", required: false, note: "检测完成后签发的官方防伪证书元数据（含 cert_no、sig、verify_url）" },
          { name: "probes", type: "array", required: true, note: "各探针状态、耗时与错误信息列表" },
          { name: "verdict", type: "object", required: true, note: "总分及各板块详细结论" },
        ],
      },
      {
        code: "404",
        title: "不存在或已过期",
        note: "",
        example: `{ "error": "检测不存在或已过期（有效期30天）" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
      {
        code: "410",
        title: "超过 30 天",
        note: "",
        example: `{ "error": "检测已超过30天有效期" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
    ],
  },
  {
    id: "verify",
    method: "GET",
    name: "证书验签",
    path: "/api/reports/{id}/verify",
    summary: "校验官方鉴定证书 HMAC 防伪签章，确认证书编号与总分未被篡改（30 天有效）。",
    paramsLabel: "Path / Query",
    params: [
      { name: "id", type: "string", required: true, note: "32 位十六进制报告编号" },
      { name: "sig", type: "string", required: false, note: "二维码或证书底栏附带的 16 位签章；传入后会返回 verified 与 tampered 校验结果" },
    ],
    hasSnippets: true,
    responses: [
      {
        code: "200",
        title: "验签结果",
        note: "sig 匹配重评前的原始签发时返回 verified=true、tampered=false、superseded=true，此时 score 为重评后的新分，原分见 original_score。",
        example: `{
  "verified": true,
  "tampered": false,
  "superseded": true,
  "issuer": "chanshui.dev",
  "cert_no": "CS-20261213-B6C1D0E2",
  "report_id": "b6c1d0e29f4a4780a1b2c3d4e5f60718",
  "model": "claude-sonnet-5",
  "score": 41,
  "original_score": 96,
  "mode": "channel",
  "scoring_version": "2026-12-15-v13-rescore",
  "original_scoring_version": "2026-12-14-v12-flagship-vision",
  "rescored_at": "2026-12-15T02:00:00Z",
  "issued_at": "2026-12-13T12:00:00Z",
  "expires_at": 1798804800,
  "sig": "0123456789abcdef",
  "verify_url": "https://chanshui.dev/history?id=b6c1d0e29f4a4780a1b2c3d4e5f60718&verify=0123456789abcdef"
}`,
        fields: [
          { name: "verified", type: "boolean", required: true, note: "签名是否与官方服务端记录一致" },
          { name: "tampered", type: "boolean", required: true, note: "当传入的 sig 与官方记录不符时为 true" },
          { name: "superseded", type: "boolean", required: false, note: "为 true 表示 sig 与原始签发一致、证书真实，但报告其后已按新检测规则重评；此时 score 为重评后的新分" },
          { name: "score", type: "number", required: false, note: "报告当前总分（已重评时为重评后的新分）" },
          { name: "original_score", type: "number", required: false, note: "重评前原始签发时的总分（仅 superseded 时返回）" },
          { name: "original_scoring_version", type: "string", required: false, note: "重评前原始签发时的评分规则版本（仅 superseded 时返回）" },
          { name: "rescored_at", type: "string", required: false, note: "报告按新规则重评的时间（RFC 3339，仅 superseded 时返回）" },
          { name: "cert_no", type: "string", required: true, note: "官方鉴定证书编号（CS-YYYYMMDD-XXXXXXXX）" },
          { name: "sig", type: "string", required: true, note: "官方签发的 16 位十六进制 HMAC 签章" },
          { name: "verify_url", type: "string", required: true, note: "带签章参数的官方溯源核验链接" },
        ],
      },
      {
        code: "404",
        title: "不存在或已过期",
        note: "",
        example: `{ "verified": false, "tampered": false, "error": "报告不存在或已过期（有效期30天）" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
      {
        code: "409",
        title: "检测尚未完成",
        note: "",
        example: `{ "verified": false, "tampered": false, "status": "running", "error": "检测尚未完成，暂未签发证书" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
    ],
  },
  {
    id: "badge",
    method: "GET",
    name: "验真徽章",
    path: "/api/reports/{id}/badge.svg",
    summary: "输出可嵌入 README、工单或论坛的实时 SVG 验真徽章（5 分钟缓存）。",
    paramsLabel: "Path",
    params: [{ name: "id", type: "string", required: true, note: "32 位十六进制报告编号" }],
    hasSnippets: true,
    responses: [
      {
        code: "200",
        title: "SVG 徽章",
        note: "返回 Content-Type: image/svg+xml，可直接用于 Markdown 图片链接",
        example: `<svg xmlns="http://www.w3.org/2000/svg" width="248" height="20" role="img" aria-label="chanshui.dev: claude-sonnet-5 96/100">...</svg>`,
        fields: [
          { name: "Content-Type", type: "header", required: true, note: "image/svg+xml; charset=utf-8" },
          { name: "Cache-Control", type: "header", required: true, note: "public, max-age=300" },
        ],
      },
      {
        code: "404",
        title: "不存在或已过期",
        note: "",
        example: `{ "error": "报告不存在或已过期（有效期30天）" }`,
        fields: [{ name: "error", type: "string", required: true, note: "人类可读的错误原因" }],
      },
    ],
  },
];

function parsePublicAuditCount(body: unknown): PublicCountState {
  if (!body || typeof body !== "object") return { status: "error" };
  const value = (body as { public_audits?: unknown }).public_audits;
  if (typeof value === "number" && Number.isFinite(value)) {
    return { status: "ready", value };
  }
  return { status: "error" };
}

function resolveDocsItemId(hash: string): string {
  const id = hash.replace(/^#/, "");
  return items.some((row) => row.id === id) ? id : "create";
}

function ClaudeIcon() {
  return (
    <svg viewBox="0 0 256 257" aria-hidden="true">
      <path fill="#D97757" d="m50.228 170.321 50.357-28.257.843-2.463-.843-1.361h-2.462l-8.426-.518-28.775-.778-24.952-1.037-24.175-1.296-6.092-1.297L0 125.796l.583-3.759 5.12-3.434 7.324.648 16.202 1.101 24.304 1.685 17.629 1.037 26.118 2.722h4.148l.583-1.685-1.426-1.037-1.101-1.037-25.147-17.045-27.22-18.017-14.258-10.37-7.713-5.25-3.888-4.925-1.685-10.758 7-7.713 9.397.649 2.398.648 9.527 7.323 20.35 15.75L94.817 91.9l3.889 3.24 1.555-1.102.195-.777-1.75-2.917-14.453-26.118-15.425-26.572-6.87-11.018-1.814-6.61c-.648-2.723-1.102-4.991-1.102-7.778l7.972-10.823L71.42 0 82.05 1.426l4.472 3.888 6.61 15.101 10.694 23.786 16.591 32.34 4.861 9.592 2.592 8.879.973 2.722h1.685v-1.556l1.36-18.211 2.528-22.36 2.463-28.776.843-8.1 4.018-9.722 7.971-5.25 6.222 2.981 5.12 7.324-.713 4.73-3.046 19.768-5.962 30.98-3.889 20.739h2.268l2.593-2.593 10.499-13.934 17.628-22.036 7.778-8.749 9.073-9.657 5.833-4.601h11.018l8.1 12.055-3.628 12.443-11.342 14.388-9.398 12.184-13.48 18.147-8.426 14.518.778 1.166 2.01-.194 30.46-6.481 16.462-2.982 19.637-3.37 8.88 4.148.971 4.213-3.5 8.62-20.998 5.184-24.628 4.926-36.682 8.685-.454.324.519.648 16.526 1.555 7.065.389h17.304l32.21 2.398 8.426 5.574 5.055 6.805-.843 5.184-12.962 6.611-17.498-4.148-40.83-9.721-14-3.5h-1.944v1.167l11.666 11.406 21.387 19.314 26.767 24.887 1.36 6.157-3.434 4.86-3.63-.518-23.526-17.693-9.073-7.972-20.545-17.304h-1.36v1.814l4.73 6.935 25.017 37.59 1.296 11.536-1.814 3.76-6.481 2.268-7.13-1.297-14.647-20.544-15.1-23.138-12.185-20.739-1.49.843-7.194 77.448-3.37 3.953-7.778 2.981-6.48-4.925-3.436-7.972 3.435-15.749 4.148-20.544 3.37-16.333 3.046-20.285 1.815-6.74-.13-.454-1.49.194-15.295 20.999-23.267 31.433-18.406 19.702-4.407 1.75-7.648-3.954.713-7.064 4.277-6.286 25.47-32.405 15.36-20.092 9.917-11.6-.065-1.686h-.583L44.07 198.125l-12.055 1.555-5.185-4.86.648-7.972 2.463-2.593 20.35-13.999-.064.065Z" />
    </svg>
  );
}
function CodexIcon() {
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true">
      <path fill="currentColor" fillRule="evenodd" d="M8.086.457a6.105 6.105 0 013.046-.415c1.333.153 2.521.72 3.564 1.7a.117.117 0 00.107.029c1.408-.346 2.762-.224 4.061.366l.063.03.154.076c1.357.703 2.33 1.77 2.918 3.198.278.679.418 1.388.421 2.126a5.655 5.655 0 01-.18 1.631.167.167 0 00.04.155 5.982 5.982 0 011.578 2.891c.385 1.901-.01 3.615-1.183 5.14l-.182.22a6.063 6.063 0 01-2.934 1.851.162.162 0 00-.108.102c-.255.736-.511 1.364-.987 1.992-1.199 1.582-2.962 2.462-4.948 2.451-1.583-.008-2.986-.587-4.21-1.736a.145.145 0 00-.14-.032c-.518.167-1.04.191-1.604.185a5.924 5.924 0 01-2.595-.622 6.058 6.058 0 01-2.146-1.781c-.203-.269-.404-.522-.551-.821a7.74 7.74 0 01-.495-1.283 6.11 6.11 0 01-.017-3.064.166.166 0 00.008-.074.115.115 0 00-.037-.064 5.958 5.958 0 01-1.38-2.202 5.196 5.196 0 01-.333-1.589 6.915 6.915 0 01.188-2.132c.45-1.484 1.309-2.648 2.577-3.493.282-.188.55-.334.802-.438.286-.12.573-.22.861-.304a.129.129 0 00.087-.087A6.016 6.016 0 015.635 2.31C6.315 1.464 7.132.846 8.086.457zm-.804 7.85a.848.848 0 00-1.473.842l1.694 2.965-1.688 2.848a.849.849 0 001.46.864l1.94-3.272a.849.849 0 00.007-.854l-1.94-3.393zm5.446 6.24a.849.849 0 000 1.695h4.848a.849.849 0 000-1.696h-4.848z" />
    </svg>
  );
}
function CursorIcon() {
  return (
    <svg viewBox="0 0 466.73 532.09" aria-hidden="true">
      <path fill="currentColor" d="M457.43,125.94L244.42,2.96c-6.84-3.95-15.28-3.95-22.12,0L9.3,125.94c-5.75,3.32-9.3,9.46-9.3,16.11v247.99c0,6.65,3.55,12.79,9.3,16.11l213.01,122.98c6.84,3.95,15.28,3.95,22.12,0l213.01-122.98c5.75-3.32,9.3-9.46,9.3-16.11v-247.99c0-6.65-3.55-12.79-9.3-16.11h-.01ZM444.05,151.99l-205.63,356.16c-1.39,2.4-5.06,1.42-5.06-1.36v-233.21c0-4.66-2.49-8.97-6.53-11.31L24.87,145.67c-2.4-1.39-1.42-5.06,1.36-5.06h411.26c5.84,0,9.49,6.33,6.57,11.39h-.01Z" />
    </svg>
  );
}
function OpenCodeIcon() {
  return (
    <svg viewBox="0 0 32 40" aria-hidden="true">
      <path d="M24 32H8V16H24V32Z" fill="currentColor" fillOpacity="0.35" />
      <path d="M24 8H8V32H24V8ZM32 40H0V0H32V40Z" fill="currentColor" />
    </svg>
  );
}

async function copyText(value: string) {
  try {
    await navigator.clipboard.writeText(value);
    return true;
  } catch {
    const area = document.createElement("textarea");
    area.value = value;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.left = "-9999px";
    document.body.appendChild(area);
    area.select();
    const ok = document.execCommand("copy");
    area.remove();
    return ok;
  }
}

export default function DocsPage() {
  const { t, locale } = useI18n();
  const [current, setCurrent] = useState("create");
  const [status, setStatus] = useState("202");
  const [snippetLang, setSnippetLang] = useState<SnippetLang>("curl");
  const [preset, setPreset] = useState<PresetId>("fast");
  const [origin, setOrigin] = useState(DEFAULT_ORIGIN);
  const [countState, setCountState] = useState<PublicCountState>({ status: "loading" });
  const [copied, setCopied] = useState("");
  const flashTimerRef = useRef<number | null>(null);
  const item = items.find((row) => row.id === current) || items[3];
  const resp = item.responses.find((row) => row.code === status) || item.responses[0];
  const activePreset = PRESETS.find((p) => p.id === preset) || PRESETS[1];
  const availableLangs: { id: SnippetLang; label: string }[] =
    item.id === "create"
      ? [
          { id: "curl", label: "cURL" },
          { id: "json", label: "JSON" },
          { id: "python", label: "Python" },
          { id: "node", label: "Node.js" },
        ]
      : [
          { id: "curl", label: "cURL" },
          { id: "python", label: "Python" },
          { id: "node", label: "Node.js" },
        ];
  const activeLang: SnippetLang = availableLangs.some((l) => l.id === snippetLang) ? snippetLang : "curl";
  const snippetCode = item.hasSnippets
    ? buildSnippet(item.id, activeLang, origin, activePreset.sections, activePreset.preset)
    : "";

  const sections = useMemo(
    () => [
      ["fingerprint", "模型指纹归因"],
      ["injection", "注入大小"],
      ["cache", "缓存读写"],
      ["tools", "工具调用"],
      ["web", "联网检测"],
      ["knowledge", "知识截止日期"],
      ["token_inflation", "Token 膨胀检测"],
      ["thinking", "思维链回传"],
      ["deepseek_official", "DeepSeek 原厂鉴定"],
      ["kimi_kvv", "Kimi KVV 校验"],
      ["gpt_official", "GPT 官方协议"],
      ["iq", "推理表现"],
      ["vision", "识图能力"],
      ["pelican", "鹈鹕骑车画图"],
    ],
    [],
  );

  useEffect(() => {
    setOrigin(window.location.origin || DEFAULT_ORIGIN);
    const syncFromHash = () => {
      setCurrent(resolveDocsItemId(window.location.hash));
    };
    if (window.location.hash) {
      syncFromHash();
    }
    window.addEventListener("hashchange", syncFromHash);
    return () => window.removeEventListener("hashchange", syncFromHash);
  }, []);

  useEffect(() => {
    setStatus(item.responses[0]?.code || "");
  }, [item.id]);

  useEffect(() => {
    let alive = true;
    fetch("/api/v1")
      .then((r) => (r.ok ? r.json() : Promise.reject()))
      .then((body) => {
        if (alive) setCountState(parsePublicAuditCount(body));
      })
      .catch(() => {
        if (alive) setCountState({ status: "error" });
      });
    return () => {
      alive = false;
    };
  }, []);

  useEffect(() => {
    return () => {
      if (flashTimerRef.current !== null) {
        window.clearTimeout(flashTimerRef.current);
        flashTimerRef.current = null;
      }
    };
  }, []);

  function flash(key: string) {
    if (flashTimerRef.current !== null) {
      window.clearTimeout(flashTimerRef.current);
    }
    setCopied(key);
    flashTimerRef.current = window.setTimeout(() => {
      flashTimerRef.current = null;
      setCopied("");
    }, 1400);
  }

  function choose(id: string) {
    setCurrent(id);
    history.replaceState(null, "", "#" + id);
  }

  function handleLangTabKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (!availableLangs.length) return;
    const keys = ["ArrowLeft", "ArrowRight", "Home", "End"];
    if (!keys.includes(event.key)) return;
    event.preventDefault();
    const idx = Math.max(0, availableLangs.findIndex((entry) => entry.id === activeLang));
    let nextIdx = idx;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % availableLangs.length;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + availableLangs.length) % availableLangs.length;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = availableLangs.length - 1;
    const nextLang = availableLangs[nextIdx].id;
    setSnippetLang(nextLang);
    const btn = event.currentTarget.querySelector<HTMLButtonElement>(`#lang-tab-${item.id}-${nextLang}`);
    btn?.focus();
  }

  function handleStatusTabKeyDown(event: ReactKeyboardEvent<HTMLDivElement>) {
    if (!item.responses.length) return;
    const keys = ["ArrowLeft", "ArrowRight", "Home", "End"];
    if (!keys.includes(event.key)) return;
    event.preventDefault();
    const activeCode = resp?.code || item.responses[0].code;
    const idx = Math.max(0, item.responses.findIndex((row) => row.code === activeCode));
    let nextIdx = idx;
    if (event.key === "ArrowRight") nextIdx = (idx + 1) % item.responses.length;
    else if (event.key === "ArrowLeft") nextIdx = (idx - 1 + item.responses.length) % item.responses.length;
    else if (event.key === "Home") nextIdx = 0;
    else if (event.key === "End") nextIdx = item.responses.length - 1;
    const nextCode = item.responses[nextIdx].code;
    setStatus(nextCode);
    const btn = event.currentTarget.querySelector<HTMLButtonElement>(`#status-tab-${item.id}-${nextCode}`);
    btn?.focus();
  }

  async function copyAgent() {
    const base = window.location.origin || DEFAULT_ORIGIN;
    const text = [
      t("你正在接入掺水？公共检测 API。按契约调用，不要猜字段，不要做在线调试。"),
      "",
      "Base: " + base,
      "OpenAPI: " + base + "/api/v1/openapi.json",
      "Docs: " + base + "/docs",
      "",
      t("鉴权：没有请求头令牌。把上游密钥放进 JSON 的 api_key。不要把密钥写进仓库、日志或回复。"),
      t("频率：每个 IP 每 60 秒只能 POST /api/v1/audits 一次。轮询和 OpenAPI 不计数。429 时读取 Retry-After，单位是秒。"),
      t("创建成功返回 202，然后 GET poll_url。结果持久化保留 30 天（重启不丢），可通过 report_url 分享、导出证书或调用 /api/reports/{id}/verify 验签，不进全站公共历史。"),
      t("支持 preset（fast / standard / deep）及 claude_deep / force_cache / conversation 开关；sections 可省略、传 all，或传板块数组（含 deepseek_official、kimi_kvv、gpt_official）。"),
      t("thinking 只适用于 claude- 前缀。全部检测里遇到其他模型会跳过；只选这一项会返回 400。"),
      t("protocol 取 auto、chat、anthropic、openai，默认 auto。timeout 为 10 到 600 秒，默认 360。"),
      t("全量检测总分为渠道真实度（verdict.total.mode=channel，推理与识图精读单列在 verdict.capability）；仅选 iq/vision 时为能力分。知识截止日期与 Token 膨胀检测不进总分。"),
      t("轮询直到 status 为 done 或 partial 后，回报检测 id、总分和各板块结论，不要复述 api_key。"),
      "",
      "POST /api/v1/audits",
      samplePayload(activePreset.sections, activePreset.preset),
    ].join("\n");
    if (await copyText(text)) flash("agent");
  }

  return (
    <div className="api-doc">
      <header className="api-doc-head">
        <div>
          <p className="api-doc-kicker">{t("公共接口")}</p>
          <h1>{t("接口文档")}</h1>
          <p className="api-doc-subtitle">{t("面向脚本与编程 Agent 的异步检测 API，结果持久化保留 30 天并支持证书验签，不入全站公共历史。")}</p>
        </div>
        <div className="api-doc-actions">
          <button type="button" className="agent-onboard is-pill" data-on={copied === "agent" ? "1" : "0"} onClick={copyAgent} aria-describedby="agent-onboard-tip">
            <span className="agent-onboard-tip" id="agent-onboard-tip" role="tooltip">{t("复制一段给编程 Agent 的接入说明")}</span>
            <span key={copied === "agent" ? "on" : "off"} className="agent-onboard-label">{copied === "agent" ? t("已复制") : t("让 Agent 接入掺水？")}</span>
            <span className="agent-onboard-icons" aria-hidden="true">
              <ClaudeIcon />
              <CodexIcon />
              <CursorIcon />
              <OpenCodeIcon />
            </span>
            <span className="sr-only">{t("适用于 Claude、Codex、Cursor 和 OpenCode")}</span>
          </button>
        </div>
        <div className="api-doc-meta">
          <button
            type="button"
            className="api-meta-chip"
            data-copied={copied === "base" ? "1" : "0"}
            onClick={() => copyText(origin).then((ok) => ok && flash("base"))}
            title={t("点击复制 Base URL")}
          >
            <i>Base URL</i>
            <code>{origin}</code>
            <span className="api-meta-copy">
              <span className="api-copy-icon" aria-hidden="true">
                <Icon name={copied === "base" ? "check" : "copy"} width={13} height={13} />
              </span>
              <span>{copied === "base" ? t("已复制") : t("复制")}</span>
            </span>
          </button>
          <span className="api-meta-chip is-static">
            <i>{t("频率")}</i>
            <b>{t("每 IP 60 秒 1 次")}</b>
          </span>
          <a className="api-meta-chip is-link" href="/api/v1/openapi.json" target="_blank" rel="noopener noreferrer">
            <i>OpenAPI 3.1</i>
            <code>/api/v1/openapi.json</code>
          </a>
        </div>
        <p className="api-doc-count" aria-live="polite" aria-busy={countState.status === "loading"}>
          {countState.status === "loading" ? (
            <>
              <span className="api-doc-count-skeleton is-pill" aria-hidden="true" />
              <span className="sr-only">{t("正在加载…")}</span>
            </>
          ) : countState.status === "ready" ? (
            t("已公益提供检测 {n} 次", { n: formatLocaleNumber(countState.value, locale) })
          ) : (
            t("次数暂不可用")
          )}
        </p>
      </header>
      <ol className="api-flow-steps" aria-label={t("三步接入流程")}>
        <li>
          <span>01</span>
          <div>
            <strong>{t("发起检测")}</strong>
            <p>{t("POST /api/v1/audits，拿到 202 与 poll_url")}</p>
          </div>
        </li>
        <li>
          <span>02</span>
          <div>
            <strong>{t("轮询状态")}</strong>
            <p>{t("GET poll_url 至 status 为 done 或 partial")}</p>
          </div>
        </li>
        <li>
          <span>03</span>
          <div>
            <strong>{t("读取结论")}</strong>
            <p>{t("解析 verdict.total 与各板块检测明细")}</p>
          </div>
        </li>
      </ol>
      <div className="api-doc-layout">
        <nav className="api-tree" aria-label={t("接口列表")}>
          <p>{t("接口列表")}</p>
          {items.map((row) => (
            <button key={row.id} type="button" aria-current={row.id === item.id ? "page" : undefined} onClick={() => choose(row.id)}>
              {row.method ? <b className={"verb " + row.method.toLowerCase()}>{row.method}</b> : <b className="verb doc">DOC</b>}
              <span>{t(row.name)}</span>
            </button>
          ))}
        </nav>
        <article className="api-detail" id={item.id}>
          <h2>{t(item.name)}</h2>
          {item.path ? (
            <div className="api-url">
              <b className={"verb-pill " + (item.method || "").toLowerCase()}>{item.method}</b>
              <code>{item.path}</code>
              <button
                type="button"
                className="api-copy-btn"
                data-copied={copied === "path" ? "1" : "0"}
                onClick={() => copyText(item.path || "").then((ok) => ok && flash("path"))}
              >
                <span className="api-copy-icon" aria-hidden="true">
                  <Icon name={copied === "path" ? "check" : "copy"} width={14} height={14} />
                </span>
                <span>{copied === "path" ? t("已复制") : t("复制路径")}</span>
              </button>
            </div>
          ) : null}
          <p className="api-summary">{t(item.summary)}</p>
          {item.id === "guide" ? (
            <ul className="api-sections api-sections-grid">
              {sections.map(([id, label]) => {
                const meta = SECTION_META[id];
                const badgeLabel =
                  meta?.badge === "unscored"
                    ? t("暂不计分")
                    : meta?.badge === "ability"
                      ? t("能力实测")
                    : meta?.badge === "claude"
                      ? t("仅 Claude")
                      : meta?.badge === "deepseek"
                        ? t("仅 DeepSeek")
                        : meta?.badge === "kimi"
                          ? t("仅 Kimi")
                          : meta?.badge === "gpt"
                            ? t("仅 GPT")
                            : t("计分");
                const badgeClass =
                  meta?.badge === "deepseek" || meta?.badge === "kimi" || meta?.badge === "gpt"
                    ? "is-claude"
                    : meta?.badge === "ability"
                      ? "is-unscored"
                      : "is-" + (meta?.badge || "scored");
                return (
                  <li key={id}>
                    <div className="api-section-head">
                      <code>{id}</code>
                      <span>{t(label)}</span>
                      <em className={"api-section-badge is-pill " + badgeClass}>{badgeLabel}</em>
                    </div>
                    {meta?.desc ? <p className="api-section-desc">{t(meta.desc)}</p> : null}
                  </li>
                );
              })}
            </ul>
          ) : null}
          <section>
            <h3>{item.paramsLabel ? t(item.paramsLabel) : t("请求参数")}</h3>
            {item.params.length ? (
              <div className="api-table-wrap">
                <table className="api-table">
                  <thead>
                    <tr>
                      <th>{t("参数名")}</th>
                      <th>{t("类型")}</th>
                      <th>{t("必填")}</th>
                      <th>{t("说明")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {item.params.map((param) => (
                      <tr key={param.name}>
                        <td>
                          <code>{param.name}</code>
                          {param.required ? <i aria-hidden="true">*</i> : null}
                        </td>
                        <td>{param.type}</td>
                        <td data-label={t("必填")}>{param.required ? t("是") : t("否")}</td>
                        <td>{t(param.note)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="api-empty">{t("这个接口没有参数。")}</p>
            )}
          </section>
          {item.hasSnippets ? (
            <section>
              <div className="api-block-head api-snippet-head">
                <h3>{t("调用示例")}</h3>
              </div>
              {item.id === "create" ? (
                <div className="api-preset-bar" role="group" aria-label={t("快捷场景预设")}>
                  <span>{t("快捷场景")}</span>
                  {PRESETS.map((p) => (
                    <button
                      key={p.id}
                      type="button"
                      className="is-pill"
                      aria-pressed={preset === p.id}
                      onClick={() => setPreset(p.id)}
                    >
                      {t(p.label)}
                    </button>
                  ))}
                </div>
              ) : null}
              <div className="api-code-frame">
                <div className="api-code-bar">
                  <div
                    className="api-lang-tabs"
                    role="tablist"
                    aria-label={t("示例代码语言")}
                    onKeyDown={handleLangTabKeyDown}
                  >
                    {availableLangs.map((entry) => (
                      <button
                        key={entry.id}
                        id={`lang-tab-${item.id}-${entry.id}`}
                        type="button"
                        role="tab"
                        aria-selected={activeLang === entry.id}
                        tabIndex={activeLang === entry.id ? 0 : -1}
                        onClick={() => setSnippetLang(entry.id)}
                      >
                        {entry.label}
                      </button>
                    ))}
                  </div>
                  <button
                    type="button"
                    className="api-copy-btn api-code-copy"
                    data-copied={copied === "req" ? "1" : "0"}
                    onClick={() => copyText(snippetCode).then((ok) => ok && flash("req"))}
                  >
                    <span className="api-copy-icon" aria-hidden="true">
                      <Icon name={copied === "req" ? "check" : "copy"} width={14} height={14} />
                    </span>
                    <span>{copied === "req" ? t("已复制") : t("复制")}</span>
                  </button>
                </div>
                <pre>{snippetCode}</pre>
              </div>
            </section>
          ) : null}
          {item.responses.length ? (
            <section>
              <h3>{t("返回响应")}</h3>
              <div className="api-status-tabs" role="tablist" aria-label={t("返回响应")} onKeyDown={handleStatusTabKeyDown}>
                {item.responses.map((row) => (
                  <button
                    key={row.code}
                    id={`status-tab-${item.id}-${row.code}`}
                    type="button"
                    role="tab"
                    aria-selected={resp?.code === row.code}
                    aria-controls={`status-panel-${item.id}`}
                    tabIndex={resp?.code === row.code ? 0 : -1}
                    onClick={() => setStatus(row.code)}
                  >
                    <b className={row.code.startsWith("2") ? "ok" : "bad"}>{row.code}</b>
                    <span>{t(row.title)}</span>
                  </button>
                ))}
              </div>
              {resp ? (
                <div
                  className="api-response"
                  role="tabpanel"
                  id={`status-panel-${item.id}`}
                  aria-labelledby={`status-tab-${item.id}-${resp.code}`}
                >
                  {resp.note ? <p className="api-note">{t(resp.note)}</p> : null}
                  <div className="api-table-wrap">
                    <table className="api-table">
                      <thead>
                        <tr>
                          <th>{t("参数名")}</th>
                          <th>{t("类型")}</th>
                          <th>{t("说明")}</th>
                        </tr>
                      </thead>
                      <tbody>
                        {resp.fields.map((field) => (
                          <tr key={field.name}>
                            <td><code>{field.name}</code></td>
                            <td>{field.type}</td>
                            <td>{t(field.note)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                  <div className="api-block-head">
                    <h3>{t("示例")}</h3>
                  </div>
                  <div className="api-code-frame">
                    <div className="api-code-bar">
                      <span className="api-code-lang">
                        <i className={resp.code.startsWith("2") ? "is-ok" : "is-bad"} aria-hidden="true" />
                        <span>{resp.code}</span>
                        <span className="api-code-sep" aria-hidden="true">·</span>
                        <span>{item.id === "badge" && resp.code === "200" ? "SVG" : "JSON"}</span>
                      </span>
                      <button
                        type="button"
                        className="api-copy-btn api-code-copy"
                        data-copied={copied === "res" ? "1" : "0"}
                        onClick={() => copyText(resp.example).then((ok) => ok && flash("res"))}
                      >
                        <span className="api-copy-icon" aria-hidden="true">
                          <Icon name={copied === "res" ? "check" : "copy"} width={14} height={14} />
                        </span>
                        <span>{copied === "res" ? t("已复制") : t("复制")}</span>
                      </button>
                    </div>
                    <pre>{resp.example}</pre>
                  </div>
                </div>
              ) : null}
            </section>
          ) : null}
          <p className="api-spec-link">
            <a href="/api/v1/openapi.json">{t("机器可读规范")}</a>
          </p>
        </article>
      </div>
      <span className="sr-only" aria-live="polite">{copied ? t("已复制") : ""}</span>
    </div>
  );
}
