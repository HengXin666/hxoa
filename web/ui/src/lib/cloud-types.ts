// Shapes of the 云 Agent plugin API (/api/cloud-agent/...)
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
  agents: CloudGroupAgent[];
  accounts: CloudAccount[];
}

export interface CloudGroupAgent {
  id: string;
  name: string;
  platform: string;
  account: string;
  /** a session of its account whose token hxoad minted; POST /api/cloud-agent/reconnect takes it */
  reconnect_session?: string;
  reconnectable?: boolean;
  auto_reconnects?: number;
}

/** POST /api/cloud-agent/reconnect */
export interface CloudReconnect {
  account: string;
  session: string;
  message_id?: string;
  task_id?: string;
  /** the pending task the agent resumes once connected */
  resume_of?: string;
  token_id?: string;
  /** a new token was minted because the old one was gone */
  reissued?: boolean;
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

/** GET / PUT /api/cloud-agent/aioa-sync: hxoad reports every cloud-agent dispatch to HX-AIOA's global ledger on the push AIOA registered. */
export interface AioaSync {
  enabled: boolean;
  /** the registered push address the reports ride on; "" before AIOA registered */
  target: string;
  /** reports waiting to go out */
  queued: number;
  /** reports AIOA took since hxoad started */
  pushed: number;
  /** unix ms of the last push that went through */
  last_ok?: number;
  /** unix ms of the last attempt */
  last_try?: number;
  /** why the last attempt failed */
  error?: string;
}
