import type { Agent, AgentQuotaResponse, AgentQuotaWindow, AgentRuntime, AgentTask } from "@multica/core/types";
import { deriveAgentAvailability } from "@multica/core/agents";
import { quotaAccountKey } from "@multica/core/workspace/features";

/**
 * Pure model behind the global agent status bar (DEMO1-1105).
 *
 * Input is the same workspace task snapshot that powers every presence dot
 * (every active task plus each agent's most recent terminal task), so the bar
 * never disagrees with the rest of the app and costs no extra request.
 */

export type ActivePhase = "running" | "queued" | "waiting" | "deferred";

export interface ActiveTaskRow {
  task: AgentTask;
  phase: ActivePhase;
  /** Millis since the phase began (started_at for running, created_at otherwise). */
  elapsedMs: number;
}

export interface RecentTaskRow {
  task: AgentTask;
  /** Millis since completion. */
  agoMs: number;
}

export interface AgentStatusSummary {
  running: ActiveTaskRow[];
  pending: ActiveTaskRow[];
  /** Agents whose latest terminal task failed within the recent window. */
  recentFailures: RecentTaskRow[];
  /** Latest terminal tasks within the recent window, newest first. */
  recent: RecentTaskRow[];
  /** Agent ids with at least one running task, in first-seen order. */
  workingAgentIds: string[];
  /** Non-archived agents whose runtime is unreachable. */
  offlineAgentIds: string[];
}

export const RECENT_WINDOW_MS = 24 * 60 * 60 * 1000;
const MAX_RECENT = 6;

function phaseOf(status: AgentTask["status"]): ActivePhase | null {
  switch (status) {
    case "running":
      return "running";
    case "queued":
    case "dispatched":
      return "queued";
    case "waiting_local_directory":
      return "waiting";
    case "deferred":
      return "deferred";
    default:
      return null;
  }
}

function ms(iso: string | null | undefined): number | null {
  if (!iso) return null;
  const v = Date.parse(iso);
  return Number.isNaN(v) ? null : v;
}

export function buildAgentStatusSummary(args: {
  snapshot: readonly AgentTask[];
  agents: readonly Agent[];
  runtimes: readonly AgentRuntime[];
  now: number;
}): AgentStatusSummary {
  const { snapshot, agents, runtimes, now } = args;
  const live = new Map<string, Agent>();
  for (const a of agents) if (!a.archived_at) live.set(a.id, a);

  const running: ActiveTaskRow[] = [];
  const pending: ActiveTaskRow[] = [];
  const recent: RecentTaskRow[] = [];
  const workingAgentIds: string[] = [];

  for (const task of snapshot) {
    // Tasks of archived or unknown agents never read as live.
    if (!live.has(task.agent_id)) continue;
    const phase = phaseOf(task.status);
    if (phase) {
      const since =
        phase === "running"
          ? (ms(task.started_at) ?? ms(task.dispatched_at) ?? ms(task.created_at))
          : ms(task.created_at);
      const row: ActiveTaskRow = {
        task,
        phase,
        elapsedMs: since === null ? 0 : Math.max(0, now - since),
      };
      if (phase === "running") {
        running.push(row);
        if (!workingAgentIds.includes(task.agent_id)) workingAgentIds.push(task.agent_id);
      } else {
        pending.push(row);
      }
      continue;
    }
    const done = ms(task.completed_at) ?? ms(task.created_at);
    if (done === null || now - done > RECENT_WINDOW_MS) continue;
    recent.push({ task, agoMs: Math.max(0, now - done) });
  }

  // Longest-running first; for pending, deferred (scheduled) tasks go last.
  running.sort((a, b) => b.elapsedMs - a.elapsedMs);
  const pendingRank: Record<ActivePhase, number> = { running: 0, queued: 0, waiting: 1, deferred: 2 };
  pending.sort(
    (a, b) => pendingRank[a.phase] - pendingRank[b.phase] || b.elapsedMs - a.elapsedMs,
  );
  recent.sort((a, b) => a.agoMs - b.agoMs);

  const runtimesById = new Map(runtimes.map((r) => [r.id, r]));
  const offlineAgentIds: string[] = [];
  for (const a of live.values()) {
    const rt = runtimesById.get(a.runtime_id) ?? null;
    if (deriveAgentAvailability(rt, now) === "offline") offlineAgentIds.push(a.id);
  }

  return {
    running,
    pending,
    recentFailures: recent.filter((r) => r.task.status === "failed"),
    recent: recent.slice(0, MAX_RECENT),
    workingAgentIds,
    offlineAgentIds,
  };
}

