import { z } from "zod";
import { parseWithFallback } from "../api/schema";

export type ProgressWindow = "24h" | "3d" | "7d";
const timestamp = z.string().refine((value) => Number.isFinite(Date.parse(value)));
const issue = z.object({
  id: z.string().min(1),
  title: z.string(),
  identifier: z.string().optional(),
  status: z.string(),
});
const row = issue.extend({
  kind: z.enum(["issue", "node"]),
  needs_me: z.boolean(),
  attention: z.string().optional(),
  active: z.boolean(),
  completed: z.boolean(),
  visible: z.boolean(),
  issues: z.array(issue),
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
const snapshot = z.object({
  as_of: timestamp,
  truncated: z.boolean().optional(),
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
});
export type WorkspaceProgress = z.infer<typeof snapshot>;
export type ProgressRow = z.infer<typeof row>;

export function parseWorkspaceProgress(raw: unknown): WorkspaceProgress {
  const parsed = parseWithFallback<WorkspaceProgress | null>(raw, snapshot, null, {
    endpoint: "GET /api/workspace-progress",
  });
  // An incompatible server must not appear to be an empty workspace.
  if (!parsed) throw new Error("Invalid workspace progress response");
  return parsed;
}
