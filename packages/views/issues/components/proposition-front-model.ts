import type { PropositionFrontEntry, PropositionTree } from "@multica/core/api/schemas";
import { buildNodeWork } from "./proposition-graph-model";

/**
 * Canvas filters of the proposition tree (PRD REQ-203). They are mutually
 * exclusive: `all` mutes nothing, the other three keep a highlighted set at
 * full opacity and mute every other card and edge.
 */
export const FRONT_FILTERS = ["all", "front", "critical", "stale"] as const;
export type FrontFilter = (typeof FRONT_FILTERS)[number];

/** Opacity of cards and edges outside the active filter (REQ-203: 0.22–0.28). */
export const MUTED_OPACITY = 0.25;

/** Gap between a card's right edge and the Front envelope passing it. */
export const ENVELOPE_GAP = 16;

export type FrontTone = "front" | "critical" | "stale";

export interface FrontAnchor {
  id: string;
  x: number;
  y: number;
  /** Radius of the node the anchor belongs to. */
  radius: number;
}

export interface FrontOverlay {
  /** Visible cards that stand for an Active Front node. */
  frontIds: ReadonlySet<string>;
  /** Front entries by node id, for each live card's activity and run. */
  entries: ReadonlyMap<string, PropositionFrontEntry>;
  /** Envelope anchors, one per visible Front card, sorted top to bottom. */
  anchors: readonly FrontAnchor[];
  /** The dashed envelope through every anchor, or "" without anchors. */
  envelope: string;
  /** Visible cards on the AND critical path (the slow branches). */
  criticalIds: ReadonlySet<string>;
  /** Visible cards whose status is stale. */
  staleIds: ReadonlySet<string>;
  /**
   * Cards kept at full opacity by the filter; null for `all`, which mutes
   * nothing. The set holds the filter's nodes and every ancestor up to the
   * root, so each highlighted node stays reachable on screen.
   */
  highlighted: ReadonlySet<string> | null;
  /** The filter's own nodes, drawn in its tone. */
  toned: ReadonlyMap<string, FrontTone>;
}

interface PlacedNode {
  item: { id: string };
  x: number;
  y: number;
  radius: number;
}

/**
 * Builds the Front layer for the visible graph. The Front and critical ids
 * are the server's (GET /tree, then tree.front.updated); this only maps them
 * onto what is on screen. A Front node hidden inside a collapsed converged
 * branch is represented by its nearest visible ancestor, so collapsing never
 * hides the advancing edge.
 */
export function buildFrontOverlay(
  tree: PropositionTree,
  placed: readonly PlacedNode[],
  filter: FrontFilter,
): FrontOverlay {
  const parentOf = new Map<string, string | null>();
  for (const node of tree.nodes) parentOf.set(node.id, node.parent_node_id);
  const position = new Map(placed.map((node) => [node.item.id, node]));

  const visibleSelfOrAncestor = (id: string) => {
    const seen = new Set<string>();
    let current: string | null | undefined = id;
    while (current && !seen.has(current)) {
      if (position.has(current)) return current;
      seen.add(current);
      current = parentOf.get(current);
    }
    return null;
  };
  const withAncestors = (ids: Iterable<string>) => {
    const out = new Set<string>();
    for (const id of ids) {
      let current: string | null | undefined = id;
      while (current && !out.has(current)) {
        if (position.has(current)) out.add(current);
        current = parentOf.get(current);
      }
    }
    return out;
  };
  const visible = (ids: Iterable<string>) => {
    const out = new Set<string>();
    for (const id of ids) {
      const shown = visibleSelfOrAncestor(id);
      if (shown) out.add(shown);
    }
    return out;
  };

  const frontIds = visible(tree.front_node_ids);
  const criticalIds = visible(tree.critical_node_ids);
  const staleIds = new Set(tree.nodes.filter((node) => node.status === "stale" && position.has(node.id)).map((node) => node.id));
  const entries = new Map(tree.front.map((entry) => [entry.node_id, entry]));
  for (const id of tree.front_node_ids) {
    const shown = visibleSelfOrAncestor(id);
    const entry = entries.get(id);
    if (shown && shown !== id && entry && !entries.has(shown)) entries.set(shown, entry);
  }

  const anchors = [...frontIds]
    .map((id) => position.get(id)!)
    .map(({ item, x, y, radius }) => ({ id: item.id, radius, x: x + 2 * radius + ENVELOPE_GAP, y: y + radius }))
    .sort((a, b) => a.y - b.y || a.x - b.x || a.id.localeCompare(b.id));

  const selection: { ids: ReadonlySet<string>; tone: FrontTone } | null =
    filter === "front" ? { ids: frontIds, tone: "front" }
      : filter === "critical" ? { ids: criticalIds, tone: "critical" }
        : filter === "stale" ? { ids: staleIds, tone: "stale" }
          : null;
  const highlighted = selection ? withAncestors(selection.ids) : null;
  const toned = new Map<string, FrontTone>();
  if (selection) for (const id of selection.ids) toned.set(id, selection.tone);

  return { frontIds, entries, anchors, envelope: envelopePath(anchors), criticalIds, staleIds, highlighted, toned };
}

/**
 * A soft curve through the anchors in order: each step leaves and enters
 * vertically, so the envelope bends around the cards' right edges instead of
 * cutting diagonally through them.
 */
export function envelopePath(anchors: readonly { x: number; y: number }[]) {
  if (anchors.length < 2) return "";
  let d = `M${anchors[0]!.x},${anchors[0]!.y}`;
  for (let index = 1; index < anchors.length; index += 1) {
    const from = anchors[index - 1]!;
    const to = anchors[index]!;
    const middle = (from.y + to.y) / 2;
    d += ` C${from.x},${middle} ${to.x},${middle} ${to.x},${to.y}`;
  }
  return d;
}

