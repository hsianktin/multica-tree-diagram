import { z } from "zod";
import { parseWithFallback } from "../api/schema";

/**
 * Read model of `GET /api/projects/:id/coordination`: who asked whom for what
 * in one project, and where that stopped. The server judges every exchange
 * from stored records. This file parses the result and picks what to draw.
 */

export type CoordinationWindow = "24h" | "3d" | "7d";
export const COORDINATION_WINDOWS: Record<CoordinationWindow, number> = { "24h": 24, "3d": 72, "7d": 168 };

const time = z.string().transform((value, ctx) => {
  const at = Date.parse(value);
  if (Number.isFinite(at)) return at;
  ctx.addIssue({ code: "custom", message: "invalid time" });
  return z.NEVER;
});
const optionalTime = time.nullish().catch(undefined);

const states = [
  "undelivered", "failed", "cancelled", "no_run", "no_response",
  "waiting_member", "queued", "working", "settling", "answered", "note", "unknown",
] as const;
export type CoordinationState = (typeof states)[number];

const actor = z.object({ type: z.string(), id: z.string().optional(), name: z.string().optional() });

const conversation = z.object({
  id: z.string().min(1),
  // An unknown kind from a newer server is drawn like an ordinary issue.
  kind: z.enum(["manager", "node", "issue", "external", "member"]).catch("issue"),
  node_id: z.string().optional(),
  title: z.string(),
  identifier: z.string().optional(),
  status: z.string().optional(),
  parent_id: z.string().optional(),
  assignee: actor.optional().catch(undefined),
  opened_at: optionalTime,
  depends_on: z.array(z.string()).catch([]),
});

const step = z.object({
  step: z.string(),
  at: optionalTime,
  actor: actor.optional().catch(undefined),
  issue_id: z.string().optional(),
  run_id: z.string().optional(),
});

const exchange = z.object({
  id: z.string().min(1),
  type: z.string(),
  kind: z.string(),
  notice_id: z.string().optional(),
  from: z.string().min(1),
  to: z.string().min(1),
  at: time,
  actor,
  // A state this client does not know must never look answered or stopped.
  state: z.enum(states).catch("unknown"),
  state_since: optionalTime,
  basis: z.enum(["recorded", "inferred", "incomplete"]).catch("incomplete"),
  reason: z.string().optional().catch(undefined),
  cause_id: z.string().optional().catch(undefined),
  comment: z.object({ issue_id: z.string().min(1), id: z.string().min(1) }).optional().catch(undefined),
  next_action: z.string().optional().catch(undefined),
  steps: z.array(step).catch([]),
});

const run = z.object({
  id: z.string().min(1),
  issue_id: z.string().min(1),
  status: z.string(),
  start: time,
  end: optionalTime,
});

const wait = z.object({
  id: z.string().min(1),
  issue_id: z.string().min(1),
  kind: z.string(),
  since: time,
  until: optionalTime,
});

const envelope = z.object({
  as_of: time,
  since: time,
  ledger_since: optionalTime,
  mode: z.string().catch(""),
  truncated: z.boolean().catch(true),
  restricted: z.boolean().catch(true),
  total_conversations: z.number().nonnegative().catch(0),
  conversations: z.array(z.unknown()),
  exchanges: z.array(z.unknown()),
  runs: z.array(z.unknown()).catch([]),
  waits: z.array(z.unknown()),
});

export type CoordinationActor = z.infer<typeof actor>;
export type CoordinationConversation = z.infer<typeof conversation>;
export type CoordinationExchange = z.infer<typeof exchange>;
export type CoordinationRun = z.infer<typeof run>;
export type CoordinationWait = z.infer<typeof wait>;
export type ProjectCoordination = Omit<z.infer<typeof envelope>, "conversations" | "exchanges" | "runs" | "waits"> & {
  conversations: CoordinationConversation[];
  exchanges: CoordinationExchange[];
  runs: CoordinationRun[];
  waits: CoordinationWait[];
  /** Rows this client could not read. The rest is still shown. */
  dropped: number;
};

export function parseProjectCoordination(raw: unknown): ProjectCoordination {
  const parsed = parseWithFallback<z.infer<typeof envelope> | null>(raw, envelope, null, {
    endpoint: "GET /api/projects/:id/coordination",
  });
  // An incompatible server must not look like a project where nothing is stuck.
  if (!parsed) throw new Error("Invalid project coordination response");
  let dropped = 0;
  // One malformed row costs that row, never the whole list.
  const rows = <T>(values: unknown[], schema: z.ZodType<T>): T[] =>
    values.flatMap((value) => {
      const row = schema.safeParse(value);
      if (row.success) return [row.data];
      dropped++;
      return [];
    });
  const conversations = rows(parsed.conversations, conversation);
  const known = new Set(conversations.map((c) => c.id));
  const exchanges = rows(parsed.exchanges, exchange).filter((e) => {
    const placed = known.has(e.from) && known.has(e.to);
    if (!placed) dropped++;
    return placed;
  });
  const waits = rows(parsed.waits, wait).filter((w) => {
    const placed = known.has(w.issue_id);
    if (!placed) dropped++;
    return placed;
  });
  return { ...parsed, conversations, exchanges, waits, runs: rows(parsed.runs, run), dropped };
}

export type CoordinationGroup = "stopped" | "waiting" | "active" | "rest";

