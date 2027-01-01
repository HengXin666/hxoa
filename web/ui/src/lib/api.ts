// Relative URLs on purpose: the panel also runs under a sub-path
// (HX-Webx proxies it at /proxy/<name>/), so never start with "/".
export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
    public code?: string,
  ) {
    super(message);
  }
}

export async function api<T = any>(method: string, url: string, body?: unknown): Promise<T> {
  const r = await fetch(url.replace(/^\//, ""), {
    method,
    credentials: "same-origin",
    headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  let j: any = null;
  try {
    j = await r.json();
  } catch {
    throw new ApiError(`服务器返回 ${r.status}`, r.status);
  }
  if (!j.ok) throw new ApiError(j.error || "请求失败", r.status, j.code);
  return j as T;
}

export interface AuthInfo {
  mode: "password" | "none";
  logged_in: boolean;
  user: string;
  username: string;
  has_account: boolean;
  seeded: boolean;
}

export interface WorkerStatus {
  exists: boolean;
  branch: string;
  ahead?: string;
  behind?: string;
  dirty?: string[];
}

export interface CheckState {
  at: string;
  ok: boolean;
  skipped?: boolean;
  failed?: string[];
}

export type PstackLevel = "off" | "hint" | "enforce";

export interface TokenView {
  id: string;
  label: string;
  workspace: string;
  online: boolean;
  bye?: boolean;
  last_seen?: string;
  last_ip?: string;
  ops: number;
  worker?: WorkerStatus;
  check?: CheckState;
  home?: string; // paired token in the workspace's home repo
  auto?: boolean; // made by pairing
  pstack?: PstackLevel; // own override; absent inherits the workspace
  pstack_level: PstackLevel; // resolved
  paths?: string[]; // only these workspace-relative directories; absent is everything
  ro?: boolean; // read only
  kind?: "temp" | "user"; // temp: an agent's connection, folded away while offline
  recycle_at?: string; // when a temp one is reclaimed if it stays idle
}

export interface WorkspaceView {
  id: string;
  name: string;
  path: string;
  workers: boolean;
  exec: boolean;
  no_attach?: boolean; // the owner turned hxoa gh attach off here; on by default
  no_copy_hint?: boolean; // the owner dropped the container copy section from the connection prompt; shown by default
  strict?: boolean; // strict mode: masking leaves no trace, exec only git / gh in a sandbox
  home?: string; // id of the workspace paired as home repo
  home_lib?: boolean; // registered as a home library
  pstack?: PstackLevel; // default for its connections; absent is automatic
  pstack_default: PstackLevel; // resolved
  git: boolean;
  branch?: string;
  online: number;
  tokens: TokenView[];
  no_map?: boolean; // the owner keeps it off the hub: never a placeholder there
  mirror?: Mirror; // made on this hub from a client's placeholder
}

/** A workspace offered by a client; on a mirror, where its lazy fetch is. */
export interface Offer {
  name: string;
  remote?: string;
  branch?: string;
  head?: string;
  git?: boolean;
}

export interface Mirror extends Offer {
  from: string;
  state: "placeholder" | "fetching" | "ready" | "error";
  error?: string;
  at: string;
  used?: string;
}

/** A workspace a sync client has that this hub has not created yet. */
export interface Placeholder extends Offer {
  from: string;
  seen: string;
}

export interface TunnelSettings {
  protocol?: "" | "http2" | "quic";
  ngrok_token: boolean;
  ngrok_domain?: string;
  command?: string;
  custom_url?: string;
  url_match?: string;
  tools: Record<string, boolean>;
}

export interface Tunnel {
  mode: string;
  state: string;
  url?: string;
  error?: string;
  fixed?: boolean;
  fixed_url?: string;
  hostname?: string;
  logs?: string[];
  hint?: string;
  network?: string;
  via: string;
  settings: TunnelSettings;
}

export interface ReachSample {
  at: string;
  via: string;
  ok: boolean;
  ms: number;
  detail?: string;
}

export interface ReachBrief {
  last?: ReachSample | null;
  down_since?: string | null;
  url: string;
}

export interface ReachWindow {
  n: number;
  ok: number;
  avail: number;
  avg_ms: number;
  p50_ms: number;
  p95_ms: number;
  drops: number;
}

export interface ReachHour {
  at: string;
  via: string;
  n: number;
  ok: number;
  avg_ms: number;
  p95_ms: number;
}

export interface ConnHour {
  at: string;
  n: number;
  bad: number;
  net_avg: number;
  net_p95: number;
}

export interface ConnView {
  id: string;
  label: string;
  ws: string;
  client?: string;
  online: boolean;
  gone?: boolean;
  n: number;
  err: number;
  abort: number;
  fail: number;
  ok_rate: number;
  srv_p50: number;
  srv_p95: number;
  net_n: number;
  net_avg: number;
  net_p50: number;
  net_p95: number;
  last_fail?: string;
  fail_at?: string;
  hours: ConnHour[];
}

export interface ReachReport {
  last?: ReachSample;
  down_since?: string;
  recent: ReachSample[];
  paths: { via: string; windows: Record<string, ReachWindow>; last_at: string }[];
  every_s: number;
}

export interface CheckStep {
  name: string;
  ok: boolean;
  detail: string;
  ms?: number;
}

export interface State {
  public_url: string;
  tunnel: Tunnel;
  reach: ReachBrief;
  workspaces: WorkspaceView[];
  placeholders?: Placeholder[];
  server: string;
  home_sync?: HomeSync[];
}

/** A home library checkout hxoad keeps on origin/main. */
export interface HomeSync {
  repo: string;
  name: string;
  at: string;
  branch?: string;
  ahead: number;
  behind: number;
  error?: string;
  skip?: string;
}

export interface Op {
  at: string;
  who: string;
  ws: string;
  op: string;
  target?: string;
  ok: boolean;
  note?: string;
}

export interface AdminToken {
  id: string;
  label: string;
  hint: string;
  created: string;
  last_seen?: string;
  last_ip?: string;
  ops: number;
}

export interface BuildInfo {
  revision?: string;
  time?: string;
  modified?: boolean;
  go?: string;
}

export interface SourceInfo {
  dir: string;
  from: "env" | "setting" | "build" | "exe";
  branch?: string;
  upstream?: string;
  head?: string;
  head_version?: string;
  upstream_version?: string;
  ahead: number;
  behind: number;
  commits?: { hash: string; subject: string }[];
  dirty?: string[];
  built: boolean;
  fetched_at?: string;
  fetch_error?: string;
  ready: boolean;
  reason?: string;
  error?: string;
}

export interface UpdateJob {
  id: string;
  kind: "release" | "source" | "restart";
  state: "running" | "restarting" | "done" | "failed";
  step?: string;
  log: string[];
  error?: string;
  from: string;
  to?: string;
  started: string;
  ended?: string;
}

export interface UpdateInfo {
  current: string;
  latest?: string;
  available: boolean;
  notes?: string;
  running: string;
  error?: string;
  mode: "release" | "source";
  hot?: boolean;
  build: BuildInfo;
  source?: SourceInfo;
  candidates?: string[];
  job?: UpdateJob;
}

/** GET /api/activity: what every agent connected through hxoa is doing (contract section 4). */
/** One git remote of a workspace root as hxoad read it; repo and web only for GitHub. */
export type Remote = { name: string; url: string; host?: string; path?: string; repo?: string; web?: string };

/** remotes: each workspace's git remotes by workspace name (a lane's space), origin first. */
export type Activity = { now: string; agents: AgentActivity[]; monitor?: ActMonitor; remotes?: Record<string, Remote[]> };

/** Overview section of a lane, worked out by hxoad: why is lane | conn | space for a dismissal, plan | merged | closed | bye when done, idle when archived; at is the dismissal or the lane's last move. */
export type ActFate = { status: "active" | "done" | "archived" | "dismissed"; why?: string; at: string; hidden?: boolean; revived?: boolean };

/** GitHub check rollup of the lane's PR; url is the first failing run, else the checks page; inferred when gh is unavailable. */
export type ActCI = {
  repo: string;
  num: number;
  state: "pass" | "fail" | "pending" | "none";
  pass: number;
  fail: number;
  pending: number;
  skip: number;
  url: string;
  inferred?: boolean;
  at: string;
};

/** Owner's monitor settings; hidden lists dismissed connections (conn:<tok>) and workspaces (space:<name>). */
export type ActMonitor = { hidden: { key: string; at: string }[]; done_hide_min: number; idle_archive_min: number };

export type AgentActivity = {
  /** `${tok}:${agent}`, stable */
  id: string;
  ws: string;
  home: boolean;
  tok: string;
  /** token identity name */
  label: string;
  /** sub-agent name from HXOA_AGENT / --as, may be "" */
  agent: string;
  /** login session; parallel sessions on one token are separate lanes; absent before client 2.19 */
  session?: string;
  /** the connection's own workspace and its root; ws is the one the last request touched (-H goes to the home repo) */
  space?: string;
  root?: string;
  /** client version, absent before 2.18 */
  client?: string;
  pstack?: "enforce" | "hint" | "off" | "";
  attach?: boolean;
  /** worker branch, absent in direct mode */
  branch?: string;
  /** working: running exec or an op within 2 min; idle: 2 to 30 min; quiet: over 30 min */
  state: "working" | "idle" | "quiet";
  current?: { op: string; target: string; since: string };
  plan?: { steps: string[]; done: number; at: string };
  ckpt?: { phase: string; decision: string; result?: string; at: string };
  ops: number;
  writes: number;
  /** recently written files, newest first, at most 30 */
  files: string[];
  /** "area/name" */
  repos: string[];
  started: string;
  last: string;
  /** last 40, newest first; id is unique and stable; dur is ms for exec */
  recent: { id: number; at: string; op: string; act?: string; target: string; dur?: number; ok?: boolean }[];
  /** ops per minute over the last 30 minutes, oldest first */
  spark: number[];
  /** checkpoints and failures since the lane began */
  ckpts: number;
  fails: number;
  /** open reasons the owner should look, oldest first */
  attention: Attn[];
  /** the latest failure, kept after it is resolved */
  last_err?: Attn;
  fate?: ActFate;
  ci?: ActCI;
  /** issues and pull requests it works on, newest mention first; title and state empty until GitHub answers */
  links: ActLink[];
  /** what it has been doing, oldest first; the last one is the current phase. End is its latest signal. */
  phases: ActPhase[];
  /** review phases begun, and times it went back to writing after a review or a push */
  reviews: number;
  reworks: number;
  /** its todo: done steps, the current one, then pending items */
  steps: ActStep[];
  /** its structured plan with the revision history; absent until declared with hxoa plan */
  spec?: ActSpec;
};

export type PlanItem = { id: string; title: string; how: string; files?: string[]; check: string };

/** One plan version: the user input it answers, why, and what changed against the version before. */
export type PlanRev = {
  v: number;
  at: string;
  input?: string;
  reason?: string;
  nochange?: boolean;
  added?: string[];
  dropped?: string[];
  changed?: string[];
  moved?: boolean;
};

/** pending: a user input no revision answered yet */
export type ActSpec = { issue: string; arch: string; v: number; revs: PlanRev[]; pending?: string };

/** slow: far slower than the lane's other items; off_files: wrote outside the planned files; unplanned: activity under no item */
export type Drift = "slow" | "off_files" | "unplanned";

/** n counts by kind (cmd, read, write, test, test_fail, build, build_fail, commit, rework, or any later kind); top is the most frequent items of a kind */
export type StepStats = { n: Record<string, number>; top?: Record<string, { v: string; n: number; fail?: number }[]> };

/** src: ckpt (closed by a checkpoint), plan (a planned item), phase (no checkpoint yet, a derived phase), loose (activity under no plan item) */
export type ActStep = {
  /** structured plan item id, with the item as planned and the versions that added and last changed it */
  id?: string;
  plan?: PlanItem;
  v?: number;
  cv?: number;
  drift?: Drift[];
  /** written files outside the planned ones */
  off?: string[];
  title?: string;
  note?: string;
  state: "done" | "current" | "pending" | "blocked" | "dropped";
  src: "ckpt" | "plan" | "phase" | "loose";
  phase?: PhaseKind;
  start?: string;
  end?: string;
  stats?: StepStats;
  summary?: string;
};

export type PhaseKind = "read" | "code" | "verify" | "review" | "rework" | "ship" | "merge" | "blocked";

/** hint: a checkpoint named the phase; otherwise it was worked out from reads, writes and commands */
export type ActPhase = { phase: PhaseKind; start: string; end: string; n: number; fail?: number; detail?: string; hint?: boolean };

/** diagram: the GitHub attachment URL of the first SVG in an issue body */
export type ActLink = {
  repo: string;
  num: number;
  kind?: "issue" | "pr";
  title?: string;
  state?: "open" | "closed" | "merged";
  url: string;
  at: string;
  diagram?: string;
};

export type AttnKind = "exec_failed" | "gate_failed" | "skip_check" | "denied" | "long_exec" | "stalled" | "copy_offline";
export type Attn = { kind: AttnKind; at: string; text: string };

/** GET /api/gh-app: the GitHub App the agents' gh and git act as. Never carries the token or the key, only the key's path */
export type GhApp = {
  configured: boolean;
  path: string;
  data_dir: string;
  error?: string;
  app?: { app_id: number; slug: string; installation_id: number; account: string; bot: string; bot_email: string; key_path: string };
  token?: { expires: string; all: boolean; repos?: string[] };
  /** who the bot's commits and squash merges credit with Co-authored-by; coauthors_default: the owner's gh login */
  coauthors?: string[];
  coauthors_default: boolean;
  /** Apps of roles other than author (hxoad gh-app set --role) */
  roles?: { role: string; path: string; app?: GhAppInfo; ok: boolean; error?: string }[];
  /** every identity gh reads are spread over, with what GitHub last said about its limits */
  pool?: { name: string; roles?: string[]; weight: number; reserve: number; usage: Record<string, GhUsage> }[];
};

export type GhAppInfo = { app_id: number; slug: string; installation_id: number; account: string; bot: string; bot_email: string; key_path: string };
export type GhUsage = { limit: number; remaining: number; reset: string; at: string };

/** One BotArk gateway of the cloud-agent plugin; its token never comes back. health / error only with ?health=1. */
export interface CloudGateway {
  id: string;
  name: string;
  base: string;
  added_at: number;
  health?: { ok: boolean; version?: string };
  error?: string;
}

export interface CloudQuota {
  id: string;
  label: string;
  used: number;
  limit: number;
  unit: string;
  percent: number;
  /** unix seconds or an ISO time */
  reset_at?: number | string;
}

export interface CloudAccount {
  id: string;
  name: string;
  platform: string;
  status: string;
  locked_remote: boolean;
  quota: CloudQuota[];
  quota_error?: string;
}

export interface CloudGroup {
  id: string;
  name: string;
  /** may be dispatched by agents; every group is allowed while the allowlist is unset */
  allowed: boolean;
  agents: { id: string; name: string; platform: string; account: string }[];
  accounts: CloudAccount[];
}

/** GET /api/cloud-agent/gateways/{id}/workspace and the PUT .../groups answer */
export interface CloudWorkspace {
  groups: CloudGroup[];
  ungrouped: CloudGroup;
  /** unix seconds */
  quota_at: number;
  quota_error?: string;
}

export interface CloudAgent {
  enabled: boolean;
  gateways: CloudGateway[];
}
