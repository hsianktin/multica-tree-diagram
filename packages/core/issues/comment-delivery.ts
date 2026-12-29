import type { AgentTask } from "../types/agent";
import type { CommentTriggerOutcome } from "../types/comment";
import { parseCommentTriggerOutcomes } from "./comment-trigger-outcomes";

// What actually happened to one Agent (or squad) a saved comment was meant for.
// The first four mirror the server's dispatch outcome; the rest are read off
// the run that covers the comment. `not_triggered` is any refused or
// unrecognized outcome: a status this build does not know is never success.
export type CommentDeliveryState =
  | "queued"
  | "coalesced"
  | "deferred"
  | "not_triggered"
  | "running"
  | "completed"
  | "failed"
  | "cancelled"
  | "unknown";

export interface CommentDelivery {
  targetType: string;
  targetId: string;
  state: CommentDeliveryState;
  reasonCode: string;
}

function outcomeState(status: string): CommentDeliveryState {
  switch (status) {
    case "queued":
    case "coalesced":
    case "deferred":
      return status;
    default:
      return "not_triggered";
  }
}

function runCovers(task: AgentTask, commentId: string): boolean {
  const claimed =
    task.status !== "queued" && task.status !== "deferred" && task.status !== "cancelled";
  // Once claimed, the delivery receipt says what the run was given, and it
  // overrules the plan. Backends without receipts omit it.
  if (claimed && task.delivered_comment_ids) return task.delivered_comment_ids.includes(commentId);
  return (
    task.trigger_comment_id === commentId ||
    task.coalesced_comment_ids?.includes(commentId) === true
  );
}

function runState(task: AgentTask, commentId: string): CommentDeliveryState {
  switch (task.status) {
    case "queued":
    case "dispatched":
    case "waiting_local_directory":
      return task.trigger_comment_id === commentId ? "queued" : "coalesced";
    case "deferred":
    case "running":
    case "completed":
    case "failed":
    case "cancelled":
      return task.status;
    default:
      return "unknown";
  }
}

/**
 * Combines the two records of a comment's delivery: the server's outcomes, when
 * this client has them, and the issue's runs, which survive a reload. A run is
 * the newer fact, so it replaces a success-shaped outcome for the same Agent.
 * A refusal always stays. An empty result means nothing is recorded, which is
 * not evidence that nobody was triggered.
 */
export function commentDeliveries(
  commentId: string,
  rawOutcomes: unknown,
  tasks: readonly AgentTask[],
): CommentDelivery[] {
  const outcomes = parseCommentTriggerOutcomes(rawOutcomes);

  const latestRun = new Map<string, AgentTask>();
  for (const task of tasks) {
    if (!runCovers(task, commentId)) continue;
    const known = latestRun.get(task.agent_id);
    if (!known || Date.parse(task.created_at) >= Date.parse(known.created_at)) {
      latestRun.set(task.agent_id, task);
    }
  }

  const named = new Set(outcomes.filter((o) => o.target_type === "agent").map((o) => o.target_id));
  // A squad runs as its leader, and the outcome only carries the squad id.
  const hasUnnamedRun = [...latestRun.keys()].some((id) => !named.has(id));
  const kept = outcomes.filter((outcome: CommentTriggerOutcome) => {
    if (outcomeState(outcome.status) === "not_triggered") return true;
    return outcome.target_type === "squad" ? !hasUnnamedRun : !latestRun.has(outcome.target_id);
  });
  const refused = new Set(
    kept
      .filter((o) => o.target_type === "agent" && outcomeState(o.status) === "not_triggered")
      .map((o) => o.target_id),
  );

  return [
    ...[...latestRun.values()]
      // An edit can be refused after the original text already ran.
      .filter((task) => !refused.has(task.agent_id))
      .map((task) => ({
        targetType: "agent",
        targetId: task.agent_id,
        state: runState(task, commentId),
        reasonCode: "",
      })),
    ...kept.map((o) => ({
      targetType: o.target_type,
      targetId: o.target_id,
      state: outcomeState(o.status),
      reasonCode: o.reason_code,
    })),
  ];
}

const NOTE_COMMAND_RE = /^\/note(?:$|\s)/i;

/** `/note` comments never reach an Agent. Mirrors isNoteComment on the server. */
export function isNoteCommentContent(content: string): boolean {
  return NOTE_COMMAND_RE.test(content.replace(/^[ \t\r\n]+/, ""));
}
