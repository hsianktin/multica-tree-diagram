import { z } from "zod";

const count = z.number().int().nonnegative();
const fraction = z.number().nonnegative().nullable();

const tokenCounts = z.object({
  input_tokens: count,
  output_tokens: count,
  cached_input_tokens: count,
  inference_tokens: count,
});

const usage = z.object({
  tokens: tokenCounts,
  by_source: z.record(z.string(), tokenCounts).default({}),
  wall_ms: count,
  queue_key_ms: count,
  effective_ms: count,
});

export const ProjectTelemetryBillingSchema = z.object({
  workspace_id: z.string(),
  project_id: z.string(),
  since: z.string(),
  until: z.string(),
  health: z.object({
    occupied_slots: count,
    tokens_24h: count,
    queue_key_share: fraction,
    prefix_cache_hit_rate: fraction,
  }),
  total: usage,
  unlinked: usage,
  branches: z.array(z.object({
    node_id: z.string(),
    parent_id: z.string().nullable(),
    title: z.string(),
    status: z.string(),
    depth: count,
    descendant_count: count,
    direct: usage,
    subtree: usage,
    pruning: z.object({
      released_slots: count,
      estimated_saved_tokens: count.nullable(),
    }),
    high_spend_no_progress: z.boolean(),
    abnormal_key_wait: z.boolean(),
  })),
});

export type ProjectTelemetryBilling = z.infer<typeof ProjectTelemetryBillingSchema>;
