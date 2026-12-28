import { z } from "zod";

const probability = z.number().min(0).max(1);
const count = z.number().int().nonnegative();
const timestamp = z.string().refine(value => Number.isFinite(Date.parse(value)), "Invalid timestamp");
const scoreBin = z.tuple([count, z.number().nonnegative(), count]).refine(([n, sum, hits]) => hits <= n && sum <= n + 1e-8, "Invalid calibration bin");
const path = z.object({ provider: z.string(), model: z.string() });

const calibration = z.object({
  n: count,
  brier: z.number().nonnegative(),
  log_loss: z.number().nonnegative(),
  baseline_brier: z.number().nonnegative(),
  baseline_log_loss: z.number().nonnegative(),
  worse_than_baseline: z.boolean(),
  p_bins: z.array(scoreBin),
  daily: z.array(z.object({day: z.string(), n: count, brier: probability})).optional(),
  q_bins: z.array(scoreBin),
});
const estimate = z.object({
  p: probability,
  lower: probability,
  upper: probability,
  q: probability,
  confidence: probability,
  midpoint_seconds: z.tuple([z.number(), z.number(), z.number()]),
  outside_range: z.boolean(),
});

export const CachePredictionSchema = z.object({
  as_of: timestamp,
  gap_basis: z.string(),
  measured_gap_bounds_seconds: z.array(z.number()),
  models: z.array(z.object({
    path,
    grid_weights: z.string(),
    step: z.number().positive().max(11),
    curve: z.array(estimate.extend({ seconds: z.number() })),
    samples: count,
    sessions: count,
    effective_samples: z.number().nonnegative(),
    prior_only: z.boolean(),
    prior_dominant: z.boolean(),
    min_seconds: z.number(),
    max_seconds: z.number(),
    latest_at: timestamp.optional(),
    measured_gap_bins: z.array(z.tuple([count, count])),
    measured_ratio_bins: z.array(z.array(count)),
    calibration: calibration.optional(),
   }).transform(({grid_weights, ...model}, ctx) => {
    try {
      const bytes = Uint8Array.from(atob(grid_weights), c => c.charCodeAt(0));
      const entries: [number, number][] = [];
      let cursor = 0, index = 0, prior1 = 0, prior2 = 0, prior3 = 0, run = 0;
      const nB = Math.round(11 / model.step) + 1;
      function varint() {
        let value = 0, scale = 1;
        for (let i = 0; i < 8; i++) {
          const byte = bytes[cursor++];
          if (byte === undefined) throw new Error("truncated grid");
          value += (byte & 127) * scale;
          if (byte < 128) return value;
          scale *= 128;
        }
        throw new Error("invalid grid delta");
      }
      while (cursor < bytes.length) {
        const gap = varint();
        if (entries.length && gap === 0) throw new Error("duplicate grid index");
        index += gap;
        if (gap !== 1 || index % nB === 0) run = 0;
        const delta = varint();
        const predicted = run === 0 ? 0 : run === 1 ? prior1 : run === 2 ? 2 * prior1 - prior2 : 3 * prior1 - 3 * prior2 + prior3;
        const logWeight = predicted + (delta % 2 ? -(delta + 1) / 2 : delta / 2);
        if (!Number.isSafeInteger(logWeight) || index >= (Math.round(32/model.step)+1)*nB) throw new Error("invalid grid index");
        entries.push([index, logWeight / 1e7]);
        [prior1, prior2, prior3] = [logWeight, prior1, prior2];
        run++;
      }
      const max = entries.reduce((m, [, log]) => Math.max(m, log), -Infinity);
      const total = entries.reduce((sum, [, log]) => sum + Math.exp(log - max), 0);
      if (!entries.length) return {...model, cells: []};
      if (!total) throw new Error("empty grid");
      const cells = entries.map(([index, log]) => ({
        a: -16 + Math.floor(index / nB) * model.step,
        b: Math.exp(-6 + index % nB * model.step),
        log_weight: log - max - Math.log(total),
        weight: Math.exp(log - max) / total,
      }));
      return {...model, cells};
    } catch {
      ctx.addIssue({code: "custom", message: "Invalid cache grid"});
      return z.NEVER;
    }
  })),
  agent_ids: z.array(z.string()).default([]),
  statuses: z.array(z.string()).default([]),
  sessions: z.array(z.tuple([
    z.string(), z.string(), z.string(), count, z.number().int().min(-1), count,
    z.number().int().min(-8640000000000000).max(8640000000000000).nullable().optional(),
    z.tuple([probability, probability, probability, probability, z.tuple([z.number(), z.number(), z.number()]), z.boolean()]).optional(),
    z.array(z.tuple([z.number(), z.boolean(), z.number().nonnegative()])).optional(),
  ])),
}).transform(({agent_ids, statuses, sessions, ...snapshot}, ctx) => {
  const decoded: {
    session: string; issue: string; chat: string; agent_id: string;
    path: z.infer<typeof path>; status: string; last_request_at?: string;
    local_evidence?: {log_gap: number; hit: boolean; weight: number}[];
    prediction?: z.infer<typeof estimate>;
  }[] = [];
  for (const [session, issue, chat, agentIndex, route, statusIndex, last, prediction, evidence] of sessions) {
    const agent_id = agent_ids[agentIndex], status = statuses[statusIndex];
    const model = route < 0 ? undefined : snapshot.models[route];
    if (agent_id === undefined || status === undefined || (route >= 0 && !model) || (prediction && (!model?.cells.length || last == null))) {
      ctx.addIssue({code: "custom", message: "Invalid cache session reference"});
      return z.NEVER;
    }
    const decodedSession: typeof decoded[number] = {
      session, issue, chat, agent_id, status, path: model?.path ?? {provider: "", model: ""},
    };
    if (last != null) decodedSession.last_request_at = new Date(last).toISOString();
    if (prediction) {
      const [p, lower, upper, q, midpoint_seconds, outside_range] = prediction;
      decodedSession.prediction = {p, lower, upper, q, confidence: Math.max(q, 1-q), midpoint_seconds, outside_range};
    }
    if (evidence) decodedSession.local_evidence = evidence.map(([log_gap, hit, weight]) => ({log_gap, hit, weight}));
    decoded.push(decodedSession);
  }
  return {...snapshot, sessions: decoded};
});

