import type { Issue } from "@multica/core/types";

export type IssueGraphEdgeKind = "explicit" | "stage" | "parent";

export interface IssueGraphEdge {
  source: string;
  target: string;
  kind: IssueGraphEdgeKind;
}

export interface IssueGraphNode {
  issue: Issue;
  x: number;
  y: number;
  width: number;
  height: number;
  radius: number;
}

export interface IssueGraphModel {
  nodes: IssueGraphNode[];
  edges: IssueGraphEdge[];
  cyclicNodeIds: Set<string>;
  width: number;
  height: number;
}

const MIN_RADIUS = 7;
const MAX_RADIUS = 18;
const PADDING = 72;

const REFERENCE_PATTERN =
  /[0-9a-f]{8}-[0-9a-f]{4}-[1-9a-f][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}|[A-Z][A-Z0-9]*-\d+/gi;

const EDGE_PRIORITY: Record<IssueGraphEdgeKind, number> = {
  parent: 0,
  stage: 1,
  explicit: 2,
};

function compareIssues(a: Issue, b: Issue) {
  return a.identifier.localeCompare(b.identifier, undefined, {
    numeric: true,
    sensitivity: "base",
  });
}

function dependencyReferences(issue: Issue): string[] {
  const raw = issue.metadata.depends_on ?? issue.metadata["td.depends_on"];
  if (typeof raw !== "string") return [];
  return raw.match(REFERENCE_PATTERN) ?? [];
}

function buildEdges(issues: Issue[]): IssueGraphEdge[] {
  const byId = new Map(issues.map((issue) => [issue.id.toLowerCase(), issue]));
  const byIdentifier = new Map(
    issues.map((issue) => [issue.identifier.toUpperCase(), issue]),
  );
  const selected = new Map<string, IssueGraphEdge>();

  const add = (edge: IssueGraphEdge) => {
    if (edge.source === edge.target) return;
    const key = `${edge.source}:${edge.target}`;
    const existing = selected.get(key);
    if (!existing || EDGE_PRIORITY[edge.kind] > EDGE_PRIORITY[existing.kind]) {
      selected.set(key, edge);
    }
  };

  for (const issue of issues) {
    for (const reference of dependencyReferences(issue)) {
      const prerequisite =
        byIdentifier.get(reference.toUpperCase()) ??
        byId.get(reference.toLowerCase());
      if (prerequisite) {
        add({ source: prerequisite.id, target: issue.id, kind: "explicit" });
      }
    }
    if (issue.parent_issue_id && byId.has(issue.parent_issue_id.toLowerCase())) {
      add({ source: issue.parent_issue_id, target: issue.id, kind: "parent" });
    }
  }

  const stagedByParent = new Map<string, Issue[]>();
  for (const issue of issues) {
    if (!issue.parent_issue_id || issue.stage === null) continue;
    const siblings = stagedByParent.get(issue.parent_issue_id) ?? [];
    siblings.push(issue);
    stagedByParent.set(issue.parent_issue_id, siblings);
  }
  for (const siblings of stagedByParent.values()) {
    const byStage = new Map<number, Issue[]>();
    for (const issue of siblings) {
      const stage = issue.stage!;
      const members = byStage.get(stage) ?? [];
      members.push(issue);
      byStage.set(stage, members);
    }
    const stages = [...byStage.keys()].sort((a, b) => a - b);
    for (let index = 1; index < stages.length; index += 1) {
      const previous = byStage.get(stages[index - 1]!) ?? [];
      const current = byStage.get(stages[index]!) ?? [];
      for (const prerequisite of previous) {
        for (const dependent of current) {
          add({
            source: prerequisite.id,
            target: dependent.id,
            kind: "stage",
          });
        }
      }
    }
  }

  return [...selected.values()].sort((a, b) =>
    `${a.source}:${a.target}:${a.kind}`.localeCompare(
      `${b.source}:${b.target}:${b.kind}`,
    ),
  );
}

interface ComponentGraph {
  components: string[][];
  componentOf: Map<string, number>;
  cyclicNodeIds: Set<string>;
}

