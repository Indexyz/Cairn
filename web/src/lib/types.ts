export type ProjectStatus = "active" | "stopped" | "blocked" | "completed";

export type WorkerType = "claudecode" | "codex" | "pi" | "mock";
export type TaskType = "reason" | "explore" | "bootstrap";

export interface WorkerModel {
  name: string;
  type: WorkerType;
  task_types: TaskType[];
  max_running: number;
  priority: number;
  env: Record<string, string>;
  /** Live running count reported by the dispatcher, absent when unknown. */
  used?: number;
}

export type MCPTransport = "stdio" | "http" | "sse";

export interface MCPServer {
  name: string;
  type: MCPTransport;
  command: string;
  args: string[];
  env: Record<string, string>;
  url: string;
  headers: Record<string, string>;
  created_at: string;
  updated_at: string;
}

export type AssetKind = "root_domain" | "subdomain" | "ip" | "service" | "app" | "endpoint";
export type AssetCoverage = "untested" | "in_progress" | "tested";

export interface Asset {
  id: string;
  kind: AssetKind;
  value: string;
  parent_id: string | null;
  attrs: Record<string, string>;
  source: string;
  created_at: string;
  updated_at: string;
  intent_ids: string[];
  fact_ids: string[];
  coverage: AssetCoverage;
}

export interface Fact {
  id: string;
  description: string;
  asset_ids?: string[];
}

export interface Intent {
  id: string;
  from: string[];
  to: string | null;
  description: string;
  creator: string;
  worker: string | null;
  last_heartbeat_at: string | null;
  created_at: string;
  concluded_at: string | null;
  asset_ids?: string[];
}

export interface Hint {
  id: string;
  content: string;
  creator: string;
  created_at: string;
}

export interface ProjectReason {
  worker: string;
  trigger: string | null;
  started_at: string;
  last_heartbeat_at: string;
}

export interface ProjectMeta {
  id: string;
  title: string;
  status: ProjectStatus;
  bootstrap_enabled: boolean;
  max_steps: number | null;
  network_allowlist_enabled: boolean;
  network_allowlist: string[];
  schedule_id: string | null;
  created_at: string;
  reason: ProjectReason | null;
}

export interface ProjectSummary extends ProjectMeta {
  fact_count: number;
  intent_count: number;
  working_intent_count: number;
  unclaimed_intent_count: number;
  hint_count: number;
  asset_count?: number;
}

export interface ProjectDetail {
  project: ProjectMeta;
  facts: Fact[];
  intents: Intent[];
  hints: Hint[];
  assets?: Asset[];
}

export interface ServerSettings {
  intent_timeout: number;
  reason_timeout: number;
  max_workers: number;
  max_running_projects: number;
  max_project_workers: number;
}

export interface ModelTestResult {
  ok: boolean;
  status: number | null;
  detail: string;
  endpoint: string;
  duration_ms: number;
}

export type NotificationKind = "discord" | "telegram" | "webhook";
export type NotificationEvent =
  | "project_created"
  | "project_stopped"
  | "project_resumed"
  | "project_blocked"
  | "project_completed"
  | "project_reopened";

export interface NotificationChannelPayload {
  name: string;
  kind: NotificationKind;
  enabled: boolean;
  events: NotificationEvent[];
  config: Record<string, string>;
}

export interface NotificationChannel extends NotificationChannelPayload {
  id: string;
  created_at: string;
  updated_at: string;
}

export interface NotificationTestResult {
  ok: boolean;
  status: number | null;
  detail: string;
  duration_ms: number;
}

export type ScheduleStatus = "created" | "skipped" | "error";

export interface SchedulePayload {
  name: string;
  cron: string;
  timezone: string;
  enabled: boolean;
  title: string;
  origin: string;
  goal: string;
  bootstrap_enabled: boolean;
  max_steps: number | null;
  hints: string[];
}

export interface Schedule extends SchedulePayload {
  id: string;
  next_run_at: string | null;
  last_run_at: string | null;
  last_status: ScheduleStatus | null;
  last_detail: string | null;
  last_project_id: string | null;
  skip_count: number;
  created_at: string;
  updated_at: string;
}

export interface ScheduleRunResult {
  project_id: string;
  skipped: boolean;
  detail: string;
}

export type TimelineEventType =
  | "project_created"
  | "hint_added"
  | "reason_started"
  | "intent_declared"
  | "intent_running"
  | "intent_concluded"
  | "project_completed";

export interface TimelineEvent {
  id: string;
  type: TimelineEventType;
  timestamp: string;
  actor: string;
  title: string;
  meta: string[];
  targetType: "fact" | "intent" | "hints" | "reason";
  targetId: string;
  order: string | number;
  intentId: string | null;
  producedFactId: string | null;
  sourceFactIds: string[];
  isLast?: boolean;
}

export interface Selection {
  type: "fact" | "intent" | "group";
  id: string;
}
