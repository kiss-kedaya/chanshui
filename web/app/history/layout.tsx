import type { Metadata } from "next";

export const metadata: Metadata = {
  title: {
    absolute: "全站中转站检测报告与历史审计查询｜掺水检测站（chanshui.dev）",
  },
  description:
    "按 32 位检测 ID 查询与分享 chanshui.dev 掺水检测站全站中转站检测报告，查看模型指纹归因、隐藏注入偏移、缓存命中率、Claude 现签/复签、DeepSeek 原厂鉴定、Kimi KVV 校验及 9 题推理与识图明细。",
  alternates: { canonical: "https://chanshui.dev/history" },
  keywords: [
    "中转站检测报告",
    "检测站历史记录",
    "掺水检测站报告查询",
    "大模型降智报告",
    "Claude 现签报告",
    "DeepSeek 原厂鉴定报告",
    "Kimi KVV 报告",
  ],
  openGraph: {
    type: "website",
    url: "https://chanshui.dev/history",
    siteName: "掺水检测站 · 中转站检测",
    title: "全站中转站检测报告与历史审计查询｜掺水检测站（chanshui.dev）",
    description:
      "查询与导出 chanshui.dev 掺水检测站的全站中转站检测报告，涵盖模型指纹、隐藏注入、Claude 现签、DeepSeek 原厂与 Kimi KVV 校验结果。",
    images: [{ url: "/og-image.png", width: 1200, height: 630, alt: "掺水检测站全站报告查询" }],
  },
  twitter: {
    card: "summary_large_image",
    title: "全站中转站检测报告与历史审计查询｜掺水检测站（chanshui.dev）",
    description:
      "查询与导出 chanshui.dev 掺水检测站的全站中转站检测报告与推理明细。",
    images: ["/og-image.png"],
  },
};

export default function HistoryLayout({ children }: { children: React.ReactNode }) {
  return children;
}