function stronglyConnectedComponents(
  nodeIds: string[],
  edges: IssueGraphEdge[],
): ComponentGraph {
  const outgoing = new Map<string, string[]>();
  for (const id of nodeIds) outgoing.set(id, []);
  for (const edge of edges) outgoing.get(edge.source)?.push(edge.target);

  let nextIndex = 0;
  const indices = new Map<string, number>();
  const lowLinks = new Map<string, number>();
  const stack: string[] = [];
  const onStack = new Set<string>();
  const components: string[][] = [];

  const visit = (id: string) => {
    indices.set(id, nextIndex);
    lowLinks.set(id, nextIndex);
    nextIndex += 1;
    stack.push(id);
    onStack.add(id);

    for (const target of outgoing.get(id) ?? []) {
      if (!indices.has(target)) {
        visit(target);
        lowLinks.set(id, Math.min(lowLinks.get(id)!, lowLinks.get(target)!));
      } else if (onStack.has(target)) {
        lowLinks.set(id, Math.min(lowLinks.get(id)!, indices.get(target)!));
      }
    }

    if (lowLinks.get(id) !== indices.get(id)) return;
    const component: string[] = [];
    let member: string;
    do {
      member = stack.pop()!;
      onStack.delete(member);
      component.push(member);
    } while (member !== id);
    components.push(component.sort());
  };

  for (const id of [...nodeIds].sort()) {
    if (!indices.has(id)) visit(id);
  }

  const componentOf = new Map<string, number>();
  components.forEach((component, index) => {
    for (const id of component) componentOf.set(id, index);
  });
  const cyclicNodeIds = new Set(
    components.filter((component) => component.length > 1).flat(),
  );
  return { components, componentOf, cyclicNodeIds };
}

/** Place nodes in the caller's creation order, using relationships to choose rows. */
export function layoutChronologically<T extends { id: string }>(
  ordered: readonly T[],
  edges: readonly { source: string; target: string }[],
  parentOf: (item: T) => string | null | undefined,
  columnWidth = 216,
  rowHeight = 126,
) {
  // Pack adjacent creation ranks into columns to keep large projects browsable.
  // The small offset within each column keeps the newest node strictly rightmost.
  const rows = Math.max(1, Math.ceil(Math.sqrt(ordered.length) / 2));
  const neighbors = new Map<string, string[]>();
  for (const item of ordered) neighbors.set(item.id, []);
  for (const { source, target } of edges) {
    neighbors.get(source)?.push(target);
    neighbors.get(target)?.push(source);
  }

  const rowById = new Map<string, number>();
  const occupied = new Set<number>();
  const nodes: { item: T; x: number; y: number }[] = [];
  for (const [rank, item] of ordered.entries()) {
    const column = Math.floor(rank / rows);
    if (rank % rows === 0) occupied.clear();
    const linked = neighbors.get(item.id) ?? [];
    let sum = 0;
    let count = 0;
    for (const id of linked) {
      const row = rowById.get(id);
      if (row === undefined) continue;
      sum += row;
      count += 1;
    }
    const parentId = parentOf(item);
    const parentRow = parentId ? rowById.get(parentId) : undefined;
    const preferred = parentRow ?? (count ? sum / count : (rows - 1) / 2);
    let row = 0;
    let bestDistance = Infinity;
    for (let candidate = 0; candidate < rows; candidate += 1) {
      const distance = Math.abs(candidate - preferred);
      if (!occupied.has(candidate) && distance < bestDistance) {
        row = candidate;
        bestDistance = distance;
      }
    }
    occupied.add(row);
    rowById.set(item.id, row);
    nodes.push({
      item,
      x: PADDING + column * columnWidth + (rank % rows) * 40 / rows,
      y: PADDING + row * rowHeight,
    });
  }
  return {
    nodes,
    width: PADDING * 2 + Math.max(0, Math.ceil(ordered.length / rows) - 1) * columnWidth + 40,
    height: PADDING * 2 + (rows - 1) * rowHeight,
  };
}

