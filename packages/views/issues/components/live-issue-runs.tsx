"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { isTaskMessageTaskId, taskMessagesOptions } from "@multica/core/chat/queries";
import { agentWaitingEventsOptions } from "@multica/core/agents";
import type { AgentWaitingEvent } from "@multica/core/api/schemas";
import { ConversationWait, WaitingActions, WaitingDataNotice } from "../../common/agent-waiting-events";
import type { AgentTask } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ChatProcessSteps } from "../../chat/components/chat-process-steps";
import { TaskStatusPill } from "../../chat/components/task-status-pill";
import { splitTimeline } from "../../chat/lib/copy-text";
import { buildTimeline } from "../../common/task-transcript/build-timeline";
import { useIssueRuns } from "../hooks/use-issue-runs";

/** The issue's active runs, as list items at the end of its conversation. */
export function LiveIssueRuns({ issueId, wsId }: { issueId: string; wsId: string }) {
  const { activeTasks } = useIssueRuns(issueId);
  const { data: events, isError: waitsError } = useQuery(agentWaitingEventsOptions(wsId));
  const waits = events?.rows.filter((row) => row.issue_id === issueId) ?? [];
  return <>
    {(waitsError || events?.partial) && <li><WaitingDataNotice error={waitsError} partial={events?.partial} /></li>}
    {activeTasks.map((task) => task.issue_id === issueId && isTaskMessageTaskId(task.id)
      ? <LiveRun key={task.id} task={task} wait={waits.find((row) => row.id === task.id)} /> : null)}
    {waits.filter((row) => row.condition.kind !== "retry" && row.condition.kind !== "directory").map((row) => <li key={row.id}><ConversationWait row={row} /></li>)}
  </>;
}

function LiveRun({ task, wait }: { task: AgentTask; wait?: AgentWaitingEvent }) {
  const { getActorName } = useActorName();
  const { data: messages } = useQuery(taskMessagesOptions(task.id));
  // The conversation already owns the reply. Show just the native process
  // fold while running, leaving settled transcripts in the execution log.
  const { middle } = useMemo(() => splitTimeline(buildTimeline(messages ?? [])), [messages]);
  return (
    <li className="min-w-0 space-y-1.5">
      <div className="truncate text-caption font-medium text-muted-foreground">
        {getActorName("agent", task.agent_id)}
      </div>
      {middle.length > 0 && <ChatProcessSteps items={middle} isStreaming phase="streaming" />}
      {wait && <WaitingActions row={wait} />}
      <TaskStatusPill pendingTask={task} taskMessages={messages ?? []} availability={undefined} wait={wait} scheduled={task.status === "deferred" && !task.parent_task_id && !wait} />
    </li>
  );
}
