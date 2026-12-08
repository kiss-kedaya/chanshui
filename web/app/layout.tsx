import "./globals.css";
import "./styles/home.css";
import "./styles/report.css";
import "./styles/docs-admin.css";
import TopBar from "@/components/TopBar";
import DeepCheckBanner from "@/components/DeepCheckBanner";
import { SkipLink } from "@/components/LanguageMenu";
import Sidebar from "@/components/Sidebar";
import { I18nProvider } from "@/lib/i18n";
import type { Metadata, Viewport } from "next";

export const viewport: Viewport = {
  width: "device-width",
  initialScale: 1,
  viewportFit: "cover",
};

export const metadata: Metadata = {
  metadataBase: new URL("https://chanshui.dev"),
  title: {
    default: "中转站检测｜掺水检测站（chanshui.dev）- Claude/DeepSeek/Kimi 降智与原厂审计",
    template: "%s｜中转站检测 · 掺水检测站（chanshui.dev）",
  },
  description:
    "掺水检测站（chanshui.dev）是开源免费的大模型中转站检测与 API 接口审计检测站。支持一键测试中转站降智、隐藏提示词注入、Claude 思维链现签/复签与缓存读写、DeepSeek 原厂 Key 鉴定、Kimi KVV 校验、模型指纹归因与推理识图评测，API Key 仅内存单次使用不落盘。",
  applicationName: "掺水检测站",
  keywords: [
    "中转站检测",
    "检测站",
    "掺水检测站",
    "掺水？",
    "chanshui.dev",
    "大模型中转站检测",
    "AI中转站检测",
    "中转站降智检测",
    "模型检测站",
    "API中转站审计",
    "Claude 现签复签检测",
    "DeepSeek 原厂Key鉴定",
    "Kimi KVV 校验",
    "模型指纹归因",
  ],
  authors: [{ name: "chanshui.dev", url: "https://github.com/kiss-kedaya/chanshui" }],
  creator: "chanshui.dev",
  publisher: "掺水检测站",
  manifest: "/manifest.webmanifest",
  icons: {
    icon: [
      { url: "/icon.svg", type: "image/svg+xml" },
      { url: "/favicon.ico", sizes: "16x16 32x32 48x48" },
      { url: "/icon-192.png", sizes: "192x192", type: "image/png" },
      { url: "/icon-512.png", sizes: "512x512", type: "image/png" },
    ],
    shortcut: "/favicon.ico",
    apple: [{ url: "/apple-touch-icon.png", sizes: "180x180", type: "image/png" }],
  },
  alternates: { canonical: "https://chanshui.dev/" },
  openGraph: {
    type: "website",
    url: "https://chanshui.dev/",
    siteName: "掺水检测站 · 中转站检测",
    title: "中转站检测｜掺水检测站（chanshui.dev）- 大模型降智与原厂审计",
    description:
      "开源免费大模型中转站检测站：一键核验模型指纹归因、隐藏提示词注入、Claude 现签/复签与缓存读写、DeepSeek 原厂 Key 鉴定、Kimi KVV 校验与推理识图表现。",
    locale: "zh_CN",
    alternateLocale: ["en_US", "zh_TW", "ja_JP", "ko_KR", "ru_RU"],
    images: [
      {
        url: "/og-image.png",
        width: 1200,
        height: 630,
        alt: "掺水检测站（chanshui.dev）— 大模型中转站检测与降智审计",
      },
    ],
  },
  twitter: {
    card: "summary_large_image",
    title: "中转站检测｜掺水检测站（chanshui.dev）- 大模型降智与原厂审计",
    description:
      "开源免费大模型中转站检测站：模型指纹归因、隐藏注入、Claude 现签复签、DeepSeek 原厂鉴定、Kimi KVV 校验与推理识图评测。",
    images: ["/og-image.png"],
  },
  robots: {
    index: true,
    follow: true,
    googleBot: {
      index: true,
      follow: true,
      "max-snippet": -1,
      "max-image-preview": "large",
      "max-video-preview": -1,
    },
  },
};

