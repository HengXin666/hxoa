import * as React from "react";
import { Loader2 } from "lucide-react";
import { api, type TunnelSettings } from "@/lib/api";
import type { Run } from "@/pages/Dashboard";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

const LINES: { value: "" | "http2" | "quic"; label: string; desc: string }[] = [
  { value: "", label: "自动", desc: "HTTP/2; 检测到 TUN 代理时从网卡直连绕开它" },
  { value: "http2", label: "HTTP/2 跟随系统路由", desc: "TCP, 可经 TUN 代理转发, 适合直连被挡的网络" },
  { value: "quic", label: "QUIC", desc: "UDP, 延迟低, 但很多校园网和代理会丢 UDP" },
];

// LineSelect picks how cloudflared reaches Cloudflare; the public URL stays the same.
export function LineSelect({ mode, value, run }: { mode: string; value: string; run: Run }) {
  return (
    <div className="grid gap-2">
      <h2 className="text-sm font-medium">Cloudflare 线路</h2>
      <div className="flex flex-wrap gap-2">
        {LINES.map((l) => (
          <Button
            key={l.value}
            size="sm"
            variant={value === l.value ? "secondary" : "outline"}
            title={l.desc}
            onClick={() => value !== l.value && run(() => api("POST", "api/tunnel/provider", { mode, protocol: l.value }), "线路已切换: " + l.label)}
          >
            {l.label}
          </Button>
        ))}
      </div>
      <p className="text-muted-foreground text-xs">{LINES.find((l) => l.value === value)?.desc}</p>
    </div>
  );
}

function Shell({ desc, children }: { desc: React.ReactNode; children: React.ReactNode }) {
  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <p className="text-muted-foreground text-sm leading-relaxed">{desc}</p>
      {children}
    </div>
  );
}

export function NgrokForm({ s, run, onDone }: { s: TunnelSettings; run: Run; onDone: () => void }) {
  const [tok, setTok] = React.useState("");
  const [dom, setDom] = React.useState(s.ngrok_domain ?? "");
  const [busy, setBusy] = React.useState(false);
  async function submit() {
    setBusy(true);
    await run(async () => {
      await api("POST", "api/tunnel/provider", { mode: "ngrok", ngrok_token: tok, ngrok_domain: dom });
      setTok("");
      onDone();
    }, "已切换到 ngrok");
    setBusy(false);
  }
  return (
    <Shell
      desc={
        <>
          注册免费的 ngrok 账号, 在 dashboard.ngrok.com 复制 Your Authtoken; Domains 页能领一个免费固定域名, 填上后地址就不再变。走 443 端口, 校园网一般能通。
          hxoad 会自动下载 ngrok。
        </>
      }
    >
      <div className="flex flex-col gap-2 sm:flex-row">
        <Input placeholder="固定域名 (可选), 如 xxx.ngrok-free.app" value={dom} onChange={(e) => setDom(e.target.value)} className="sm:max-w-72" />
        <Input type="password" placeholder={s.ngrok_token ? "authtoken 已保存, 留空不改" : "ngrok authtoken"} value={tok} onChange={(e) => setTok(e.target.value)} />
        <Button onClick={submit} disabled={busy || (!tok && !s.ngrok_token)}>
          {busy && <Loader2 className="animate-spin" />}
          保存并启动
        </Button>
      </div>
    </Shell>
  );
}

const PRESETS = [
  {
    label: "localhost.run (免账号, ssh)",
    command: "ssh -o StrictHostKeyChecking=accept-new -o ServerAliveInterval=30 -o ExitOnForwardFailure=yes -R 80:127.0.0.1:7070 nokey@localhost.run",
    match: "https://[a-z0-9.-]+\\.lhr\\.life",
  },
  { label: "frp 到自己的服务器", command: "frpc -c ~/.config/frpc.toml", match: "" },
];

