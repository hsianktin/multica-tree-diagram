import { createSimulation, settle, DEFAULT_FORCES, type SpringEdge } from "./issue-graph-physics";
import type { PropositionTree, ResearchActivity } from "@multica/core/api/schemas";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import type { IssueStatusCategory, TimelineEntry } from "@multica/core/types";

const MIN_RADIUS = 16;
const MAX_RADIUS = 40;
/** A root stands out even before anything hangs on it. */
const ROOT_RADIUS = 28;
/** Space left between circles once a layout settles. */
const CIRCLE_GAP = 14;

const relations = ["SUBSET", "AND", "OR", "REFUTATION"] as const;
export function branchRelations(node: PropositionTree["nodes"][number]): readonly (typeof relations)[number][] {
  if (node.status === "pending" || node.status === "running") return relations;
  if (!node.parent_node_id && (node.status === "proved" || node.status === "refuted")) return ["SUBSET"];
  return [];
}

type CategoryOf = (key: string) => IssueStatusCategory;
export type NodeIssues = Record<"open" | "done" | "cancelled", ResearchActivity[]>;

export function singleNodeIssue({ open, done, cancelled }: NodeIssues) {
  if (open.length + done.length + cancelled.length !== 1) return undefined;
  return open[0] ?? done[0] ?? cancelled[0];
}

function issueGroup(category: IssueStatusCategory) {
  return category === "done" || category === "cancelled" ? category : "open";
}

export function groupNodeIssues(tree: PropositionTree, categoryOf: CategoryOf) {
  const byNode = new Map<string, NodeIssues>();
  const seen = new Set<string>();
  for (const row of tree.issue_activity ?? []) {
    if (row.binding === "manager" || seen.has(row.issue_id)) continue;
    seen.add(row.issue_id);
    const groups: NodeIssues = byNode.get(row.node_id) ?? { open: [], done: [], cancelled: [] };
    groups[issueGroup(categoryOf(row.status))].push(row);
    byNode.set(row.node_id, groups);
  }
  return byNode;
}

// The timeline is oldest first. Walk back through renames to avoid attributing
// an earlier completion to the newer follow-up title.
export function issueHistory(entries: TimelineEntry[], currentTitle: string, categoryOf: CategoryOf) {
  const history: { id: string; createdAt: string; kind: "completed" | "reopened" | "cancelled"; title: string }[] = [];
  let title = currentTitle;
  for (let i = entries.length - 1; i >= 0; i--) {
    const entry = entries[i]!;
    if (entry.type !== "activity") continue;
    const { from, to } = entry.details ?? {};
    if (entry.action === "title_changed" && typeof from === "string") title = from;
    if (entry.action !== "status_changed" || typeof from !== "string" || typeof to !== "string") continue;
    const before = issueGroup(categoryOf(from));
    const after = issueGroup(categoryOf(to));
    if (before === after) continue;
    const kind = after === "open" ? "reopened" : after === "done" ? "completed" : "cancelled";
    history.push({ id: entry.id, createdAt: entry.created_at, kind, title });
  }
  return history.reverse();
}

/** Top-left corner of a circle's bounding box. */
export type CardPosition = { x: number; y: number };
export type Circle = CardPosition & { radius: number };

type OpenStatus = Exclude<IssueStatusCategory, "done" | "cancelled">;
// One label per node, independent of issue activity order.
const priority: Record<OpenStatus, number> = { backlog: 1, todo: 2, in_review: 3, in_progress: 4, blocked: 5 };

export interface NodeWork {
  status?: OpenStatus;
  tasks: number;
  jobs: string[];
}

// Issue state outlives the worker heartbeat. Keep it separate from the
// scientific verdict and never manufacture a Front entry for an idle issue.
export function buildNodeWork(tree: PropositionTree, categoryOf = buildIssueStatusCatalog(undefined).categoryOf) {
  const work = new Map<string, NodeWork>();
  for (const row of tree.issue_activity ?? []) {
    // The binding identifies the project's manager issue by ID, regardless of assignee.
    if (row.binding === "manager") continue;
    const entry: NodeWork = work.get(row.node_id) ?? { tasks: 0, jobs: [] };
    entry.tasks += row.active_task_ids.length;
    const category = categoryOf(row.status);
    if (category !== "done" && category !== "cancelled" &&
        (!entry.status || priority[category] > priority[entry.status])) {
      entry.status = category;
    }
    for (const job of row.active_jobs) entry.jobs.push(job.workload || job.id);
    work.set(row.node_id, entry);
  }
  // A Front update may arrive before the issue snapshot catches up.
  const live = new Set(tree.front_node_ids);
  for (const run of tree.live_runs ?? []) live.add(run.node_id);
  for (const node of tree.nodes) {
    if (node.status === "pruned") {
      work.delete(node.id);
      continue;
    }
    const entry = work.get(node.id);
    const followUp = (node.status === "proved" || node.status === "refuted") && live.has(node.id);
    if (!entry?.status && (entry?.tasks || entry?.jobs.length || followUp)) {
      work.set(node.id, { tasks: 0, jobs: [], ...entry, status: "in_progress" });
    }
  }
  return work;
}

