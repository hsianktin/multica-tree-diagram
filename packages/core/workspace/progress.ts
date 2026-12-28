import { z } from "zod";
import { parseWithFallback } from "../api/schema";
import { AgentWaitingEventSchema } from "../api/schemas";

export type ProgressWindow = "24h" | "3d" | "7d";
const timestamp = z.string().refine((value) => Number.isFinite(Date.parse(value)));
const issue = z.object({
  id: z.string().min(1),
  title: z.string(),
  identifier: z.string().optional(),
  status: z.string(),
});
const timelineWait = AgentWaitingEventSchema.extend({
  issue_id: z.string().min(1),
  since: timestamp.optional(),
  until: timestamp.optional(),
}).refine((wait) => !wait.chat_session_id && (!wait.until || (!!wait.since && Date.parse(wait.until) >= Date.parse(wait.since))));
const waitRecords = z.array(z.unknown()).transform((records) => {
  const valid = records.flatMap((record) => {
    const parsed = timelineWait.safeParse(record);
    return parsed.success ? [parsed.data] : [];
  });
  return { valid, partial: valid.length !== records.length };
});
const row = issue.extend({
  kind: z.enum(["issue", "node"]),
  needs_me: z.boolean(),
  attention: z.string().optional(),
  related_attention: z.string().optional().catch(undefined),
  active: z.boolean(),
  completed: z.boolean(),
  visible: z.boolean(),
  issues: z.array(issue),
  waits: waitRecords.optional().catch({ valid: [], partial: true }),
  segments: z.array(
    z.object({
      id: z.string().min(1),
      kind: z.enum(["run", "status", "milestone"]),
      start: timestamp,
      end: timestamp.optional(),
      status: z.string(),
      label: z.string().optional(),
      issue_id: z.string().optional(),
    }),
  ),
});
// Optional on older servers. A bad value hides the reminder, never the whole page.
const lastProgress = z.object({
  /** Latest visible issue run and its root or research node, regardless of the window. */
  at: timestamp,
  kind: z.enum(["issue", "node"]),
  id: z.string().min(1),
  identifier: z.string().optional(),
  title: z.string(),
  status: z.string(),
});
/** An open issue where someone named the viewer, who has not replied since. */
const mention = issue.extend({
  project_id: z.string().optional(),
  comment_id: z.string().optional(),
  author: z.string().optional(),
  at: timestamp,
});
const snapshot = z.object({
  as_of: timestamp,
  truncated: z.boolean().optional(),
  waits_complete: z.boolean().optional().catch(undefined),
  // Missing on older servers. One bad record hides itself, never the others.
  mentions: z.array(z.unknown()).transform((records) => records.flatMap((record) => {
    const parsed = mention.safeParse(record);
    return parsed.success ? [parsed.data] : [];
  })).optional().catch(undefined),
  projects: z.array(
    z.object({
      id: z.string().min(1),
      mode: z.string(),
      title: z.string(),
      total: z.number().nonnegative(),
      completed: z.number().nonnegative(),
      status: z.string().optional().catch(undefined),
      /** Work that is neither done nor cancelled. `total - completed` includes cancelled issues. */
      open: z.number().nonnegative().optional().catch(undefined),
      last_progress: lastProgress.optional().catch(undefined),
      rows: z.array(row),
    }),
  ),
}).transform((value) => {
  const partial = value.projects.some((project) => project.rows.some((row) => row.waits?.partial));
  return {
    ...value,
    ...(partial ? { waits_complete: false } : {}),
    projects: value.projects.map((project) => ({
      ...project,
      rows: project.rows.map(({ waits, ...row }) => ({ ...row, ...(waits ? { waits: waits.valid } : {}) })),
    })),
  };
});
export type WorkspaceProgress = z.infer<typeof snapshot>;
export type ProgressMention = z.infer<typeof mention>;
export type ProgressRow = WorkspaceProgress["projects"][number]["rows"][number];

export function parseWorkspaceProgress(raw: unknown): WorkspaceProgress {
  const parsed = parseWithFallback<WorkspaceProgress | null>(raw, snapshot, null, {
    endpoint: "GET /api/workspace-progress",
  });
  // An incompatible server must not appear to be an empty workspace.
  if (!parsed) throw new Error("Invalid workspace progress response");
  return parsed;
}
