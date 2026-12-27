import type { ProjectSwimlanes } from "@multica/core/api";
import type { PropositionTree } from "@multica/core/api/schemas";
import type { ComputeJob, ComputeSnapshot } from "@multica/core/compute";
import { isActiveJob } from "../../compute/compute-model";

export const SWIMLANE_WINDOW_MS = 24 * 60 * 60 * 1000;

const agentStates = [
  "queue_key", "wait_reply", "pending_sched", "wait_bg", "thinking", "generating", "exec_cmd", "tool",
] as const;
export const TELEMETRY_STATES = [...agentStates, "compute_queued", "compute_running"] as const;
export type TelemetryState = (typeof TELEMETRY_STATES)[number];
const stateKinds = new Set<string>(agentStates);

// If runs overlap, count work before waiting. Within each group, the
// fixed priority keeps attribution independent of the server's row order.
const clockPriority: readonly TelemetryState[] = [
  "exec_cmd", "tool", "generating", "thinking", "compute_running",
  "compute_queued", "queue_key", "wait_reply", "pending_sched", "wait_bg",
];

type Interval = {
  id: string;
  start: number;
  end: number;
  node_id: string | null;
  state_kind: TelemetryState;
  parallelism?: boolean;
} & ({ task_id: string; tool_name: string; job?: never } | { job: ComputeJob });
type IntervalGroup = [Interval, ...Interval[]];
type Node = PropositionTree["nodes"][number];

export type SwimlaneFilters = {
  frontOnly: boolean;
  hideFinished: boolean;
};

export function swimlaneIntervals(data: ProjectSwimlanes, compute?: ComputeSnapshot) {
  const start = Date.parse(data.since);
  const end = start + SWIMLANE_WINDOW_MS;
  const intervals = data.spans.flatMap((span): Interval[] => {
    if (!isTelemetryState(span.state_kind) || !span.ended_at) return [];
    const from = Math.max(start, Date.parse(span.started_at));
    const to = Math.min(end, Date.parse(span.ended_at));
    return to > from ? [{ ...span, start: from, end: to, state_kind: span.state_kind }] : [];
  });

  // A disconnected host keeps its last snapshot. Do not continue accruing
  // runtime beyond that report until the daemon confirms the job again.
  const offline = new Map<string, number>();
  for (const host of compute?.hosts ?? []) {
    if (host.online) continue;
    for (const id of [host.daemon_id, ...host.daemon_ids]) offline.set(id, Date.parse(host.reported_at));
  }
  let computePartial = false;
  for (const job of compute?.jobs ?? []) {
    if (job.project_id && job.project_id !== data.project_id) continue;
    const lastReport = offline.get(job.daemon_id ?? "");
    const active = isActiveJob(job);
    if (active && lastReport !== undefined) computePartial = true;
    const created = Date.parse(job.created_at);
    const finished = active ? lastReport ?? end : Date.parse(job.completed_at ?? "");
    if (finished <= start || created >= end) continue;
    // A cancellation or failure can occur before the job starts.
    const queueOnly = !job.started_at && ["queued", "cancelled", "failed"].includes(job.status);
    // The compute snapshot may be newer than the telemetry window.
    const reportedStart = Date.parse(job.started_at ?? "");
    const started = queueOnly ? finished : active ? Math.min(reportedStart, finished) : reportedStart;
    if (!(created <= started && started <= finished)) {
      computePartial = true;
      continue;
    }
    const add = (state_kind: "compute_queued" | "compute_running", from: number, to: number) => {
      const left = Math.max(start, from);
      const right = Math.min(end, to);
      if (right > left) intervals.push({
        id: `${job.id}:${state_kind}`, node_id: job.node_id ?? null, job, state_kind, start: left, end: right,
      });
    };
    add("compute_queued", created, started);
    add("compute_running", started, finished);
  }
  return { start, end, intervals, computePartial };
}

function isTelemetryState(value: string): value is (typeof agentStates)[number] {
  return stateKinds.has(value);
}