/**
 * What an open node shows: the server's work state, with runs the Front already
 * reports counted on their node and its ancestors. An older server sends no
 * work states, which leaves the scientific status.
 */
export function buildNodeStates(tree: PropositionTree) {
  const nodes = new Map(tree.nodes.map((node) => [node.id, node]));
  const isOpen = (node: Proposition) => node.status === "pending" || node.status === "running";
  const states = new Map(tree.nodes.map((node) =>
    [node.id, isOpen(node) ? tree.node_states?.[node.id] || node.status : node.status]));
  if (!tree.node_states) return states;
  const seen = new Set<string>();
  const running = (tree.live_runs ?? []).filter((run) => run.run_status === "running").map((run) => run.node_id);
  for (const start of running) {
    let node = nodes.get(start);
    while (node && node.status !== "pruned" && !seen.has(node.id)) {
      seen.add(node.id);
      if (isOpen(node)) states.set(node.id, "running");
      node = node.parent_node_id ? nodes.get(node.parent_node_id) : undefined;
    }
  }
  return states;
}

export function buildNodeWaits(tree: PropositionTree) {
  const nodes = new Map(tree.nodes.map((node) => [node.id, node]));
  const waits = new Map<string, Map<string, NonNullable<ResearchActivity["resource_waits"]>[number]>>();
  for (const row of tree.issue_activity ?? []) {
    if (row.binding === "manager" || !row.resource_waits?.length) continue;
    let node = nodes.get(row.node_id);
    const seen = new Set<string>();
    while (node && node.status !== "pruned" && !seen.has(node.id)) {
      seen.add(node.id);
      const entries = waits.get(node.id) ?? new Map();
      for (const wait of row.resource_waits) entries.set(wait.id, wait);
      waits.set(node.id, entries);
      node = node.parent_node_id ? nodes.get(node.parent_node_id) : undefined;
    }
  }
  return new Map([...waits].map(([id, rows]) => [id, [...rows.values()]]));
}

type Proposition = PropositionTree["nodes"][number];
const PADDING = 28;

type LayoutEdge = { source: string; target: string };

export function dependencyEdges(tree: PropositionTree, visible: Set<string>): LayoutEdge[] {
  // Stored references run from the citing node to its input.
  const edges = (tree.references ?? []).map(({ source_node_id, target_node_id }) =>
    ({ source: target_node_id, target: source_node_id }),
  );
  for (const [target, proof] of Object.entries(tree.proofs ?? {})) {
    for (const argument of proof.input.arguments) {
      for (const source of argument.premise_ids) edges.push({ source, target });
    }
  }
  return edges.filter(({ source, target }) => source !== target && visible.has(source) && visible.has(target));
}

/**
 * A node grows with what hangs on it: nodes that depend on it count fully, and
 * its own inputs, direct children and linked issues count half, a quarter for
 * an issue. The square root keeps a hub from dwarfing the rest, and whole steps
 * keep the layout still while small counts change.
 */
export function nodeRadii(tree: PropositionTree): Map<string, number> {
  const weights = new Map(tree.nodes.map(({ id }) => [id, 0]));
  const add = (id: string, weight: number) => {
    const current = weights.get(id);
    if (current !== undefined) weights.set(id, current + weight);
  };
  // One pair counts once, however many references and arguments repeat it.
  const pairs = new Map(dependencyEdges(tree, new Set(weights.keys()))
    .map((edge) => [JSON.stringify([edge.source, edge.target]), edge]));
  for (const { source, target } of pairs.values()) {
    add(source, 1);
    add(target, 0.5);
  }
  for (const { id, parent_node_id: parent } of tree.nodes) if (parent && parent !== id) add(parent, 0.5);
  const issues = new Set<string>();
  for (const { binding, issue_id: issue, node_id: node } of tree.issue_activity ?? []) {
    if (binding === "manager" || issues.has(issue)) continue;
    issues.add(issue);
    add(node, 0.25);
  }
  const roots = new Set(tree.nodes.filter((node) => !node.parent_node_id).map(({ id }) => id));
  return new Map(Array.from(weights, ([id, weight]) =>
    [id, Math.min(MAX_RADIUS, Math.max(roots.has(id) ? ROOT_RADIUS : 0, MIN_RADIUS + 2 * Math.round(3 * Math.sqrt(weight))))]));
}

