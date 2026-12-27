"use client";

import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, Clock3 } from "lucide-react";
import type { AgentWaitingEvent } from "@multica/core/api/schemas";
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

const resourceRetries = new Set([
  "runtime_offline", "runtime_recovery",
  "agent_error.provider_quota_limit", "agent_error.provider_capacity_or_rate_limit",
]);

export function isResourceWait(row: AgentWaitingEvent) {
  return ["quota.available", "runtime.online", "compute.finished", "compute.capacity", "directory"].includes(row.condition.kind) ||
    (row.condition.kind === "retry" && resourceRetries.has(row.retry_reason ?? ""));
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
    <div className="flex min-w-0 items-start gap-1.5 px-1 text-caption text-muted-foreground" role="status">
      <Clock3 className="mt-0.5 size-3.5 shrink-0" aria-hidden />
      <span className="min-w-0 break-words">{getActorName("agent", row.agent_id)} · {label}{elapsed && ` · ${elapsed}`}</span>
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
  return (
    <ul className="divide-y divide-surface-border/70">
      {rows.map((row) => (
        <li key={row.id} className="flex items-center gap-1">
          <AppLink
            href={row.issue_id ? paths.issueDetail(row.issue_id) : paths.chatSession(row.chat_session_id ?? "")}
            onClick={onNavigate}
            className="flex min-w-0 flex-1 min-h-11 items-start gap-2 rounded-md px-1.5 py-1.5 text-caption hover:bg-surface-hover"
          >
            <Clock3 className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" aria-hidden />
            <span className="min-w-0 flex-1">
              <span className="block truncate font-medium">
                {getActorName("agent", row.agent_id)} · {row.title || t(($) => $.agent_status.kind_chat)}
              </span>
              <span className="block break-words text-muted-foreground">{label(row)}{row.since && ` · ${formatDuration(row.since, now)}`}</span>
            </span>
          </AppLink>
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
  );
}
