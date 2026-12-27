import type { ResearchHistoryRow } from "@multica/core/projects/research-history";
import type { TimelineEntry } from "@multica/core/types";
import { collectThreadReplies, deriveThreadResolution } from "./thread-utils";

/**
 * One row of the issue conversation. The timeline reads as a single chat:
 * every comment is a message at the time it was sent, and a reply quotes the
 * message it answers instead of nesting under it.
 */
type ResearchMessageRow = Extract<ResearchHistoryRow, { source: "research" }>;

export type ConversationItem =
  | { kind: "research"; id: string; row: ResearchMessageRow }
  | {
      kind: "message";
      id: string;
      entry: TimelineEntry;
      /** The message this one replies to. */
      parent?: TimelineEntry;
      hasReplies: boolean;
      /** This message resolves its thread. */
      isResolution: boolean;
      /** Set on the first row of an expanded resolved thread: folds it back. */
      collapseRootId?: string;
    }
  /** A resolved thread, folded to one row. `id` is the root comment's. */
  | { kind: "resolved-thread"; id: string; root: TimelineEntry; replies: TimelineEntry[] }
  /** The replies around a resolving reply, folded to one row. */
  | { kind: "folded-replies"; id: string; rootId: string; replies: TimelineEntry[] }
  | { kind: "activity-group"; id: string; entries: TimelineEntry[] };

export interface ConversationThread {
  root: TimelineEntry;
  replies: TimelineEntry[];
  resolved: boolean;
  /** The row a jump to this thread lands on. */
  itemId: string;
}

export interface IssueConversation {
  items: ConversationItem[];
  /** Threads with at least one row, in the order of their first row. */
  threads: ConversationThread[];
  /** Comment id to the root of the folded thread that hides it. */
  foldedIn: ReadonlyMap<string, string>;
}

const COALESCE_MS = 2 * 60 * 1000;
const NO_TIME_LIMIT_ACTIONS = new Set(["task_completed", "task_failed"]);
const NEVER_COALESCE_ACTIONS = new Set(["squad_leader_evaluated"]);

/** Consecutive activities by one actor doing one thing read as a single line. */
function coalesces(prev: TimelineEntry, entry: TimelineEntry): boolean {
  const action = entry.action ?? "";
  return (
    // Its outcome and reason are audit data.
    !NEVER_COALESCE_ACTIONS.has(action) &&
    prev.action === entry.action &&
    prev.actor_type === entry.actor_type &&
    prev.actor_id === entry.actor_id &&
    // Run results repeat across runs, however far apart.
    (NO_TIME_LIMIT_ACTIONS.has(action) ||
      Math.abs(Date.parse(entry.created_at) - Date.parse(prev.created_at)) <= COALESCE_MS)
  );
}

/**
 * The part of a loaded timeline that has no gaps. A page also carries older
 * comments that complete a thread; shown in time order they would sit next to
 * messages they were never next to, so they stay out until their page loads.
 */
export function contiguousTimeline(
  timeline: TimelineEntry[],
  firstCommentId: string | null,
): TimelineEntry[] {
  if (!firstCommentId) return timeline;
  const start = timeline.findIndex((entry) => entry.id === firstCommentId);
  return start > 0 ? timeline.slice(start) : timeline;
}

export function buildIssueConversation(
  /** Chronological, oldest first. */
  timeline: TimelineEntry[],
  {
    firstCommentId = null,
    expanded,
    researchRows,
    activityTargetId,
  }: {
    firstCommentId?: string | null;
    researchRows?: ResearchHistoryRow[];
    activityTargetId?: string;
    /** Roots of resolved threads the reader has opened. */
    expanded: ReadonlySet<string>;
  },
): IssueConversation {
  const comments = new Map<string, TimelineEntry>();
  const repliesByParent = new Map<string, TimelineEntry[]>();
  for (const entry of timeline) {
    if (entry.type !== "comment") continue;
    comments.set(entry.id, entry);
    if (!entry.parent_id) continue;
    const siblings = repliesByParent.get(entry.parent_id);
    if (siblings) siblings.push(entry);
    else repliesByParent.set(entry.parent_id, [entry]);
  }

  type Thread = {
    root: TimelineEntry;
    replies: TimelineEntry[];
    resolution: ReturnType<typeof deriveThreadResolution>;
  };
  const threadOf = new Map<string, Thread>();
  for (const root of comments.values()) {
    // A reply whose parent was deleted or is not loaded starts its own thread.
    if (root.parent_id && comments.has(root.parent_id)) continue;
    const replies = collectThreadReplies(root.id, repliesByParent);
    const thread = { root, replies, resolution: deriveThreadResolution(root, replies) };
    for (const member of [root, ...replies]) threadOf.set(member.id, thread);
  }

  const items: ConversationItem[] = [];
  const threads = new Map<string, ConversationThread>();
  const foldedIn = new Map<string, string>();
  const folds = new Set<string>();

  const entriesById = researchRows && new Map(timeline.map((entry) => [entry.id, entry]));
  const rows = researchRows ?? contiguousTimeline(timeline, firstCommentId).map((entry) => ({ source: "issue" as const, entry }));
  for (const row of rows) {
    if (row.source === "research") {
      items.push({ kind: "research", id: row.key, row });
      continue;
    }
    const entry = entriesById?.get(row.entry.id) ?? row.entry;
    if (entry.type !== "comment") {
      const last = items[items.length - 1];
      if (last?.kind !== "activity-group") {
        items.push({ kind: "activity-group", id: entry.id, entries: [entry] });
        continue;
      }
      const prev = last.entries[last.entries.length - 1]!;
      if (entry.id !== activityTargetId && prev.id !== activityTargetId && coalesces(prev, entry)) {
        last.entries[last.entries.length - 1] = {
          ...entry,
          coalesced_count: (prev.coalesced_count ?? 1) + 1,
        };
      } else {
        last.entries.push(entry);
      }
      continue;
    }

    const thread = threadOf.get(entry.id)!;
    const { root, replies, resolution } = thread;
    const open = expanded.has(root.id);
    const isResolution = resolution.kind === "reply" && resolution.resolutionId === entry.id;
    const resolved = resolution.kind !== "none";
    const firstRow = !threads.has(root.id);
    const addThread = (itemId: string) => {
      if (firstRow) threads.set(root.id, { root, replies, resolved, itemId });
    };

    if (resolution.kind === "root" && !open) {
      foldedIn.set(entry.id, root.id);
      if (firstRow) items.push({ kind: "resolved-thread", id: root.id, root, replies });
      addThread(root.id);
      continue;
    }
    if (resolution.kind === "reply" && !open && !isResolution && entry !== root) {
      foldedIn.set(entry.id, root.id);
      if (!folds.has(root.id)) {
        folds.add(root.id);
        items.push({
          kind: "folded-replies",
          id: `folded-${root.id}`,
          rootId: root.id,
          replies: replies.filter((reply) => reply.id !== resolution.resolutionId),
        });
      }
      continue;
    }
    items.push({
      kind: "message",
      id: entry.id,
      entry,
      parent: entry.parent_id ? comments.get(entry.parent_id) : undefined,
      hasReplies: repliesByParent.has(entry.id),
      isResolution,
      collapseRootId: resolved && open && firstRow ? root.id : undefined,
    });
    addThread(entry.id);
  }

  return { items, threads: [...threads.values()], foldedIn };
}
