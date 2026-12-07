"use client";
import Link from "next/link";
import { useI18n } from "@/lib/i18n";

const PILLARS = [
  {
    num: "01",
    title: "模型指纹与反作弊",
    body: "数字与行为双基线比对，仅在 99.9%+ 确认异型替换时扣分；同步识别查表、静态回放与伪造签名。",
  },
  {
    num: "02",
    title: "Claude 现签与注入审计",
    body: "解码 protobuf ch.f21 时间戳区分现签/复签，按缓存首写阈值与计费总量测算隐藏注入，覆盖 17 项协议校验。",
  },
  {
    num: "03",
    title: "DeepSeek 与 Kimi 专项鉴定",
    body: "核验 DeepSeek 原厂 Logprobs、原生缓存字段与软着陆；按官方 Kimi Vendor Verifier（KVV）校验 Kimi 接口合约。",
  },
  {
    num: "04",
    title: "公共检测 API 与隐私保护",
    body: "提供免登录 OpenAPI 3.1 公共检测接口供脚本与 Agent 接入；API Key 仅在单次检测内存中调用，绝不落盘。",
  },
] as const;

const FAQS = [
  {
    q: "什么是中转站检测，如何判断大模型中转站是否降智或掺水？",
    a: "中转站检测通过模型指纹归因、隐藏提示词注入测算、前缀缓存衔接、工具调用、联网证据及 9 题随机编码推理与动态 K 线识图，综合识别中转站是否存在模型偷换、截断上下文或降智。",
  },
  {
    q: "如何鉴别 Claude 思维链签名是现签还是复签？",
    a: "掺水检测站解析思维链签名内嵌的 protobuf ch.f21 Unix 时间戳并与采样时刻比对，能识别旧签池随机下发的不同历史签名，同时保留原始续轮与篡改拒绝校验。",
  },
  {
    q: "DeepSeek 原厂鉴定和 Kimi KVV 校验分别查什么？",
    a: "DeepSeek 原厂鉴定核验 Logprobs 透传、prompt_cache_hit/miss_tokens、call_00_ 工具 ID、非法参数软着陆与原生 SSE 帧；Kimi KVV 校验依据官方 Kimi-Vendor-Verifier 核验参数边界、128 字符工具名、正则防截断、严格 json_schema、Prompt Token 基准与 K3 动态工具。",
  },
  {
    q: "在检测站填写 API Key 安全吗？结果会公开或保存多久？",
    a: "API Key 仅在本次检测请求内存中直连你填写的上游地址，绝不写入数据库、公开报告、日志或分享链接；全站报告保留 24 小时后自动清理，公共 API 结果不入全站历史。",
  },
] as const;

const FAQ_JSON_LD = JSON.stringify({
  "@context": "https://schema.org",
  "@type": "FAQPage",
  mainEntity: FAQS.map((item) => ({
    "@type": "Question",
    name: item.q,
    acceptedAnswer: {
      "@type": "Answer",
      text: item.a,
    },
  })),
});

export default function SiteOverview() {
  const { t: tr } = useI18n();
  return (
    <section className="seo-overview" aria-labelledby="seo-overview-title">
      <script
        type="application/ld+json"
        dangerouslySetInnerHTML={{ __html: FAQ_JSON_LD }}
      />
      <div className="seo-overview-head">
        <div>
          <span className="step">{tr("中转站检测说明")}</span>
          <h2 id="seo-overview-title">{tr("关于掺水检测站（chanshui.dev）")}</h2>
        </div>
        <div className="seo-overview-links">
          <Link href="/docs">{tr("浏览公共检测 API")}</Link>
          <Link href="/history">{tr("查询历史检测报告")}</Link>
          <a
            href="https://github.com/kiss-kedaya/chanshui"
            target="_blank"
            rel="noopener noreferrer"
          >
            {tr("GitHub 开源仓库")}
          </a>
        </div>
      </div>
      <p className="seo-overview-lede">
        {tr(
          "开源免费的大模型中转站检测与 API 审计检测站，面向 Claude、DeepSeek、Kimi、GPT、Gemini 等主流接口，用公开可复现的探针核验降智、偷换模型、隐藏注入与协议改写。",
        )}
      </p>
      <div className="seo-pillar-grid">
        {PILLARS.map((item) => (
          <article className="seo-pillar" key={item.num}>
            <div className="seo-pillar-top">
              <small>{item.num}</small>
              <h3>{tr(item.title)}</h3>
            </div>
            <p>{tr(item.body)}</p>
          </article>
        ))}
      </div>
      <div className="seo-faq-wrap">
        <h3 className="seo-faq-heading">{tr("中转站检测常见问题")}</h3>
        <div className="seo-faq-list">
          {FAQS.map((item) => (
            <details className="seo-faq-item" key={item.q}>
              <summary>{tr(item.q)}</summary>
              <p>{tr(item.a)}</p>
            </details>
          ))}
        </div>
      </div>
    </section>
  );
}
