import type { Metadata } from "next";

export const metadata: Metadata = {
  title: {
    absolute: "控制台与自定义指纹管理｜掺水检测站（chanshui.dev）",
  },
  description:
    "掺水检测站（chanshui.dev）内部运维管理控制台，用于管理员登录后查看用户反馈记录、采集和维护自定义模型指纹基线以及核对检测站运行状态，仅供站长使用不对外索引。",
  robots: { index: false, follow: false },
};

export default function AdminLayout({ children }: { children: React.ReactNode }) {
  return children;
}