/** Expand a settled field uniformly around its center to keep circles clear. */
export function circleClearanceScale(nodes: readonly Circle[], gap: number) {
  let scale = 1;
  for (const [index, a] of nodes.entries()) {
    for (let right = index + 1; right < nodes.length; right += 1) {
      const b = nodes[right]!;
      const separation = Math.hypot(a.x - b.x, a.y - b.y);
      if (separation > 0) scale = Math.max(scale, (a.radius + b.radius + gap) / separation);
    }
  }
  return scale;
}

/** A branch needs this many nodes to stand as a cluster of its own. */
const CLUSTER_SIZE = 6;

/**
 * The branch each node belongs to: its nearest ancestor, or itself, with enough
 * nodes below it that no larger branch inside claims. What hangs directly on a
 * root has no cluster. Clusters depend on the whole tree, not on what is shown.
 */
export function nodeClusters(tree: PropositionTree): Map<string, string> {
  const children = new Map<string, string[]>();
  const known = new Set(tree.nodes.map(({ id }) => id));
  const roots: string[] = [];
  for (const { id, parent_node_id: parent } of tree.nodes) {
    if (!parent || parent === id || !known.has(parent)) { roots.push(id); continue; }
    const siblings = children.get(parent);
    if (siblings) siblings.push(id);
    else children.set(parent, [id]);
  }
  // Parents precede their descendants, and a cycle has no root to start from.
  const order = [...roots];
  for (const id of order) for (const child of children.get(id) ?? []) order.push(child);
  const top = new Set(roots);
  const pending = new Map<string, string[]>();
  const clusters = new Map<string, string>();
  for (const id of order.reverse()) {
    const members = [id, ...(children.get(id) ?? []).flatMap((child) => pending.get(child) ?? [])];
    if (top.has(id)) continue;
    if (members.length < CLUSTER_SIZE) pending.set(id, members);
    else for (const member of members) clusters.set(member, id);
  }
  return clusters;
}

/** Starting points on circles around the root, each branch in its own sector. */
function branchSeeds(nodes: readonly Proposition[], branches: readonly SpringEdge[], spacing: number) {
  const parents = new Map(nodes.map(({ id, parent_node_id: parent }) => [id, parent]));
  const children = new Map<string, string[]>();
  const nested = new Set<string>();
  for (const { source, target, staged } of branches) {
    if (staged) continue;
    const [parent, child] = parents.get(target) === source ? [source, target] : [target, source];
    if (nested.has(child)) continue;
    nested.add(child);
    children.set(parent, [...children.get(parent) ?? [], child]);
  }
  const seeds = new Map<string, CardPosition>();
  const leaves = new Map<string, number>();
  const count = (id: string, seen: Set<string>): number => {
    if (seen.has(id)) return 0;
    seen.add(id);
    const total = Math.max(1, (children.get(id) ?? []).reduce((sum, child) => sum + count(child, seen), 0));
    leaves.set(id, total);
    return total;
  };
  const place = (id: string, from: number, to: number, depth: number) => {
    if (seeds.has(id)) return;
    const angle = (from + to) / 2;
    seeds.set(id, { x: Math.cos(angle) * depth * spacing, y: Math.sin(angle) * depth * spacing });
    let start = from;
    for (const child of children.get(id) ?? []) {
      const end = start + (to - from) * leaves.get(child)! / leaves.get(id)!;
      place(child, start, end, depth + 1);
      start = end;
    }
  };
  const roots = nodes.filter(({ id }) => !nested.has(id)).map(({ id }) => id);
  // A cycle has no root. Start from its first node.
  const starts = [...roots, ...nodes.map(({ id }) => id)];
  const seen = new Set<string>();
  const tops = starts.filter((id) => !seen.has(id) && count(id, seen) > 0);
  const total = tops.reduce((sum, id) => sum + leaves.get(id)!, 0);
  let angle = 0;
  for (const id of tops) {
    const next = angle + 2 * Math.PI * leaves.get(id)! / total;
    place(id, angle, next, tops.length > 1 ? 1 : 0);
    angle = next;
  }
  return seeds;
}