/** Compact elapsed label: 45s, 12m, 3h 5m, 2d. */
export function formatCompactDuration(msValue: number): string {
  const s = Math.max(0, Math.floor(msValue / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
  return `${Math.floor(h / 24)}d`;
}

// ---------------------------------------------------------------------------
// Subscription quota via GET /api/agent-quota.

export type QuotaLevel = "ok" | "low" | "out";

export const QUOTA_PROVIDER_LABELS = {
  claude: "Claude",
  codex: "Codex",
  copilot: "Copilot",
  gemini: "Gemini",
  stepfun: "StepFun Step 5",
  antigravity: "Antigravity",
} as const satisfies Record<string, string>;

export function quotaProviderLabel(provider: string, fallback = provider): string {
  return (QUOTA_PROVIDER_LABELS as Record<string, string>)[provider] ?? fallback;
}


/** Below this percentage left a window reads as "low". */
export const QUOTA_LOW_PERCENT = 20;

export function quotaLevel(remaining: number): QuotaLevel {
  if (remaining <= 0) return "out";
  if (remaining < QUOTA_LOW_PERCENT) return "low";
  return "ok";
}

// The limit is a percentage of the whole window. Use the same reading for
// color, label and fill, including providers which only report a balance.
export function quotaConsumption(remaining: number) {
  const used = Math.min(100, Math.max(0, 100 - remaining));
  // Preserve both endpoints: a small balance can still fund work.
  const percent = used > 0 && used < 1 ? "<1" : used > 99 && used < 100 ? ">99" : Math.round(used);
  return { used, percent, level: quotaLevel(remaining) };
}

export function costAllowance(usage: NonNullable<NonNullable<AgentQuotaResponse["providers"]>["stepfun"]>["usage"]) {
  if (!usage || usage.unlimited || usage.total === undefined || usage.total <= 0) return null;
  const { total } = usage;
  const remaining = usage.remaining ?? (usage.used === undefined ? null : total - usage.used);
  if (remaining === null || !Number.isFinite(remaining)) return null;
  return { total, used: usage.used ?? Math.max(0, total - remaining), remaining: 100 * (remaining / total) };
}

export interface QuotaWindowRow {
  name: string;
  remaining: number;
  level: QuotaLevel;
  /** Millis until the window resets; null when unknown. */
  resetsInMs: number | null;
  display?: string;
  unlimited: boolean;
  unknown: boolean;
  textLane: boolean;
  /** Using it up does not stop the account, so it never limits the agent. */
  aside: boolean;
  routed?: NonNullable<AgentQuotaWindow["holds"]>["routed"];
}

export interface QuotaAccountRow {
  key: string;
  /** Stable selector key stored in workspace settings (provider + name). */
  configKey: string;
  provider: string;
  name: string;
  /** "subscription", "plan", … as supplied by the bridge. */
  kind: string;
  plan?: string;
  error?: string;
  /** This account answered the gateway's latest request. */
  last: boolean;
  resets?: { count: number; nextExpiry: number | null };
  windows: QuotaWindowRow[];
  /** The metered window with the least left — what limits the agent first. */
  tightest: QuotaWindowRow | null;
}

export function buildQuotaRows(quota: AgentQuotaResponse | undefined, now: number): QuotaAccountRow[] {
  if (!quota?.configured) return [];
  return quota.accounts.map((acc, i) => {
    const windows: QuotaWindowRow[] = (acc.windows ?? []).map((w) => {
      const reset = ms(w.resets_at);
      const remaining = Math.max(0, Math.min(100, w.remaining));
      return {
        name: w.name,
        remaining,
        level: w.unlimited ? "ok" : quotaLevel(remaining),
        resetsInMs: reset === null ? null : Math.max(0, reset - now),
        display: w.display,
        unlimited: !!w.unlimited,
        unknown: w.remaining_missing === true || w.display?.trim().toLowerCase() === "unknown",
        textLane: w.text !== false && (!w.lane || w.lane === "text"),
        aside: w.aside === true,
        routed: w.holds?.routed,
      };
    });
    let tightest: QuotaWindowRow | null = null;
    for (const w of windows) {
      if (w.unlimited || w.unknown || w.aside || !w.textLane) continue;
      if (!tightest || w.remaining < tightest.remaining) tightest = w;
    }
    let nextExpiry = ms(acc.resets?.until);
    if (nextExpiry !== null && nextExpiry <= now) nextExpiry = null;
    for (const credit of acc.resets?.each ?? []) {
      const expiry = ms(credit.until);
      if (expiry !== null && expiry > now && (nextExpiry === null || expiry < nextExpiry)) {
        nextExpiry = expiry;
      }
    }
    return {
      key: `${acc.provider}:${i}`,
      configKey: quotaAccountKey(acc.provider, acc.name),
      provider: acc.provider,
      name: acc.name,
      kind: acc.kind,
      plan: acc.plan,
      error: acc.error,
      last: acc.last === true,
      resets: acc.resets && { count: acc.resets.count, nextExpiry },
      windows,
      tightest,
    };
  });
}

/** "5 hours" → "5h", "7 days · Fable" → "7d Fable", else the name itself. */
export function shortWindowName(name: string): string {
  return name
    .replace(/(\d+)\s*hours?/i, "$1h")
    .replace(/(\d+)\s*days?/i, "$1d")
    .replace(/\s*·\s*/g, " ");
}

// Antigravity (agy) quota, DEMO1-2865. Each model group keeps its own
// five-hour and weekly windows; nothing here merges groups or windows.

export interface AntigravityWindowRow {
  key: string;
  /** "5h", "7d", or agy's name for an unfamiliar window. */
  label: string;
  name: string;
  /** Percent left, null when agy gave none. */
  remaining: number | null;
  level: QuotaLevel | null;
  /** Null when agy reports no reset time. */
  resetsAt: number | null;
  /** The reading did not report this expected window. */
  missing: boolean;
}

export interface AntigravityGroupRow {
  key: string;
  label: string;
  name: string;
  windows: AntigravityWindowRow[];
  tightest: AntigravityWindowRow | null;
  /** Lowest level among the group's windows with a reading. */
  level: QuotaLevel | null;
  /** Left out of the latest reading; the values are from readAt. */
  stale: boolean;
  readAt: number | null;
}

/** "Gemini Models" → "Gemini"; "Claude and GPT models" → "Claude and GPT". */
export function antigravityGroupLabel(name: string): string {
  return name.replace(/\s+models?$/i, "").trim() || name;
}

export function antigravityWindowLabel(window: string, name: string): string {
  switch (window) {
    case "5h":
      return "5h";
    case "weekly":
      return "7d";
    default:
      return window || shortWindowName(name);
  }
}

export function buildAntigravityRows(
  provider: NonNullable<AgentQuotaResponse["providers"]>["antigravity"],
): AntigravityGroupRow[] {
  return (provider?.groups ?? []).map((group, gi) => {
    const windows = (group.windows ?? []).map((w, wi): AntigravityWindowRow => {
      const missing = w.missing === true;
      // A real zero stays a zero; only a missing window has no value.
      const remaining = !missing && typeof w.remaining === "number" && Number.isFinite(w.remaining) ? w.remaining : null;
      const resetsAt = w.resets_at ? Date.parse(w.resets_at) : NaN;
      return {
        key: `${wi}:${w.id || w.window || w.name}`,
        label: antigravityWindowLabel(w.window, w.name),
        name: w.name,
        remaining,
        level: remaining === null ? null : quotaLevel(remaining),
        resetsAt: Number.isFinite(resetsAt) ? resetsAt : null,
        missing,
      };
    });
    let tightest: AntigravityWindowRow | null = null;
    for (const w of windows) {
      if (w.remaining !== null && w.remaining < (tightest?.remaining ?? Infinity)) tightest = w;
    }
    const readAt = group.read_at ? Date.parse(group.read_at) : NaN;
    return {
      key: `${gi}:${group.name}`,
      label: antigravityGroupLabel(group.name),
      name: group.name,
      windows,
      tightest,
      level: tightest?.level ?? null,
      stale: group.stale === true,
      readAt: Number.isFinite(readAt) ? readAt : null,
    };
  });
}
