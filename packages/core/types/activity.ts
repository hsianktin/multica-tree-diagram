import type { CommentAuthorType, CommentTriggerOutcome, Reaction } from "./comment";
import type { Attachment } from "./attachment";

export interface AssigneeFrequencyEntry {
  assignee_type: string;
  assignee_id: string;
  frequency: number;
}

export interface TimelineEntry {
  type: "activity" | "comment";
  id: string;
  actor_type: string;
  actor_id: string;
  created_at: string;
  // Activity fields
  action?: string;
  details?: Record<string, unknown>;
  // Comment fields
  content?: string;
  parent_id?: string | null;
  updated_at?: string;
  revision?: number;
  comment_type?: string;
  /** Set only on comments a quick action produced (MUL-5465). Unforgeable. */
  quick_action_id?: string | null;
  reactions?: Reaction[];
  attachments?: Attachment[];
  resolved_at?: string | null;
  resolved_by_type?: CommentAuthorType | null;
  resolved_by_id?: string | null;
  source_task_id?: string | null;
  /** Recorded dispatch outcomes, on servers that keep them. */
  trigger_outcomes?: CommentTriggerOutcome[];
  /** Set by frontend coalescing when consecutive identical activities are merged. */
  coalesced_count?: number;
}

/** One window of a timeline. A null cursor means there is nothing older. */
export interface TimelinePage {
  entries: TimelineEntry[];
  nextCursor: string | null;
  historyFloor?: HistoryPosition | null;
  /**
   * Where the loaded comment history starts. Older comments in `entries` only
   * complete a thread, and history is missing between them and this one. Null
   * once comments are loaded from the beginning.
   */
  firstCommentId?: string | null;
}

export interface HistoryPosition {
  createdAt: string;
  id: string;
}