const SITE_JSON_LD = JSON.stringify({
  "@context": "https://schema.org",
  "@graph": [
    {
      "@type": "WebSite",
      "@id": "https://chanshui.dev/#website",
      url: "https://chanshui.dev/",
      name: "掺水检测站",
      alternateName: ["中转站检测", "掺水？模型检测站", "模型检测站", "chanshui.dev", "Chanshui"],
      description:
        "开源免费的大模型中转站检测与 API 接口审计检测站，支持降智检测、模型指纹归因、隐藏注入、Claude 现签复签、DeepSeek 原厂鉴定与 Kimi KVV 校验。",
      inLanguage: ["zh-CN", "en", "zh-Hant", "ja", "ko", "ru"],
      sameAs: ["https://github.com/kiss-kedaya/chanshui"],
    },
    {
      "@type": "WebApplication",
      "@id": "https://chanshui.dev/#app",
      name: "掺水检测站（chanshui.dev）",
      alternateName: "大模型中转站检测站",
      url: "https://chanshui.dev/",
      applicationCategory: "DeveloperApplication",
      operatingSystem: "Any",
      isAccessibleForFree: true,
      offers: { "@type": "Offer", price: "0", priceCurrency: "USD" },
      featureList: [
        "大模型中转站降智与模型指纹归因（数字与行为双基线）",
        "隐藏系统提示词注入与计费前缀偏移测算",
        "Claude 思维链 protobuf ch.f21 现签/复签鉴别与 17 项协议严格性",
        "DeepSeek 官方原厂 API Key 鉴定",
        "Kimi Vendor Verifier (KVV) 供应商合规校验",
        "前缀缓存读写、工具调用、联网证据、9 题编码推理与动态 K 线识图",
        "免费 OpenAPI 3.1 公共中转站检测接口",
      ],
      sameAs: ["https://github.com/kiss-kedaya/chanshui"],
    },
  ],
});

const PRE_PAINT_SCRIPT =
  "try{var d=document.documentElement,t=JSON.parse(localStorage.getItem('chanshui-theme')||'{}'),a=t.accent==='orange'?'orange':t.accent==='mint'?'mint':'mono',m=t.mode==='dark'?'dark':'light';d.dataset.accent=a;d.dataset.mode=m;d.style.colorScheme=m;var s=localStorage.getItem('chanshui-lang'),l=s==='zh'||s==='zh-Hant'||s==='en'||s==='ja'||s==='ko'||s==='ru'?s:'';if(!l){var nav=navigator.languages&&navigator.languages.length?navigator.languages:[navigator.language||'zh'];for(var i=0;i<nav.length;i++){var n=String(nav[i]).toLowerCase();if(n.indexOf('zh')===0){l=/hant|tw|hk|mo/.test(n)?'zh-Hant':'zh';break}if(n.indexOf('en')===0){l='en';break}if(n.indexOf('ja')===0){l='ja';break}if(n.indexOf('ko')===0){l='ko';break}if(n.indexOf('ru')===0){l='ru';break}}if(!l)l='zh'}d.dataset.lang=l;d.lang=l==='zh'?'zh-CN':l}catch{}";

export default function RootLayout({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <html lang="zh-CN" data-accent="mono" data-mode="light" suppressHydrationWarning>
      <head>
        <meta httpEquiv="Content-Type" content="text/html; charset=utf-8" />
        <script
          type="application/ld+json"
          dangerouslySetInnerHTML={{ __html: SITE_JSON_LD }}
        />
        <script dangerouslySetInnerHTML={{ __html: PRE_PAINT_SCRIPT }} />
        <script
          dangerouslySetInnerHTML={{
            __html:
              "window.addEventListener('error',function(e){var t=e.target;if(!t||t.tagName!=='SCRIPT'||!t.src||t.src.indexOf('/_next/static/chunks/')<0)return;var k='chanshui-chunk-reload-at';var last=Number(sessionStorage.getItem(k))||0;if(Date.now()-last<60000)return;sessionStorage.setItem(k,String(Date.now()));location.reload()},true)",
          }}
        />
      </head>
      <body>
        <I18nProvider>
          <SkipLink />
          <Sidebar />
          <main className="main" id="main-content">
            <TopBar />
            <DeepCheckBanner />
            <div className="main-stage">{children}</div>
          </main>
        </I18nProvider>
      </body>
    </html>
  );
}
