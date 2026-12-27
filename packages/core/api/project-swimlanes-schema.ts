import { z } from "zod";

const SwimlaneSpanSchema = z.object({
  id: z.string(),
  task_id: z.string(),
  node_id: z.string().nullable(),
  state_kind: z.string(),
  started_at: z.iso.datetime({ offset: true }),
  ended_at: z.iso.datetime({ offset: true }).nullable(),
  tool_name: z.string().default(""),
  parallelism: z.boolean().default(false),
});

export const ProjectSwimlanesSchema = z.object({
  project_id: z.string(),
  since: z.iso.datetime({ offset: true }),
  spans: z.array(SwimlaneSpanSchema).nullable().transform((spans) => spans ?? []),
  task_statuses: z.record(z.string(), z.string()).default({}),
  truncated: z.boolean().default(false),
});

export type ProjectSwimlanes = z.infer<typeof ProjectSwimlanesSchema>;