/** How far from the middle of its cluster, or of the field for a loose node, a live node settles. */
export function frontierTargets(ids: readonly string[], front: ReadonlySet<string>, clusters: ReadonlyMap<string, string>) {
  const sizes = new Map<string | undefined, number>();
  for (const id of ids) sizes.set(clusters.get(id), (sizes.get(clusters.get(id)) ?? 0) + 1);
  return new Map(ids.filter((id) => front.has(id) && ids.length > 1).map((id) => {
    return [id, (MIN_RADIUS + CIRCLE_GAP) * Math.sqrt(sizes.get(clusters.get(id))!) * 2.3];
  }));
}

function layoutComponent(
  visible: Proposition[], edges: SpringEdge[], front: ReadonlySet<string>,
  radii: ReadonlyMap<string, number>, clusters: ReadonlyMap<string, string>,
) {
  const ordered = [...visible].sort((a, b) => a.id.localeCompare(b.id));
  const starts = branchSeeds(ordered, edges, 4 * MAX_RADIUS);
  const targets = frontierTargets(ordered.map(({ id }) => id), front, clusters);
  const simulation = createSimulation(ordered.map(({ id }) => ({
    id, ...starts.get(id)!, radius: radii.get(id)!, radialTarget: targets.get(id), group: clusters.get(id),
  })));
  // A finite, deterministic solve; view gestures only move existing coordinates.
  settle(simulation, edges, DEFAULT_FORCES);

  const scale = circleClearanceScale(simulation.nodes, CIRCLE_GAP);
  const minX = Math.min(...simulation.nodes.map(({ x, radius }) => x * scale - radius));
  const minY = Math.min(...simulation.nodes.map(({ y, radius }) => y * scale - radius));
  const nodes = visible.map((item) => {
    const { x, y, radius } = simulation.byId.get(item.id)!;
    return { item, radius, x: x * scale - radius - minX + PADDING, y: y * scale - radius - minY + PADDING };
  });
  return {
    nodes,
    width: Math.max(...nodes.map(({ x, radius }) => x + 2 * radius + PADDING)),
    height: Math.max(...nodes.map(({ y, radius }) => y + 2 * radius + PADDING)),
  };
}

/**
 * The same links drive both the initial layout and live simulation. A parent
 * holds its children close, in any direction. A dependency joins separate lines
 * of work, so it pushes the consumer to the right of its input.
 */
export function propositionSprings(branches: readonly LayoutEdge[], dependencies: readonly LayoutEdge[]): SpringEdge[] {
  return [
    ...undirected(branches),
    ...unique(dependencies).map((edge) => ({ ...edge, staged: true })),
  ];
}

function undirected(edges: readonly LayoutEdge[]): LayoutEdge[] {
  return unique(edges.map(({ source, target }) =>
    source < target ? { source, target } : { source: target, target: source }));
}

function unique(edges: readonly LayoutEdge[]): LayoutEdge[] {
  return [...new Map(edges.map(({ source, target }) =>
    [JSON.stringify([source, target]), { source, target }] as const)).entries()].sort(([a], [b]) => a.localeCompare(b)).map(([, edge]) => edge);
}

