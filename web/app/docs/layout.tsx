import type { Metadata } from "next";

export const metadata: Metadata = {
  title: {
    absolute: "公共中转站检测 API 文档与 OpenAPI 3.1｜掺水检测站（chanshui.dev）",
  },
  description:
    "掺水检测站（chanshui.dev）免费公共中转站检测 API 文档（OpenAPI 3.1），支持脚本与编程 Agent 异步调用，涵盖指纹归因、注入大小、缓存读写、Claude 思维链、DeepSeek 原厂鉴定、Kimi KVV、GPT 官方协议与鹈鹕画图等 14 个检测板块。",
  alternates: { canonical: "https://chanshui.dev/docs" },
  keywords: [
    "中转站检测 API",
    "检测站接口文档",
    "掺水检测站 API",
    "OpenAPI 3.1",
    "大模型降智检测接口",
    "DeepSeek 原厂鉴定 API",
    "Kimi KVV API",
  ],
  openGraph: {
    type: "website",
    url: "https://chanshui.dev/docs",
    siteName: "掺水检测站 · 中转站检测",
    title: "公共中转站检测 API 文档与 OpenAPI 3.1｜掺水检测站（chanshui.dev）",
    description:
      "面向脚本与编程 Agent 的免费公共中转站检测 API，支持 14 个检测板块与 OpenAPI 3.1 规范，结果留存 30 天且不入全站历史。",
    images: [{ url: "/og-image.png", width: 1200, height: 630, alt: "掺水检测站公共 API 文档" }],
  },
  twitter: {
    card: "summary_large_image",
    title: "公共中转站检测 API 文档与 OpenAPI 3.1｜掺水检测站（chanshui.dev）",
    description:
      "面向脚本与编程 Agent 的免费公共中转站检测 API，支持 14 个检测板块与 OpenAPI 3.1 规范。",
    images: ["/og-image.png"],
  },
};

export default function DocsLayout({ children }: { children: React.ReactNode }) {
  return children;
}
