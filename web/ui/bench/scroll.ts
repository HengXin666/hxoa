// Scroll bench for the panel's library lists: serves a built panel (vite build --outDir <dir>) with
// fixture state at the owner's scale, opens the home library page in headless Chromium, then
//   idle:   main-thread task time per 3 s poll while nobody touches the page
//   main:   frame times and long tasks while wheel-scrolling the connection list through polls
//   aside:  the same for the workspace tree on the left
//   rows:   tree rows in the DOM
// Usage: node bench/scroll.ts <built dir> [--projects 40 --sessions 30 --temp 20 --churn 2] [--cpu 1] [--secs 9] [--json out.json] [--shot out.png] [--profile idle.cpuprofile] [--assert]
// CHROME=<path> picks the browser, otherwise chromium / google-chrome on PATH.
import { createServer } from "node:http";
import { readFileSync, existsSync, writeFileSync, mkdirSync } from "node:fs";
import { join, extname, dirname } from "node:path";
import { execSync } from "node:child_process";
import { chromium } from "playwright-core";
import { state, ops, type Size } from "./fixture.ts";

const args = process.argv.slice(2);
const dir = args[0];
const opt = (k: string, d: number) => {
  const i = args.indexOf("--" + k);
  return i >= 0 ? Number(args[i + 1]) : d;
};
const str = (k: string) => {
  const i = args.indexOf("--" + k);
  return i >= 0 ? args[i + 1] : undefined;
};
if (!dir || !existsSync(join(dir, "index.html"))) {
  console.error("usage: node bench/scroll.ts <built panel dir> [...]");
  process.exit(2);
}
const size: Size = { projects: opt("projects", 40), sessions: opt("sessions", 30), temp: opt("temp", 20), churn: opt("churn", 2) };
const secs = opt("secs", 9);
const cpu = opt("cpu", 1);
const POLL = 3000;

const t0 = Date.now();
const tick = () => Math.floor((Date.now() - t0) / POLL);
const types: Record<string, string> = { ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".woff2": "font/woff2", ".html": "text/html" };
const server = createServer((req, res) => {
  const url = (req.url ?? "/").split("?")[0];
  const api = url.match(/\/api\/([\w/-]+)$/);
  if (api) {
    res.setHeader("Content-Type", "application/json");
    const now = Date.now();
    const body =
      api[1] === "state"
        ? state(size, tick(), now)
        : api[1] === "ops"
          ? ops(size, tick(), now)
          : api[1] === "auth"
            ? { ok: true, mode: "none", logged_in: true, user: "bench", username: "bench", has_account: false, seeded: false }
            : api[1] === "update"
              ? { ok: true, update: null }
              : { ok: true };
    return res.end(JSON.stringify(body));
  }
  const asset = url.match(/\/(assets\/.+)$/);
  const file = asset ? join(dir, asset[1]) : join(dir, "index.html");
  if (!existsSync(file)) {
    res.statusCode = 404;
    return res.end();
  }
  res.setHeader("Content-Type", types[extname(file)] ?? "application/octet-stream");
  // hxoad gives index.html a <base> per path; the bench serves the panel at the root
  res.end(asset ? readFileSync(file) : readFileSync(file, "utf8").replace("<head>", '<head><base href="/" />'));
});
await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
const port = (server.address() as { port: number }).port;

const which = (c: string) => {
  try {
    return execSync(`command -v ${c}`, { stdio: ["ignore", "pipe", "ignore"] })
      .toString()
      .trim();
  } catch {
    return "";
  }
};
const exe = process.env.CHROME || which("chromium") || which("chromium-browser") || which("google-chrome");
const browser = await chromium.launch({ executablePath: exe || undefined, args: ["--disable-gpu", "--force-color-profile=srgb"] });
const page = await browser.newPage({ viewport: { width: 1440, height: 1000 }, colorScheme: "dark" });
const cdp = await page.context().newCDPSession(page);
await cdp.send("Performance.enable");
if (cpu > 1) await cdp.send("Emulation.setCPUThrottlingRate", { rate: cpu });

await page.addInitScript(() => {
  const w = window as any;
  w.__long = [];
  new PerformanceObserver((l) => l.getEntries().forEach((e) => w.__long.push({ at: e.startTime, ms: e.duration }))).observe({
    type: "longtask",
    buffered: true,
  });
  // rAF only while a scroll is measured, so the idle numbers are the page's own work
  w.__frames = null;
  w.__track = () => {
    w.__frames = [];
    const loop = (t: number) => {
      if (!w.__frames) return;
      w.__frames.push(t);
      requestAnimationFrame(loop);
    };
    requestAnimationFrame(loop);
  };
});
await page.goto(`http://127.0.0.1:${port}/ws/home`);
await page.waitForSelector("[role=treeitem]", { timeout: 30000 });
await page.waitForTimeout(POLL + 500); // first poll lands, fonts settle

const taskSecs = async () => {
  const { metrics } = await cdp.send("Performance.getMetrics");
  return metrics.find((m: { name: string }) => m.name === "TaskDuration")!.value as number;
};
const pct = (xs: number[], p: number) => {
  if (!xs.length) return 0;
  const s = [...xs].sort((a, b) => a - b);
  return s[Math.min(s.length - 1, Math.floor((p / 100) * s.length))];
};
const r1 = (x: number) => Math.round(x * 10) / 10;