function layoutForest(
  visible: Proposition[], branches: LayoutEdge[], dependencies: LayoutEdge[],
  front: ReadonlySet<string>, radii: ReadonlyMap<string, number>, clusters: ReadonlyMap<string, string>,
) {
  if (!visible.length) return { nodes: [], width: 2 * PADDING, height: 2 * PADDING };
  const links = propositionSprings(branches, dependencies);
  const neighbours = new Map(visible.map(({ id }) => [id, [] as string[]]));
  for (const { source, target } of links) {
    neighbours.get(source)!.push(target);
    neighbours.get(target)!.push(source);
  }
  const groups = new Map<string, { nodes: Proposition[]; links: SpringEdge[] }>();
  const groupOf = new Map<string, string>();
  for (const { id } of visible) {
    if (groupOf.has(id)) continue;
    groups.set(id, { nodes: [], links: [] });
    groupOf.set(id, id);
    const pending = [id];
    for (const member of pending) {
      for (const neighbour of neighbours.get(member)!) {
        if (groupOf.has(neighbour)) continue;
        groupOf.set(neighbour, id);
        pending.push(neighbour);
      }
    }
  }
  for (const node of visible) groups.get(groupOf.get(node.id)!)!.nodes.push(node);
  for (const edge of links) groups.get(groupOf.get(edge.source)!)!.links.push(edge);
  const islands = Array.from(groups.values(), (group) =>
    layoutComponent(group.nodes, group.links, front, radii, clusters));
  const rowWidth = Math.max(
    ...islands.map(({ width }) => width),
    Math.sqrt(1.6 * islands.reduce((area, { width, height }) => area + width * height, 0)) + MIN_RADIUS,
  );
  const cards = new Map<string, (typeof islands)[number]["nodes"][number]>();
  let x = 0, y = 0, rowHeight = 0, width = 0;
  for (const island of islands) {
    if (x > 0 && x + island.width > rowWidth) {
      x = 0;
      y += rowHeight;
      rowHeight = 0;
    }
    for (const card of island.nodes) cards.set(card.item.id, { ...card, x: card.x + x, y: card.y + y });
    x += island.width;
    width = Math.max(width, x);
    rowHeight = Math.max(rowHeight, island.height);
  }
  return {
    nodes: visible.map(({ id }) => cards.get(id)!),
    width,
    height: y + rowHeight,
  };
}

// Intersect the center line with both circle boundaries so arrows remain visible
// for any spatial orientation, including manually dragged cards.
export function branchPath(from: Circle, to: Circle, bend = 0) {
  const x = from.x + from.radius;
  const y = from.y + from.radius;
  const tx = to.x + to.radius;
  const ty = to.y + to.radius;
  const dx = tx - x;
  const dy = ty - y;
  const distance = Math.hypot(dx, dy);
  const reach = from.radius + to.radius;
  // Dragging may briefly overlap circles. Route outside them so the arrow
  // still reaches the target boundary instead of collapsing into a point.
  if (distance === 0) {
    return `M${x + from.radius},${y} Q${x + reach},${y - reach} ${x},${y - to.radius}`;
  }
  if (bend || distance < reach) {
    const magnitude = distance < reach ? reach : Math.min(distance / 4, Math.abs(bend));
    const offset = magnitude * Math.sign(bend || 1);
    const cx = x + dx / 2 - dy / distance * offset;
    const cy = y + dy / 2 + dx / distance * offset;
    const length = Math.hypot(cx - x, cy - y);
    const start = from.radius / length, end = to.radius / length;
    return `M${x + (cx - x) * start},${y + (cy - y) * start} Q${cx},${cy} ${tx + (cx - tx) * end},${ty + (cy - ty) * end}`;
  }
  const start = from.radius / distance, end = to.radius / distance;
  return `M${x + dx * start},${y + dy * start} L${tx - dx * end},${ty - dy * end}`;
}

/** Width of the stroke that rounds a cluster outline and clears its circles. */
export const CLUSTER_OUTLINE_WIDTH = 2 * (MAX_RADIUS + 8);

/**
 * The outline of each cluster on screen: the convex hull of its centers, drawn
 * with a wide round stroke. `x` and `y` mark the top of it, for the name.
 */
export function clusterOutlines(circles: Iterable<readonly [string, Circle]>, clusters: ReadonlyMap<string, string>) {
  const groups = new Map<string, CardPosition[]>();
  for (const [id, { x, y, radius }] of circles) {
    const cluster = clusters.get(id);
    if (!cluster) continue;
    const point = { x: x + radius, y: y + radius };
    const points = groups.get(cluster);
    if (points) points.push(point);
    else groups.set(cluster, [point]);
  }
  return Array.from(groups).flatMap(([id, points]) => {
    if (points.length < 3) return [];
    points.sort((a, b) => a.x - b.x || a.y - b.y);
    const chain = (ordered: CardPosition[]) => {
      const hull: CardPosition[] = [];
      for (const point of ordered) {
        while (hull.length > 1) {
          const a = hull[hull.length - 2]!, b = hull[hull.length - 1]!;
          if ((b.x - a.x) * (point.y - a.y) - (b.y - a.y) * (point.x - a.x) > 0) break;
          hull.pop();
        }
        hull.push(point);
      }
      return hull.slice(0, -1);
    };
    const hull = [...chain(points), ...chain([...points].reverse())];
    const xs = hull.map(({ x }) => x);
    return [{
      id,
      path: `M${hull.map(({ x, y }) => `${x},${y}`).join(" L")} Z`,
      x: (Math.min(...xs) + Math.max(...xs)) / 2,
      y: Math.min(...hull.map(({ y }) => y)) - CLUSTER_OUTLINE_WIDTH / 2,
    }];
  });
}

