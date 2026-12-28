"use client";

import { memo, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Clock3 } from "lucide-react";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useActorName } from "@multica/core/workspace/hooks";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import { issueKeys } from "@multica/core/issues/queries";
import type { AgentTask } from "@multica/core/types";
import type { AgentWaitingEvent } from "@multica/core/api/schemas";
import { operationalState, withDirectoryWaits } from "@multica/core/issues/surface/operational-state";
import { TranscriptButton } from "../../common/task-transcript";
import { AgentAvatarStack } from "../../agents/components/agent-avatar-stack";
import { ActiveTaskRow } from "./execution-log-section";
import { useT } from "../../i18n";
import { ResourceWaitBadge, useIssueWaitingEvents, isResourceWait, useAgentWaitLabel, ConversationWait } from "../../common/agent-waiting-events";

// Per-issue "is an agent working on this right now?" chip for the issue
// detail header. Lives in the header (not the scrollable body) so the live
// signal stays in one fixed place and never competes with future sticky
// banners in the content column. Replaces the in-body sticky live card.
//
// Reads the same per-issue task list as the right-panel Execution log
// (shared `issueKeys.tasks(issueId)` cache), so the header chip and the log
// always agree on what is active. Both surfaces derive from one query, which
// removes the race where the old workspace-wide agent-task-snapshot refetched
// slower than this per-issue list and left the chip lagging behind the log's
// "agent is working".
//
// Collapsed display stays intentionally shallow:
//   - one running agent  → avatar + "{name} is working"
//   - multiple running   → avatar stack + "N agents working"
//   - queued only        → "{name} is queued" / "N agents queued",
//                          half-opacity avatars / muted text (no beam)
//
// Hovering the chip opens a compact Popover card with the same active rows as
// the right panel (click / keyboard still toggle it for touch and a11y). Those
// rows show necessary status/time and task entry actions, but do not render
// event counts or prefetch task messages for a count.

interface IssueAgentHeaderChipProps {
  issueId: string;
  wsId: string;
}

export const IssueAgentHeaderChip = memo(function IssueAgentHeaderChip({
  issueId,
  wsId,
}: IssueAgentHeaderChipProps) {
  const { t } = useT("issues");
  const { t: chatT } = useT("chat");
  const waitLabel = useAgentWaitLabel();
  // Same query options as ExecutionLogSection so both observe one cache entry.
  const taskQuery = useQuery({
    queryKey: issueKeys.tasks(issueId),
    queryFn: () => api.listTasksByIssue(issueId),
    staleTime: 30_000,
    refetchOnWindowFocus: true,
    refetchInterval: 30_000,
  });

  const tasks = taskQuery.data ?? [];
  const waiting = useIssueWaitingEvents(wsId, issueId);
  const observed = waiting.data?.rows ?? [];
  const waits = withDirectoryWaits(observed, tasks, issueId);
  const incomplete = waiting.isError || waiting.isPending || waiting.fetchStatus === "paused" ||
    waiting.data?.partial === true || taskQuery.isError || taskQuery.fetchStatus === "paused";
  const badge = <ResourceWaitBadge rows={waits} incomplete={incomplete} />;
  const waitBadge = waits.some((row) => row.can_manage === true) ? (
    <Popover>
      <PopoverTrigger render={<button type="button" aria-label={[chatT(($) => $.resource_wait.title), ...waits.map(waitLabel)].join(" · ")} className="flex items-center rounded-md px-1 py-1 hover:bg-accent/60" />}>
        {badge}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-[min(20rem,calc(100vw-2rem))] gap-2">
        {waits.map((row) => <ConversationWait key={row.id} row={row} />)}
      </PopoverContent>
    </Popover>
  ) : badge;
  const { running, queued } = useMemo(() => {
    const running: AgentTask[] = [];
    const queued: AgentTask[] = [];
    // The list is already issue-scoped by the endpoint, so only the status
    // split matters here.
    for (const task of tasks) {
      if (task.chat_session_id) continue;
      if (task.status === "running") running.push(task);
      else if (
        task.status === "deferred" ||
        task.status === "queued" ||
        task.status === "dispatched" ||
        // Daemon-parked on a busy local_directory — still active, just
        // waiting on a path lock. Belongs in the live chip, not dropped.
        task.status === "waiting_local_directory"
      )
        queued.push(task);
      // Terminal statuses are the execution log's story, not the live chip's.
    }
    return { running, queued };
  }, [tasks]);
  const resourceWaits = waits.filter(isResourceWait);
  const state = operationalState({ running: running.length > 0, waiting: resourceWaits.length > 0,
    queued: queued.length > 0, complete: !incomplete });
  const waitingOnly = state === "resource_waiting" && queued.length > 0;

  const [openedTranscriptTaskSnapshot, setOpenedTranscriptTaskSnapshot] =
    useState<AgentTask | null>(null);
  const openedTranscriptTask = openedTranscriptTaskSnapshot
    ? tasks.find((task) => task.id === openedTranscriptTaskSnapshot.id) ??
      openedTranscriptTaskSnapshot
    : null;

  // A durable subscription can outlive the task that registered it.
  if (running.length === 0 && queued.length === 0 && !openedTranscriptTask) return waitBadge;

  return (
    <>
      {!waitingOnly && waitBadge}
      {running.length > 0 || queued.length > 0 ? (
        <ActiveChip
          issueId={issueId}
          running={running}
          queued={queued}
          resourceWaits={waitingOnly ? resourceWaits : []}
          managedWaits={waitingOnly ? waits : []}
          incomplete={incomplete}
          onTranscriptOpenChange={(task, open) => {
            setOpenedTranscriptTaskSnapshot(open ? task : null);
          }}
        />
      ) : null}
      {openedTranscriptTask ? (
        <TranscriptButton
          task={openedTranscriptTask}
          agentName=""
          isLive={openedTranscriptTask.status === "running"}
          title={t(($) => $.execution_log.transcript_tooltip)}
          renderButton={false}
          open
          onOpenChange={(open) => {
            if (!open) setOpenedTranscriptTaskSnapshot(null);
          }}
        />
      ) : null}
    </>
  );
});

