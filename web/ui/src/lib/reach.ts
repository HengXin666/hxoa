import type { ReachBrief, ReachSample } from "@/lib/api";

export const VIA_TEXT: Record<string, string> = {
  quick: "Cloudflare 快速隧道",
  token: "Cloudflare 固定域名",
  ngrok: "ngrok",
  tailscale: "Tailscale Funnel",
  custom: "自定义命令",
  external: "外部 cloudflared",
  fixed: "固定地址",
  off: "未开启",
};

// unreachable is the newest probe when it failed, so the panel can warn.
export function unreachable(r?: ReachBrief | null): ReachSample | null {
  const l = r?.last;
  return l && !l.ok ? l : null;
}

export function pct(v: number): string {
  if (v < 0) return "-";
  if (v >= 0.9995) return "100%";
  return (v * 100).toFixed(v >= 0.99 ? 2 : 1) + "%";
}

export function ms(v: number): string {
  if (!v) return "-";
  return v >= 1000 ? (v / 1000).toFixed(1) + " s" : v + " ms";
}

// axisMs is a short latency label for chart axes and tooltips.
export function axisMs(v: number): string {
  if (!v) return "0";
  return v >= 1000 ? (v / 1000).toFixed(1).replace(/\.0$/, "") + "s" : Math.round(v) + "ms";
}
