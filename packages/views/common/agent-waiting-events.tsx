"use client";

import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, Clock3, HelpCircle } from "lucide-react";
import type { AgentWaitingEvent } from "@multica/core/api/schemas";
import { agentWaitingEventsOptions, useManageWaitingEvents } from "@multica/core/agents";
import { isResourceWait, issueWaitingEvents } from "@multica/core/issues/surface/operational-state";
import type { AgentWaitingEventsSnapshot } from "@multica/core/api/schemas";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { providerDisplayName, runtimeDisplayLabel } from "@multica/core/runtimes";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type { AgentRuntime } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { AppLink } from "../navigation";
import { useT } from "../i18n";
import { formatBytes } from "../compute/compute-model";
import { statusLabel } from "../compute/compute-labels";
import { formatDuration, useActivityNow } from "../agents/components/agent-activity-hover-content";

export { isResourceWait };

export function useIssueWaitingEvents(wsId: string, issueId: string) {
  const select = useCallback((snapshot: AgentWaitingEventsSnapshot) => issueWaitingEvents(snapshot, issueId), [issueId]);
  return useQuery({ ...agentWaitingEventsOptions(wsId), select });
}

export function ResourceWaitBadge({ rows, incomplete = false }: { rows: AgentWaitingEvent[]; incomplete?: boolean }) {
  const { t } = useT("chat");
  const label = useAgentWaitLabel();
  const waits = rows.filter(isResourceWait);
  const title = waits.map(label).concat(incomplete ? [t(($) => $.resource_wait.unavailable)] : []).join(" · ");
  if (!waits.length && !incomplete) return null;
  const status = waits.length ? t(($) => $.resource_wait.title) : t(($) => $.resource_wait.unknown);
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 text-micro ${waits.length ? "text-state-resource" : "text-muted-foreground"}`} title={title} role="img"
      aria-label={[status, title].filter(Boolean).join(" · ")}>
      {waits.length ? <Clock3 className="size-3.5 shrink-0" aria-hidden /> : <HelpCircle className="size-3.5 shrink-0" aria-hidden />}
      {status}
    </span>
  );
}

export function useAgentWaitLabel(runtimes?: readonly AgentRuntime[]) {
  const { t } = useT("chat");
  const { t: computeT } = useT("runtimes");
  return (row: AgentWaitingEvent): string => {
    const c = row.condition;
    switch (c.kind) {
      case "quota.available":
        return t(($) => $.resource_wait.quota, {
          provider: providerDisplayName(c.provider ?? ""), percent: c.min_remaining ?? 0,
        });
      case "runtime.online": {
        const runtime = runtimes?.find((item) => item.id === c.runtime_id);
        return t(($) => $.resource_wait.runtime, {
          target: runtime ? runtimeDisplayLabel(runtime) : c.runtime_id?.slice(0, 8) ?? "",
        });
      }
      case "compute.finished": {
        const title = t(($) => $.resource_wait.compute, { job: row.job_title || row.title || c.job_id?.slice(0, 8) || "" });
        return c.terminal_state ? `${title} · ${statusLabel(computeT, c.terminal_state)}` : title;
      }
      case "compute.capacity":
        return t(($) => $.resource_wait.capacity, {
          host: row.host_label || c.host || "",
          cores: c.min_cores ?? 0,
          memory: formatBytes(c.min_memory_bytes ?? 0),
        });
      case "directory": return t(($) => $.status_pill.stages.waiting_local_directory);
      case "retry": {
        switch (row.retry_reason) {
          case "runtime_offline":
          case "runtime_recovery": return t(($) => $.resource_wait.retry_runtime);
          case "agent_error.provider_quota_limit": return t(($) => $.resource_wait.retry_quota);
          case "agent_error.provider_capacity_or_rate_limit": return t(($) => $.resource_wait.retry_capacity);
          case "agent_error.provider_network": return t(($) => $.resource_wait.retry_network);
          case "agent_error.provider_server_error": return t(($) => $.resource_wait.retry_server);
          default: return t(($) => $.resource_wait.retry);
        }
      }
      default: return t(($) => $.resource_wait.generic);
    }
  };
}

export function WaitingDataNotice({ error, partial }: { error?: boolean; partial?: boolean }) {
  const { t } = useT("chat");
  if (!error && !partial) return null;
  return <p role="status" className="px-1 text-caption text-muted-foreground">
    {error ? t(($) => $.resource_wait.unavailable) : t(($) => $.resource_wait.partial)}
  </p>;
}

export function ConversationWait({ row }: { row: AgentWaitingEvent }) {
  const wsId = useWorkspaceId();
  const { data: runtimes } = useQuery(runtimeListOptions(wsId));
  const label = useAgentWaitLabel(runtimes)(row);
  const { getActorName } = useActorName();
  const now = useActivityNow();
  const elapsed = row.since ? formatDuration(row.since, now) : "";
  return (
    <div className="flex min-w-0 flex-wrap items-start gap-1.5 px-1 text-caption text-muted-foreground" role="status">
      <Clock3 className={`mt-0.5 size-3.5 shrink-0 ${isResourceWait(row) ? "text-state-resource" : ""}`} aria-hidden />
      <span className="min-w-0 break-words">{getActorName("agent", row.agent_id)} · {label}{elapsed && ` · ${elapsed}`}</span>
      <WaitingActions row={row} />
    </div>
  );
}

export function ResourceWaitRows({ rows, onNavigate }: {
  rows: AgentWaitingEvent[];
  onNavigate?: () => void;
}) {
  const paths = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const { data: runtimes } = useQuery(runtimeListOptions(wsId));
  const { getActorName } = useActorName();
  const label = useAgentWaitLabel(runtimes);
  const { t } = useT("layout");
  const { t: chatT } = useT("chat");
  const now = useActivityNow();
  const mutation = useManageWaitingEvents(wsId);
  const manageable = rows.filter((row) => row.can_manage === true && (row.source === "subscription" || row.source === "retry"));
  return <>
    {manageable.length > 1 && <button type="button" disabled={mutation.isPending} className="text-caption text-destructive" onClick={() => { if (window.confirm(chatT(($) => $.resource_wait.confirm_all, { count: manageable.length }))) mutation.mutate({ ids: manageable.map((row) => row.id) }); }}>{chatT(($) => $.resource_wait.cancel_all)}</button>}
    {mutation.isError && <p role="alert" className="text-caption text-destructive">{chatT(($) => $.resource_wait.action_failed)}</p>}
    <ul className="divide-y divide-surface-border/70">
      {rows.map((row) => (
        <li key={row.id} className="flex flex-wrap items-center gap-1">
          <AppLink
            href={row.issue_id ? paths.issueDetail(row.issue_id) : paths.chatSession(row.chat_session_id ?? "")}
            onClick={onNavigate}
            className="flex min-w-0 flex-[1_0_100%] min-h-11 items-start gap-2 rounded-md px-1.5 py-1.5 text-caption hover:bg-surface-hover"
          >
            <Clock3 className="mt-0.5 size-3.5 shrink-0 text-state-resource" aria-hidden />
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium">
                {getActorName("agent", row.agent_id)} · {row.title || t(($) => $.agent_status.kind_chat)}
              </span>
              <span className="block break-words text-muted-foreground">{label(row)}{row.since && ` · ${formatDuration(row.since, now)}`}</span>
            </span>
          </AppLink>
          <div className="pl-7 pb-2"><WaitingActions row={row} /></div>
          {row.condition.kind === "compute.finished" && row.condition.job_id && (
            <AppLink href={paths.computeJob(row.condition.job_id)} onClick={onNavigate}
              className="shrink-0 rounded px-2 py-2 text-caption text-muted-foreground hover:bg-surface-hover"
              aria-label={chatT(($) => $.resource_wait.open_compute)} title={chatT(($) => $.resource_wait.open_compute)}>
              <ArrowUpRight className="size-4" aria-hidden />
            </AppLink>
          )}
        </li>
      ))}
    </ul>
  </>;
}

const priorities = ["urgent", "high", "medium", "low", "none"] as const;
export function WaitingActions({ row }: { row: AgentWaitingEvent }) {
  const wsId = useWorkspaceId();
  const { t } = useT("chat");
  const { t: issueT } = useT("issues");
  const mutation = useManageWaitingEvents(wsId);
  if (row.source === "directory") return <span className="text-micro text-muted-foreground">{t(($) => $.resource_wait.directory_locked)}</span>;
  if (row.can_manage !== true || (row.source !== "subscription" && row.source !== "retry")) return null;
  return <div className="flex flex-wrap items-center gap-2 text-caption">
    <select aria-label={t(($) => $.resource_wait.priority)} className="max-w-full rounded border border-surface-border bg-background p-1" value={row.priority ?? "none"} disabled={mutation.isPending} onChange={(event) => {
      const priority = priorities.find((value) => value === event.target.value);
      if (priority) mutation.mutate({ ids: [row.id], priority });
    }}>
      {priorities.map((priority) => <option key={priority} value={priority}>{issueT(($) => $.priority[priority])}</option>)}
    </select>
    <button type="button" className="text-destructive" disabled={mutation.isPending} onClick={() => {
      if (window.confirm(t(($) => $.resource_wait.confirm_cancel))) mutation.mutate({ ids: [row.id] });
    }}>{t(($) => $.resource_wait.cancel)}</button>
    {mutation.isError && <span role="alert" className="text-destructive">{t(($) => $.resource_wait.action_failed)}</span>}
  </div>;
}