export type PropositionLayoutCache = { key?: string; placement?: ReturnType<typeof layoutForest> };

export function buildPropositionGraphModel(
  tree: PropositionTree,
  collapseConverged: boolean,
  work = buildNodeWork(tree),
  cache?: PropositionLayoutCache,
) {
  const knownIds = new Set(tree.nodes.map((node) => node.id));
  const children = new Map<string, string[]>();
  for (const { id, parent_node_id: parentId } of tree.nodes) {
    if (!parentId || parentId === id || !knownIds.has(parentId)) continue;
    const siblings = children.get(parentId);
    if (siblings) siblings.push(id);
    else children.set(parentId, [id]);
  }

  const collapsible = new Set(tree.nodes.filter(({ id, status }) =>
    children.has(id) && ["proved", "refuted", "pruned"].includes(status),
  ).map(({ id }) => id));
  // Keep unfinished work visible through closed ancestors, including an
  // open SUBSET before its first issue is launched.
  const parents = new Map(tree.nodes.map((node) => [node.id, node.parent_node_id]));
  const expanded = new Set<string>();
  const activeFront = new Set(tree.front_node_ids);
  const linked = new Set(dependencyEdges(tree, knownIds).flatMap(({ source, target }) => [source, target]));
  for (const { id, relation_type: relation, status } of tree.nodes) {
    const openSubset = relation === "SUBSET" && (status === "pending" || status === "running");
    if (!openSubset && !work.get(id)?.status && !activeFront.has(id) && !linked.has(id)) continue;
    let ancestor = parents.get(id);
    while (ancestor && !expanded.has(ancestor)) {
      expanded.add(ancestor);
      collapsible.delete(ancestor);
      ancestor = parents.get(ancestor);
    }
  }
  const hidden = new Set<string>();
  if (collapseConverged) {
    const pending = [...collapsible].flatMap((id) => children.get(id) ?? []);
    while (pending.length) {
      const id = pending.pop()!;
      if (hidden.has(id)) continue;
      hidden.add(id);
      for (const childId of children.get(id) ?? []) pending.push(childId);
    }
  }

  const visible = tree.nodes.filter(({ id }) => !hidden.has(id));
  const edges = visible.flatMap(({ id, parent_node_id: parentId }) =>
    parentId && parentId !== id && knownIds.has(parentId) && !hidden.has(parentId)
      ? [{ source: parentId, target: id }]
      : [],
  );
  // The tree endpoint orders by the full transaction timestamp and then ID.
  const radii = nodeRadii(tree);
  const clusters = nodeClusters(tree);
  const dependencies = dependencyEdges(tree, new Set(visible.map(({ id }) => id)));
  const key = JSON.stringify([visible.map(({ id }) => [id, radii.get(id), clusters.get(id)]),
    edges, dependencies, [...activeFront].sort()]);
  const cached = cache?.key === key ? cache.placement : undefined;
  const placement = cached ?? layoutForest(visible, edges, dependencies, activeFront, radii, clusters);
  if (cache && !cached) {
    cache.key = key;
    cache.placement = placement;
  }
  // The topology can stay the same while titles and verdicts change.
  const items = new Map(visible.map((item) => [item.id, item]));
  const nodes = placement.nodes.map((card) => ({ ...card, item: items.get(card.item.id)! }));
  const byId = new Map(nodes.map((node) => [node.item.id, node]));
  const gates = new Map(tree.gates.map(({ id, gate_type }) => [id, gate_type]));

  return {
    ...placement,
    nodes,
    clusters,
    collapsible,
    gates,
    edges: edges.map(({ source, target }) => ({ from: byId.get(source)!, to: byId.get(target)! })),
  };
}

export function applyPropositionPositions(
  model: ReturnType<typeof buildPropositionGraphModel>, positions: ReadonlyMap<string, CardPosition>,
): ReturnType<typeof buildPropositionGraphModel> {
  if (!positions.size) return model;
  const nodes = model.nodes.map((node) => {
    const position = positions.get(node.item.id);
    return position ? { ...node, ...position } : node;
  });
  const byId = new Map(nodes.map((node) => [node.item.id, node]));
  return {
    ...model,
    nodes,
    edges: model.edges.map(({ from, to }) => ({ from: byId.get(from.item.id)!, to: byId.get(to.item.id)! })),
  };
}