/** Fraction of a card's own steps done, for its progress bar. */
export function nodeProgress(node: { status: string; progress_done: number; progress_total: number }) {
  if (node.status === "proved" || node.status === "refuted") return 1;
  if (!(node.progress_total > 0)) return 0;
  return Math.min(1, Math.max(0, node.progress_done / node.progress_total));
}

/** Whole minutes since an ISO time, or null when it is missing or invalid. */
export function minutesSince(iso: string | null | undefined, now: number) {
  if (!iso) return null;
  const at = Date.parse(iso);
  if (Number.isNaN(at)) return null;
  return Math.max(0, Math.floor((now - at) / 60_000));
}

/** Segments of the HUD convergence bar, in display order (PRD REQ-202). */
export const HUD_SEGMENTS = ["proved", "front", "waiting", "closed"] as const;
export type HudSegment = (typeof HUD_SEGMENTS)[number];

export interface FrontMarker {
  id: string;
  /** Outline position in the tree, e.g. "2.1" (see outlineLabels). */
  label: string;
  title: string;
  done: number;
  total: number;
  lastActiveAt: string | null;
}

export interface FrontHud {
  /** When completed steps mask outstanding work, show settled nodes instead. */
  completion?: { complete: number; planned: number };
  /** Tree steps done and planned, summed by the server. */
  done: number;
  steps: number;
  live: number;
  proved: number;
  pruned: number;
  /** Node counts per segment; they sum to `total`. */
  segments: Record<HudSegment, number>;
  total: number;
  /** One marker per Front node, in the server's tree order. */
  markers: readonly FrontMarker[];
}

/**
 * Short outline labels in tree order (children by creation time, then id):
 * a single root is "R" and its descendants are numbered from it, so a root's
 * second child's first child is "2.1". With several roots each is numbered
 * too ("R1", "1.2.1").
 */
export function outlineLabels(tree: Pick<PropositionTree, "nodes">) {
  const ids = new Set(tree.nodes.map((node) => node.id));
  const children = new Map<string | null, PropositionTree["nodes"]>();
  for (const node of tree.nodes) {
    const parent = node.parent_node_id && ids.has(node.parent_node_id) ? node.parent_node_id : null;
    const list = children.get(parent) ?? [];
    list.push(node);
    children.set(parent, list);
  }
  const order = (a: PropositionTree["nodes"][number], b: PropositionTree["nodes"][number]) =>
    a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id);
  const labels = new Map<string, string>();
  const walk = (parent: string, prefix: string) => {
    for (const [index, child] of (children.get(parent) ?? []).sort(order).entries()) {
      if (labels.has(child.id)) continue;
      const label = prefix ? `${prefix}.${index + 1}` : String(index + 1);
      labels.set(child.id, label);
      walk(child.id, label);
    }
  };
  const roots = (children.get(null) ?? []).sort(order);
  for (const [index, root] of roots.entries()) {
    labels.set(root.id, roots.length === 1 ? "R" : `R${index + 1}`);
    walk(root.id, roots.length === 1 ? "" : String(index + 1));
  }
  return labels;
}

/**
 * The bottom HUD's numbers. Counts and steps are the server's Front stats
 * (GET /tree, then tree.front.updated), so the bar moves with the same
 * snapshot as the canvas envelope. The Front segment is the Front itself;
 * whatever is neither proved, closed (pruned or refuted) nor on the Front is
 * waiting.
 */
export function buildFrontHud(tree: PropositionTree, work = buildNodeWork(tree)): FrontHud {
  const { stats } = tree;
  const total = Math.max(0, stats.total);
  let proved = Math.min(total, Math.max(0, stats.proved));
  let closed = Math.min(total - proved, Math.max(0, stats.pruned) + Math.max(0, stats.refuted));
  // Historical steps can be 100% even for a node waiting for review.
  // Count each such node once, regardless of the number of issues or runs.
  let showCompletion = false;
  for (const node of tree.nodes) {
    if (!work.get(node.id)?.status) continue;
    if (node.status === "proved") proved = Math.max(0, proved - 1);
    if (node.status === "refuted") closed = Math.max(0, closed - 1);
    if (node.status === "proved" || node.status === "refuted" || node.progress_done >= node.progress_total) {
      showCompletion = true;
    }
  }
  const nodes = new Map(tree.nodes.map((node) => [node.id, node]));
  const entries = new Map(tree.front.map((entry) => [entry.node_id, entry]));
  const labels = outlineLabels(tree);
  const markers: FrontMarker[] = [];
  for (const id of new Set(tree.front_node_ids)) {
    const node = nodes.get(id);
    if (!node) continue;
    markers.push({
      id,
      label: labels.get(id) ?? "",
      title: node.title,
      done: node.progress_done,
      total: node.progress_total,
      lastActiveAt: entries.get(id)?.last_active_at ?? node.last_active_at,
    });
  }
  const front = Math.min(total - proved - closed, markers.length);
  return {
    completion: showCompletion ? {
      complete: Math.max(0, proved + closed - stats.pruned),
      planned: Math.max(0, total - stats.pruned),
    } : undefined,
    done: stats.total_done,
    steps: stats.total_steps,
    live: markers.length,
    proved: stats.proved,
    pruned: stats.pruned,
    segments: { proved, front, waiting: total - proved - closed - front, closed },
    total,
    markers,
  };
}

/** The Front node after `current` in marker order, wrapping; the first without one. */
export function nextFrontId(markers: readonly { id: string }[], current: string | null) {
  if (markers.length === 0) return null;
  const index = current ? markers.findIndex((marker) => marker.id === current) : -1;
  return markers[(index + 1) % markers.length]!.id;
}