interface ActiveChipProps {
  issueId: string;
  running: AgentTask[];
  queued: AgentTask[];
  resourceWaits: AgentWaitingEvent[];
  managedWaits: AgentWaitingEvent[];
  incomplete: boolean;
  onTranscriptOpenChange: (task: AgentTask, open: boolean) => void;
}

function ActiveChip({
  issueId,
  running,
  queued,
  resourceWaits,
  managedWaits,
  incomplete,
  onTranscriptOpenChange,
}: ActiveChipProps) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const { t: chatT } = useT("chat");
  const waitLabel = useAgentWaitLabel();

  const activeTasks = [...running, ...queued];
  const agentIds = [...new Set(activeTasks.map((task) => task.agent_id))];
  const anyRunning = running.length > 0;
  const isSingle = agentIds.length === 1;
  // Preserve the popover and its task actions while a resource-blocked task
  // waits. The collapsed chip reports the actual operational state.
  const waitingOnly = resourceWaits.length > 0;
  const reason = resourceWaits.map(waitLabel).concat(incomplete ? [chatT(($) => $.resource_wait.unavailable)] : []).join(" · ");
  const label = waitingOnly ? chatT(($) => $.resource_wait.title) : isSingle
    ? t(
        ($) =>
          anyRunning ? $.agent_live.is_working : $.agent_live.is_queued,
        { name: getActorName("agent", agentIds[0] ?? "") },
      )
    : t(
        ($) =>
          anyRunning
            ? $.agent_activity.hover_header
            : $.agent_activity.hover_header_queued,
        { count: agentIds.length },
      );

  return (
    <div className="flex items-center gap-1">
      <Popover>
        {/* Hover opens the card so the live activity reads as a glanceable
            status surface, not a click target. In Base UI the hover config
            lives on the Trigger (a popover can have multiple triggers), not
            the Root. The trigger stays a real button, so click and keyboard
            (Enter/Space) still toggle it for touch and a11y. A short open
            delay avoids flicker when the pointer merely passes over the chip;
            the close delay keeps it open while the pointer travels across the
            hover bridge into the interactive rows. */}
        <PopoverTrigger
          openOnHover
          delay={150}
          closeDelay={200}
          render={
            <button
              type="button"
              aria-label={[label, waitingOnly && reason].filter(Boolean).join(" · ")}
              title={waitingOnly ? reason : undefined}
              // While an agent is actively running, the chip wears the
              // brand border beam — a highlight sweeping around its rounded
              // edge — so a triggered run is unmistakably "alive" in the
              // header. Queued-only state stays calm (no beam) to reserve the
              // motion for work that is genuinely in flight.
              className={cn(
                "flex h-7 max-w-8 items-center justify-center gap-1.5 overflow-hidden rounded-md px-1 text-muted-foreground outline-none transition-colors hover:bg-accent/60 focus-visible:ring-2 focus-visible:ring-ring @min-[640px]/issue:max-w-[11rem] @min-[640px]/issue:justify-start @min-[640px]/issue:px-1.5",
                anyRunning && "border-beam bg-brand/5",
              )}
            />
          }
        >
          {waitingOnly ? <Clock3 className="size-4 shrink-0 text-state-resource" aria-hidden /> : (
            <AgentAvatarStack
              agentIds={agentIds}
              size="sm"
              max={3}
              opacity={anyRunning ? "full" : "half"}
            />
          )}
          <span
            className={`hidden min-w-0 truncate text-caption @min-[640px]/issue:block ${anyRunning ? "text-info" : waitingOnly ? "text-state-resource" : "text-muted-foreground"}`}
          >
            {label}
          </span>
        </PopoverTrigger>
        <PopoverContent align="end" keepMounted className="w-[min(20rem,calc(100vw-2rem))]">
          <div className="text-caption font-medium text-muted-foreground">
            {waitingOnly ? reason : t(
              ($) =>
                anyRunning
                  ? $.agent_activity.hover_header
                  : $.agent_activity.hover_header_queued,
              { count: agentIds.length },
            )}
          </div>
          {managedWaits.filter((row) => row.can_manage === true).map((row) => <ConversationWait key={row.id} row={row} />)}
          <div className="flex flex-col gap-0.5">
            {activeTasks.map((task) => (
              <ActiveTaskRow
                key={task.id}
                task={task}
                issueId={issueId}
                onTranscriptOpenChange={(open) => {
                  onTranscriptOpenChange(task, open);
                }}
              />
            ))}
          </div>
        </PopoverContent>
      </Popover>
      {/* Separator from the action buttons — the chip is a status segment,
          not another button, so a hairline keeps the two groups legible. */}
      <span className="h-4 w-px bg-border" aria-hidden="true" />
    </div>
  );
}
