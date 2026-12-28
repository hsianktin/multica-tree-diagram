import type { AgentWaitingEvent, AgentWaitingEventsSnapshot } from "../../api/schemas";

export function isResourceWait(row: AgentWaitingEvent): boolean {
  if (["quota.available", "runtime.online", "compute.finished", "compute.capacity", "directory"].includes(row.condition.kind)) return true;
  return row.condition.kind === "retry" && [
    "runtime_offline", "runtime_recovery",
    "agent_error.provider_quota_limit", "agent_error.provider_capacity_or_rate_limit",
  ].includes(row.retry_reason ?? "");
}

export type OperationalState = "running" | "resource_waiting" | "queued" | "unknown" | "idle";

// A confirmed active execution takes priority. A wait can still be shown
// alongside it, since another run on the same issue may be waiting.
export function operationalState({ running, waiting, queued, complete }: {
  running: boolean;
  waiting: boolean;
  queued: boolean;
  complete: boolean;
}): OperationalState {
  if (running) return "running";
  if (waiting) return "resource_waiting";
  if (queued) return "queued";
  return complete ? "idle" : "unknown";
}

export function issueWaitingEvents(snapshot: AgentWaitingEventsSnapshot, issueId: string) {
  return {
    rows: snapshot.rows.filter((row) => row.issue_id === issueId && !row.chat_session_id && !row.until),
    partial: snapshot.partial,
  };
}

// Directory locks are also explicit in the active task list. Use this fact
// while the independent wait projection is loading; no entry time is known.
export function withDirectoryWaits(
  observed: readonly AgentWaitingEvent[],
  tasks: readonly { id: string; agent_id: string; status: string; issue_id?: string; chat_session_id?: string }[],
  issueId: string,
): AgentWaitingEvent[] {
  return [...observed, ...tasks.filter((task) => task.issue_id === issueId && !task.chat_session_id &&
    task.status === "waiting_local_directory" && !observed.some((row) => row.id === task.id))
    .map((task) => ({ id: task.id, agent_id: task.agent_id, issue_id: issueId, title: "", condition: { kind: "directory" } }))];
}