async function idle() {
  const prof = str("profile");
  if (prof) {
    await cdp.send("Profiler.enable");
    await cdp.send("Profiler.start");
  }
  const a = await taskSecs();
  await page.waitForTimeout(secs * 1000);
  const b = await taskSecs();
  if (prof) writeFileSync(prof, JSON.stringify((await cdp.send("Profiler.stop")).profile));
  return { task_ms_per_poll: r1(((b - a) * 1000) / ((secs * 1000) / POLL)) };
}

async function scroll(selector: string) {
  const box = await page.locator(selector).first().boundingBox();
  if (!box) throw new Error("no " + selector);
  await page.mouse.move(box.x + box.width / 2, box.y + Math.min(box.height / 2, 400));
  await page.evaluate((sel) => {
    const w = window as any;
    document.querySelector(sel)!.scrollTop = 0;
    w.__long = [];
    w.__track();
  }, selector);
  const end = Date.now() + secs * 1000;
  let dy = 80;
  while (Date.now() < end) {
    await page.mouse.wheel(0, dy);
    await page.waitForTimeout(16);
    const edge = await page.evaluate((sel) => {
      const el = document.querySelector(sel)!;
      return el.scrollTop <= 0 ? -1 : el.scrollTop + el.clientHeight >= el.scrollHeight - 2 ? 1 : 0;
    }, selector);
    if (edge === 1) dy = -80;
    if (edge === -1) dy = 80;
  }
  const { frames, long } = await page.evaluate(() => {
    const w = window as any;
    const f = w.__frames as number[];
    w.__frames = null;
    return { frames: f, long: w.__long as { ms: number }[] };
  });
  const gaps = frames.slice(1).map((t, i) => t - frames[i]);
  return {
    frames: gaps.length,
    frame_p50: r1(pct(gaps, 50)),
    frame_p95: r1(pct(gaps, 95)),
    frame_p99: r1(pct(gaps, 99)),
    frame_max: r1(Math.max(0, ...gaps)),
    janky_frames: gaps.filter((g) => g > 50).length,
    long_tasks: long.length,
    blocking_ms: r1(long.reduce((s, l) => s + Math.max(0, l.ms - 50), 0)),
    longest_task: r1(Math.max(0, ...long.map((l) => l.ms))),
  };
}

const rows = await page.evaluate(() => ({
  tree_rows: document.querySelectorAll("main [role=treeitem]").length,
  aside_rows: document.querySelectorAll("aside nav button, aside nav [title]").length,
  dom_nodes: document.getElementsByTagName("*").length,
}));
const shot = str("shot");
if (shot) {
  await page.evaluate(() => {
    const h = [...document.querySelectorAll("main h3")].find((e) => e.textContent?.includes("来自项目的连接"));
    const main = document.querySelector("main")!;
    if (h) main.scrollTop += h.getBoundingClientRect().top - main.getBoundingClientRect().top - 120;
  });
  await page.waitForTimeout(300);
  await page.screenshot({ path: shot });
}
const result = {
  size,
  cpu,
  secs,
  rows,
  idle: await idle(),
  main: await scroll("main"),
  aside: await scroll("aside nav"),
  checks: await checks(),
};
console.log(JSON.stringify(result, null, 2));
// Behavior the windowing must keep: every project is reachable, and one folded away stays folded after it
// scrolls out of view (its Tree unmounts) and back
async function checks() {
  const errs: string[] = [];
  const main = page.locator("main");
  const last = `p${size.projects - 1}`;
  await main.evaluate((el) => (el.scrollTop = el.scrollHeight));
  await page.waitForTimeout(300);
  if (!(await page.locator(`[role=treeitem][data-id="p:${last}"]`).isVisible())) errs.push(`project ${last} not shown at the bottom`);
  await main.evaluate((el) => (el.scrollTop = 0));
  await page.waitForTimeout(300);
  const first = page.locator('[role=treeitem][data-id="p:p0"]');
  await first.scrollIntoViewIfNeeded();
  await first.click();
  await page.waitForTimeout(400);
  if ((await first.getAttribute("aria-expanded")) !== "false") errs.push("project p0 did not fold");
  await main.evaluate((el) => (el.scrollTop = el.scrollHeight));
  await page.waitForTimeout(300);
  await main.evaluate((el) => (el.scrollTop = 0));
  await page.waitForTimeout(300);
  await first.scrollIntoViewIfNeeded();
  if ((await first.getAttribute("aria-expanded")) !== "false") errs.push("project p0 unfolded itself after scrolling away and back");
  return errs;
}
const out = str("json");
if (out) {
  mkdirSync(dirname(out), { recursive: true });
  writeFileSync(out, JSON.stringify(result, null, 2));
}
await browser.close();
server.close();

if (args.includes("--assert")) {
  // Budgets sit well under what the unvirtualized list cost at this size (before/after in the PR that
  // added this bench): a poll costs little, scrolling through polls barely blocks, the DOM holds a screenful of rows
  const fails: string[] = [];
  if (result.idle.task_ms_per_poll > 200) fails.push(`idle poll ${result.idle.task_ms_per_poll} ms > 200 ms`);
  for (const k of ["main", "aside"] as const) {
    if (result[k].blocking_ms > 150) fails.push(`${k}: blocking ${result[k].blocking_ms} ms > 150 ms`);
    if (result[k].longest_task > 150) fails.push(`${k}: longest task ${result[k].longest_task} ms > 150 ms`);
  }
  if (result.rows.tree_rows > 200) fails.push(`${result.rows.tree_rows} tree rows in the DOM > 200`);
  fails.push(...result.checks);
  if (fails.length) {
    console.error("FAIL\n" + fails.join("\n"));
    process.exit(1);
  }
  console.error("ok");
}