export const COORDINATION_GRACE = 15 * 60_000;

/** `rest` covers everything that needs no reaction, unknown included. */
export function coordinationGroup(e: Pick<CoordinationExchange, "state">): CoordinationGroup {
  switch (e.state) {
    case "undelivered":
    case "failed":
    case "cancelled":
    case "no_run":
    case "no_response":
      return "stopped";
    case "waiting_member":
    case "queued":
      return "waiting";
    case "working":
      return "active";
    default:
      return "rest";
  }
}

export const isOpenExchange = (e: CoordinationExchange) => coordinationGroup(e) !== "rest";

export interface CoordinationOverview {
  stopped: CoordinationExchange[];
  /** People, and queues that have not moved for longer than the grace period. */
  waiting: CoordinationExchange[];
  waits: CoordinationWait[];
  /** Unresolved requests whose record is hidden or cut off. */
  unknown: number;
  /** False when absence proves nothing, so "all clear" must not be shown. */
  complete: boolean;
}

export function coordinationOverview(data: ProjectCoordination): CoordinationOverview {
  const since = (e: CoordinationExchange) => e.state_since ?? e.at;
  const oldest = (a: CoordinationExchange, b: CoordinationExchange) => since(a) - since(b);
  const unknown = data.exchanges.filter((e) => e.state === "unknown").length;
  return {
    stopped: data.exchanges.filter((e) => coordinationGroup(e) === "stopped").sort(oldest),
    waiting: data.exchanges
      .filter((e) => e.state === "waiting_member" || (e.state === "queued" && data.as_of - since(e) >= COORDINATION_GRACE))
      .sort(oldest),
    waits: [...data.waits].sort((a, b) => a.since - b.since),
    unknown,
    complete: !data.truncated && !data.restricted && data.dropped === 0 && unknown === 0,
  };
}

/** What led to an exchange and what it led to, along recorded causes only. */
export function coordinationChain(id: string, all: CoordinationExchange[]): CoordinationExchange[] {
  const byId = new Map(all.map((e) => [e.id, e]));
  const effects = new Map<string, CoordinationExchange[]>();
  for (const e of all) if (e.cause_id) effects.set(e.cause_id, [...(effects.get(e.cause_id) ?? []), e]);
  const seen = new Set<string>();
  for (let e = byId.get(id); e && !seen.has(e.id); e = e.cause_id ? byId.get(e.cause_id) : undefined) seen.add(e.id);
  const next = [id];
  while (next.length) {
    for (const e of effects.get(next.pop()!) ?? []) {
      if (!seen.has(e.id)) {
        seen.add(e.id);
        next.push(e.id);
      }
    }
  }
  return all.filter((e) => seen.has(e.id)).sort((a, b) => a.at - b.at);
}

export interface CoordinationSelection {
  exchange?: string;
  conversation?: string;
}

/** Depth first with the manager on top, and people and other projects last. */
export function orderConversations(list: CoordinationConversation[]) {
  const ids = new Set(list.map((c) => c.id));
  const children = new Map<string, CoordinationConversation[]>();
  for (const c of list) if (c.parent_id && ids.has(c.parent_id)) children.set(c.parent_id, [...(children.get(c.parent_id) ?? []), c]);
  const rank = { manager: 0, node: 1, issue: 1, external: 2, member: 3 };
  const out: { conversation: CoordinationConversation; depth: number }[] = [];
  const seen = new Set<string>();
  const walk = (conversation: CoordinationConversation, depth: number) => {
    if (seen.has(conversation.id)) return;
    seen.add(conversation.id);
    out.push({ conversation, depth });
    for (const child of children.get(conversation.id) ?? []) walk(child, depth + 1);
  };
  const roots = list.filter((c) => !c.parent_id || !ids.has(c.parent_id));
  for (const c of roots.sort((a, b) => rank[a.kind] - rank[b.kind])) walk(c, 0);
  // A parent cycle has no root. Its members are still conversations.
  for (const c of list) walk(c, 0);
  return out;
}

/**
 * What the picture draws. By default only open exchanges, the conversations at
 * their ends and the parents of those. Choosing something adds its own history.
 */
export function drawnCoordination(
  data: ProjectCoordination,
  { every, from, selection }: { every: boolean; from: number; selection: CoordinationSelection },
) {
  const byId = new Map(data.conversations.map((c) => [c.id, c]));
  const chain = selection.exchange ? coordinationChain(selection.exchange, data.exchanges) : [];
  const chosen = new Set(chain.map((e) => e.id));
  const mine = (e: CoordinationExchange) => e.from === selection.conversation || e.to === selection.conversation;
  const exchanges = data.exchanges.filter((e) => isOpenExchange(e) || chosen.has(e.id) || (e.at >= from && (every || mine(e))));
  const keep = new Set<string>();
  const add = (id?: string) => {
    for (let c = id ? byId.get(id) : undefined; c && !keep.has(c.id); c = c.parent_id ? byId.get(c.parent_id) : undefined) keep.add(c.id);
  };
  for (const e of exchanges) {
    add(e.from);
    add(e.to);
  }
  for (const w of data.waits) add(w.issue_id);
  add(selection.conversation);
  if (keep.size) add(data.conversations.find((c) => c.kind === "manager")?.id);
  return { rows: orderConversations(data.conversations.filter((c) => keep.has(c.id))), exchanges, chain };
}