export function buildIssueGraphModel(
  issues: Issue[],
  layout: "force" | "chronological" = "force",
): IssueGraphModel {
  const sortedIssues = [...issues].sort(compareIssues);
  const edges = buildEdges(sortedIssues);
  const graph = stronglyConnectedComponents(
    sortedIssues.map((issue) => issue.id),
    edges,
  );
  const scale = Math.sqrt(Math.max(1, sortedIssues.length));
  const width = Math.min(1800, Math.max(900, Math.round(scale * 180)));
  const height = Math.min(1200, Math.max(560, Math.round(scale * 120)));
  const centerX = width / 2;
  const centerY = height / 2;
  const degree = new Map(sortedIssues.map((issue) => [issue.id, 0]));
  for (const edge of edges) {
    degree.set(edge.source, (degree.get(edge.source) ?? 0) + 1);
    degree.set(edge.target, (degree.get(edge.target) ?? 0) + 1);
  }

  const radiusOf = (issue: Issue) =>
    Math.min(MAX_RADIUS, MIN_RADIUS + Math.sqrt(degree.get(issue.id) ?? 0) * 3);
  if (layout === "chronological") {
    const chronologicalIssues = sortedIssues.map((issue) => ({
      issue,
      time: Date.parse(issue.created_at) || 0,
    })).sort((a, b) =>
      a.time - b.time || a.issue.number - b.issue.number || a.issue.id.localeCompare(b.issue.id),
    ).map(({ issue }) => issue);
    const placement = layoutChronologically(chronologicalIssues, edges, (issue) => issue.parent_issue_id);
    return {
      ...placement,
      nodes: placement.nodes.map(({ item: issue, x, y }) => {
        const radius = radiusOf(issue);
        return { issue, x: x - radius, y: y - radius, width: radius * 2, height: radius * 2, radius };
      }),
      edges,
      cyclicNodeIds: graph.cyclicNodeIds,
    };
  }

  const positions = sortedIssues.map((issue, index) => {
    const angle = index * Math.PI * (3 - Math.sqrt(5));
    const distance = 28 * Math.sqrt(index);
    const radius = radiusOf(issue);
    return {
      issue,
      radius,
      x: centerX + Math.cos(angle) * distance,
      y: centerY + Math.sin(angle) * distance,
      vx: 0,
      vy: 0,
    };
  });
  const byId = new Map(positions.map((position) => [position.issue.id, position]));
  const iterations = positions.length <= 150 ? 160 : positions.length <= 350 ? 80 : 28;

  for (let iteration = 0; iteration < iterations; iteration += 1) {
    const cooling = 1 - iteration / iterations;
    for (const node of positions) {
      node.vx += (centerX - node.x) * 0.0018;
      node.vy += (centerY - node.y) * 0.0018;
    }
    if (positions.length <= 350) {
      for (let left = 0; left < positions.length; left += 1) {
        for (let right = left + 1; right < positions.length; right += 1) {
          const a = positions[left]!;
          const b = positions[right]!;
          let dx = b.x - a.x;
          let dy = b.y - a.y;
          let distanceSquared = dx * dx + dy * dy;
          if (distanceSquared < 0.01) {
            dx = 0.1 + left * 0.001;
            dy = 0.1 + right * 0.001;
            distanceSquared = dx * dx + dy * dy;
          }
          const distance = Math.sqrt(distanceSquared);
          const collisionDistance = a.radius + b.radius + 30;
          const repulsion = 1750 / Math.max(80, distanceSquared);
          const collision = Math.max(0, collisionDistance - distance) * 0.08;
          const force = (repulsion + collision) * cooling;
          const fx = (dx / distance) * force;
          const fy = (dy / distance) * force;
          a.vx -= fx;
          a.vy -= fy;
          b.vx += fx;
          b.vy += fy;
        }
      }
    }
    for (const edge of edges) {
      const source = byId.get(edge.source);
      const target = byId.get(edge.target);
      if (!source || !target) continue;
      const dx = target.x - source.x;
      const dy = target.y - source.y;
      const distance = Math.max(1, Math.hypot(dx, dy));
      const force = (distance - 132) * 0.012 * cooling;
      const fx = (dx / distance) * force;
      const fy = (dy / distance) * force;
      source.vx += fx;
      source.vy += fy;
      target.vx -= fx;
      target.vy -= fy;
    }
    for (const node of positions) {
      node.vx *= 0.82;
      node.vy *= 0.82;
      const speed = Math.hypot(node.vx, node.vy);
      if (speed > 18) {
        node.vx = (node.vx / speed) * 18;
        node.vy = (node.vy / speed) * 18;
      }
      node.x = Math.min(width - PADDING, Math.max(PADDING, node.x + node.vx));
      node.y = Math.min(height - PADDING, Math.max(PADDING, node.y + node.vy));
    }
  }

  const nodes = positions.map(({ issue, radius, x, y }) => ({
    issue,
    radius,
    x: x - radius,
    y: y - radius,
    width: radius * 2,
    height: radius * 2,
  }));
  return {
    nodes,
    edges,
    cyclicNodeIds: graph.cyclicNodeIds,
    width,
    height,
  };
}