export function CustomForm({ s, run, onDone }: { s: TunnelSettings; run: Run; onDone: () => void }) {
  const [cmd, setCmd] = React.useState(s.command ?? "");
  const [url, setUrl] = React.useState(s.custom_url ?? "");
  const [match, setMatch] = React.useState(s.url_match ?? "");
  const [busy, setBusy] = React.useState(false);
  async function submit() {
    setBusy(true);
    await run(async () => {
      await api("POST", "api/tunnel/provider", { mode: "custom", command: cmd, custom_url: url, url_match: match });
      onDone();
    }, "已切换到自定义命令");
    setBusy(false);
  }
  return (
    <Shell desc="任何能把 http://127.0.0.1:7070 暴露到公网的命令都行, hxoad 负责常驻和断线重启。公网地址要是 https; 不填就从命令输出里找第一个 https 地址。">
      <div className="flex flex-wrap gap-2">
        {PRESETS.map((p) => (
          <Button
            key={p.label}
            size="sm"
            variant="outline"
            onClick={() => {
              setCmd(p.command);
              setMatch(p.match);
              setUrl("");
            }}
          >
            {p.label}
          </Button>
        ))}
      </div>
      <Input placeholder="命令, 在 bash -lc 里执行" value={cmd} onChange={(e) => setCmd(e.target.value)} className="font-mono" />
      <div className="flex flex-col gap-2 sm:flex-row">
        <Input placeholder="固定公网地址 (可选), https://..." value={url} onChange={(e) => setUrl(e.target.value)} />
        <Input placeholder="从输出取地址的正则 (可选)" value={match} onChange={(e) => setMatch(e.target.value)} className="font-mono" />
        <Button onClick={submit} disabled={busy || !cmd}>
          {busy && <Loader2 className="animate-spin" />}
          保存并启动
        </Button>
      </div>
    </Shell>
  );
}

export function FixedDomainForm({ run, onDone }: { run: Run; onDone: () => void }) {
  const [how, setHow] = React.useState<"auto" | "paste">("auto");
  const [host, setHost] = React.useState("");
  const [tok, setTok] = React.useState("");
  const [busy, setBusy] = React.useState(false);
  async function submit() {
    setBusy(true);
    await run(async () => {
      if (how === "auto") await api("POST", "api/tunnel/auto", { hostname: host, api_token: tok });
      else await api("POST", "api/tunnel/token", { hostname: host, token: tok });
      setTok("");
      onDone();
    }, "固定域名已配置");
    setBusy(false);
  }
  return (
    <div className="bg-card grid gap-4 rounded-xl border p-5">
      <div className="flex gap-1">
        <Button size="sm" variant={how === "auto" ? "secondary" : "ghost"} onClick={() => setHow("auto")}>
          用 API 令牌自动配置
        </Button>
        <Button size="sm" variant={how === "paste" ? "secondary" : "ghost"} onClick={() => setHow("paste")}>
          我已有隧道 token
        </Button>
      </div>
      <p className="text-muted-foreground text-sm leading-relaxed">
        {how === "auto"
          ? "在 Cloudflare 的 My Profile → API Tokens 建一个令牌, 权限给 Cloudflare Tunnel 编辑、DNS 编辑、Zone 读取。hxoad 自动建隧道、写 DNS, 令牌只用这一次, 不保存。"
          : "在 Zero Trust → Networks → Tunnels 新建隧道, Public hostname 指向 http://127.0.0.1:7070, 把安装命令或其中的 token 粘贴进来。"}
      </p>
      <div className="flex flex-col gap-2 sm:flex-row">
        <Input placeholder="域名, 如 oa.example.com" value={host} onChange={(e) => setHost(e.target.value)} className="sm:max-w-64" />
        <Input
          type={how === "auto" ? "password" : "text"}
          placeholder={how === "auto" ? "Cloudflare API 令牌" : "cloudflared ... --token eyJ... 或只粘 token"}
          value={tok}
          onChange={(e) => setTok(e.target.value)}
        />
        <Button onClick={submit} disabled={busy || !tok || (how === "auto" && !host)}>
          {busy && <Loader2 className="animate-spin" />}
          {how === "auto" ? "一键配置" : "保存并启动"}
        </Button>
      </div>
    </div>
  );
}