export function wallClockByState(intervals: Interval[]) {
  const points = intervals.flatMap(({ parallelism, state_kind: kind, start, end }) => parallelism ? [] : [
    { at: start, kind, change: 1 },
    { at: end, kind, change: -1 },
  ]).sort((a, b) => a.at - b.at);
  const totals = new Map(TELEMETRY_STATES.map((kind) => [kind, 0]));
  const active = new Map(totals);
  let previous = points[0]?.at ?? 0;
  let state: TelemetryState | undefined;
  for (const { at, kind, change } of points) {
    if (state && at > previous) totals.set(state, (totals.get(state) ?? 0) + at - previous);
    active.set(kind, (active.get(kind) ?? 0) + change);
    state = clockPriority.find((candidate) => (active.get(candidate) ?? 0) > 0);
    previous = at;
  }
  return totals;
}

const finishedTasks = new Set(["completed", "failed", "cancelled"]);
const finishedNodes = new Set(["proved", "refuted", "pruned"]);

export function buildSwimlaneRows(
  tree: PropositionTree,
  spans: Interval[],
  taskStatuses: ProjectSwimlanes["task_statuses"],
  filters: SwimlaneFilters,
  focusId: string | null,
) {
  const byId = new Map(tree.nodes.map((node) => [node.id, node]));
  const front = new Set(tree.front_node_ids);
  const byNode = new Map<string | null, Interval[]>();
  for (const span of spans) {
    const id = span.node_id && byId.has(span.node_id) ? span.node_id : null;
    const row = byNode.get(id);
    if (row) row.push(span);
    else byNode.set(id, [span]);
  }

  const children = new Map<string | null, Node[]>();
  for (const node of tree.nodes) {
    const id = node.parent_node_id && byId.has(node.parent_node_id) ? node.parent_node_id : null;
    const branch = children.get(id);
    if (branch) branch.push(node);
    else children.set(id, [node]);
  }

  const rows: Array<{ node: Node | null; depth: number; active: boolean; tracks: Interval[][] }> = [];
  const include = (node: Node | null, depth: number) => {
    const id = node?.id ?? null;
    const active = id !== null && front.has(id);
    const all = byNode.get(id) ?? [];
    if (!node && all.length === 0) return;
    const focused = id !== null && id === focusId;
    if (filters.frontOnly && !active && !focused) return;

    let visible = all;
    if (filters.hideFinished) {
      const finished = node && finishedNodes.has(node.status) && !focused;
      visible = all.filter((span) => span.job
        ? isActiveJob(span.job)
        : !finished && !finishedTasks.has(taskStatuses[span.task_id] ?? ""));
      if (finished && visible.length === 0) return;
      if (all.length > 0 && visible.length === 0 && !active && !focused) return;
    }
    // Reserve tracks below the agent spans. Pack both phases of a job
    // together, even if another track frees up as its queue time ends.
    const agents: IntervalGroup[] = [];
    const jobs = new Map<string, IntervalGroup>();
    for (const span of visible) {
      if (!span.job) agents.push([span]);
      else {
        const phases = jobs.get(span.job.id);
        if (phases) phases.push(span);
        else jobs.set(span.job.id, [span]);
      }
    }
    rows.push({ node, depth, active, tracks: [...packTracks(agents), ...packTracks([...jobs.values()])] });
  };

  // The server's node order is stable. Walk depth first so a branch and its
  // descendants stay together even when siblings were created in between.
  const seen = new Set<string>();
  const visit = (roots: Node[]) => {
    const pending = roots.map((node) => ({ node, depth: 0 })).reverse();
    while (pending.length > 0) {
      const { node, depth } = pending.pop()!;
      if (seen.has(node.id)) continue;
      seen.add(node.id);
      include(node, depth);
      for (const child of (children.get(node.id) ?? []).toReversed()) {
        pending.push({ node: child, depth: depth + 1 });
      }
    }
  };
  include(null, 0);
  visit(children.get(null) ?? []);
  visit(tree.nodes.filter(({ id }) => !seen.has(id)));
  return rows;
}

function packTracks(groups: IntervalGroup[]) {
  const tracks: Interval[][] = [];
  groups.sort(([a], [b]) => a.start - b.start || a.end - b.end);
  for (const group of groups) {
    const track = tracks.find((items) => items[items.length - 1]!.end <= group[0].start);
    if (track) track.push(...group);
    else tracks.push(group);
  }
  return tracks;
}