/** Decode the compact model payload before synchronous schema validation. */
export async function decompressCachePredictionGrids(value: unknown): Promise<unknown> {
  if (!value || typeof value !== "object" || !("models" in value) || !Array.isArray(value.models)) return value;
  try {
    const models = await Promise.all(value.models.map(async (model: unknown) => {
      if (!model || typeof model !== "object" || !("grid_weights" in model) || typeof model.grid_weights !== "string") return model;
      if (!model.grid_weights) return model;
      const compressed = Uint8Array.from(atob(model.grid_weights), c => c.charCodeAt(0));
      const stream = new Blob([compressed]).stream().pipeThrough(new DecompressionStream("gzip"));
      const bytes = new Uint8Array(await new Response(stream).arrayBuffer());
      let binary = "";
      for (const byte of bytes) binary += String.fromCharCode(byte);
      return {...model, grid_weights: btoa(binary)};
    }));
    for (let i = 0; i < models.length; i++) {
      const model = models[i];
      if (model && typeof model === "object" && "grid_ref" in model) {
        const ref = model.grid_ref;
        if (typeof ref !== "number" || !Number.isInteger(ref) || ref < 0 || ref >= i) return null;
        const source = models[ref];
        if (!source || typeof source !== "object" || !("grid_weights" in source) || typeof source.grid_weights !== "string") return null;
        models[i] = {...model, grid_weights: source.grid_weights};
      }
    }
    return {...value, models};
  } catch {
    return null;
  }
}

export type CachePredictionSnapshot = z.infer<typeof CachePredictionSchema>;
export type CacheModelPosterior = CachePredictionSnapshot["models"][number];
export type CacheSessionPrediction = CachePredictionSnapshot["sessions"][number];
