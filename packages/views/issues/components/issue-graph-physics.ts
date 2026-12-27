import type { IssueGraphEdge } from "./issue-graph-model";

// A small live force simulation in the spirit of Obsidian's graph (and d3's
// velocity Verlet): a center force, pairwise repulsion with collision, and
// spring links. `alpha` is the simulation's heat; it decays towards
// `alphaTarget`, and the field stops moving once it is cold. Dragging pins a
// node (fx/fy) and keeps the field warm so its neighbours follow.

/** The physics only reads a link's endpoints, so other graphs can reuse it. */
export type SpringEdge = Pick<IssueGraphEdge, "source" | "target"> & {
  /**
   * Push the target to the right of the source, up to `GraphForces.dependency`,
   * and never pull. Chains of such edges line up as stages from left to right.
   */
  staged?: boolean;
};

export interface GraphForces {
  /** Pull towards the middle of the field. */
  center: number;
  /** Repulsion constant between every pair of nodes. */
  repel: number;
  /** Spring strength along relationship edges. */
  link: number;
  /** Rest length of a relationship edge, in px. */
  distance: number;
  /** How far right of its source a staged edge pushes its target, in px. 0 turns it off. */
  dependency: number;
  /** How strongly the members of a group hold together and apart from others. */
  cluster: number;
}

export const DEFAULT_FORCES: GraphForces = {
  center: 0.02,
  repel: 1800,
  link: 0.06,
  distance: 130,
  dependency: 440,
  cluster: 0.1,
};

/** Spring strength of the push along a staged edge. */
const DEPENDENCY_STRENGTH = 0.06;

export const FORCE_RANGES: Record<keyof GraphForces, { min: number; max: number; step: number }> = {
  center: { min: 0, max: 0.1, step: 0.005 },
  repel: { min: 0, max: 6000, step: 100 },
  link: { min: 0, max: 0.3, step: 0.01 },
  distance: { min: 30, max: 400, step: 10 },
  dependency: { min: 0, max: 800, step: 20 },
  cluster: { min: 0, max: 0.3, step: 0.01 },
};

export interface SimNode {
  id: string;
  x: number;
  y: number;
  vx: number;
  vy: number;
  radius: number;
  /** Optional radial attraction for nodes that belong on the frontier. */
  radialTarget?: number;
  /** Nodes of the same group form a cluster. */
  group?: string;
  /** Pinned position while dragged. */
  fx: number | null;
  fy: number | null;
}

export interface Simulation {
  nodes: SimNode[];
  byId: Map<string, SimNode>;
  alpha: number;
  alphaTarget: number;
}

export const ALPHA_MIN = 0.005;
const ALPHA_DECAY = 1 - Math.pow(ALPHA_MIN, 1 / 300);
const VELOCITY_DECAY = 0.4;
const MAX_SPEED = 40;
const COLLISION_GAP = 14;
/** Space kept between two clusters. */
const CLUSTER_GAP = 60;
/** Above this many nodes repulsion uses a Barnes–Hut quadtree, as d3-force
 * and Obsidian do, instead of every pair. */
export const BARNES_HUT_THRESHOLD = 220;
const THETA2 = 0.81; // theta = 0.9, d3-force's default

function repulsion(repel: number, d2: number) {
  return repel / Math.max(64, d2);
}

/** Exact pairwise repulsion plus collision, for small graphs. */
function repelPairs(nodes: SimNode[], repel: number, alpha: number) {
  for (let left = 0; left < nodes.length; left += 1) {
    const a = nodes[left]!;
    for (let right = left + 1; right < nodes.length; right += 1) {
      const b = nodes[right]!;
      let dx = b.x - a.x;
      let dy = b.y - a.y;
      let d2 = dx * dx + dy * dy;
      if (d2 < 0.01) {
        // Coincident nodes: separate them deterministically.
        dx = (left - right) * 0.01 || 0.01;
        dy = 0.01;
        d2 = dx * dx + dy * dy;
      }
      const d = Math.sqrt(d2);
      const overlap = a.radius + b.radius + COLLISION_GAP - d;
      const force = repulsion(repel, d2) * alpha + (overlap > 0 ? overlap * 0.25 : 0);
      const fx = (dx / d) * force;
      const fy = (dy / d) * force;
      a.vx -= fx;
      a.vy -= fy;
      b.vx += fx;
      b.vy += fy;
    }
  }
}

interface Quad {
  x0: number;
  y0: number;
  size: number;
  count: number;
  cx: number;
  cy: number;
  /** A single body, while the quad is a leaf. */
  body: SimNode | null;
  children: (Quad | null)[] | null;
}

function quad(x0: number, y0: number, size: number): Quad {
  return { x0, y0, size, count: 0, cx: 0, cy: 0, body: null, children: null };
}

function insert(root: Quad, node: SimNode) {
  let current = root;
  for (let depth = 0; ; depth += 1) {
    current.cx = (current.cx * current.count + node.x) / (current.count + 1);
    current.cy = (current.cy * current.count + node.y) / (current.count + 1);
    current.count += 1;
    if (current.count === 1) {
      current.body = node;
      return;
    }
    // Coincident bodies (or a very deep tree) share the leaf.
    if (depth > 24) return;
    const half = current.size / 2;
    if (!current.children) {
      current.children = [null, null, null, null];
      const resident = current.body;
      current.body = null;
      if (resident) {
        const index = (resident.x >= current.x0 + half ? 1 : 0) + (resident.y >= current.y0 + half ? 2 : 0);
        const child = quad(
          current.x0 + (index & 1 ? half : 0),
          current.y0 + (index & 2 ? half : 0),
          half,
        );
        child.count = 1;
        child.cx = resident.x;
        child.cy = resident.y;
        child.body = resident;
        current.children[index] = child;
      }
    }
    const index = (node.x >= current.x0 + half ? 1 : 0) + (node.y >= current.y0 + half ? 2 : 0);
    let child = current.children[index];
    if (!child) {
      child = quad(current.x0 + (index & 1 ? half : 0), current.y0 + (index & 2 ? half : 0), half);
      current.children[index] = child;
    }
    current = child;
  }
}

/** Barnes–Hut repulsion: far quads act as one body at their centre of mass. */
function repelQuadtree(nodes: SimNode[], repel: number, alpha: number) {
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const node of nodes) {
    minX = Math.min(minX, node.x);
    minY = Math.min(minY, node.y);
    maxX = Math.max(maxX, node.x);
    maxY = Math.max(maxY, node.y);
  }
  const root = quad(minX, minY, Math.max(1, maxX - minX, maxY - minY) * 1.0001);
  for (const node of nodes) insert(root, node);

  const stack: Quad[] = [];
  for (const node of nodes) {
    let fx = 0;
    let fy = 0;
    stack.push(root);
    while (stack.length > 0) {
      const cell = stack.pop()!;
      if (cell.count === 0 || cell.body === node && cell.count === 1) continue;
      const dx = cell.cx - node.x;
      const dy = cell.cy - node.y;
      const d2 = dx * dx + dy * dy;
      if (!cell.children || (cell.size * cell.size) / Math.max(d2, 1e-9) < THETA2) {
        // A leaf holding this node together with coincident bodies: skip the
        // degenerate direction; collision separates them.
        if (d2 < 0.01) continue;
        const d = Math.sqrt(d2);
        const count = cell.body === node ? cell.count - 1 : cell.count;
        const force = repulsion(repel, d2) * alpha * count;
        fx -= (dx / d) * force;
        fy -= (dy / d) * force;
        continue;
      }
      for (const child of cell.children) if (child) stack.push(child);
    }
    node.vx += fx;
    node.vy += fy;
  }
}

/** Collision between near neighbours only, through a uniform grid. */
function collideGrid(nodes: SimNode[]) {
  let maxRadius = 0;
  for (const node of nodes) maxRadius = Math.max(maxRadius, node.radius);
  const cell = maxRadius * 2 + COLLISION_GAP;
  const grid = new Map<string, number[]>();
  nodes.forEach((node, index) => {
    const key = `${Math.floor(node.x / cell)},${Math.floor(node.y / cell)}`;
    const members = grid.get(key);
    if (members) members.push(index);
    else grid.set(key, [index]);
  });
  nodes.forEach((a, left) => {
    const gx = Math.floor(a.x / cell);
    const gy = Math.floor(a.y / cell);
    for (let ox = -1; ox <= 1; ox += 1) {
      for (let oy = -1; oy <= 1; oy += 1) {
        for (const right of grid.get(`${gx + ox},${gy + oy}`) ?? []) {
          if (right <= left) continue;
          const b = nodes[right]!;
          let dx = b.x - a.x;
          let dy = b.y - a.y;
          let d2 = dx * dx + dy * dy;
          if (d2 < 0.01) {
            dx = (left - right) * 0.01 || 0.01;
            dy = 0.01;
            d2 = dx * dx + dy * dy;
          }
          const d = Math.sqrt(d2);
          const overlap = a.radius + b.radius + COLLISION_GAP - d;
          if (overlap <= 0) continue;
          const fx = (dx / d) * overlap * 0.25;
          const fy = (dy / d) * overlap * 0.25;
          a.vx -= fx;
          a.vy -= fy;
          b.vx += fx;
          b.vy += fy;
        }
      }
    }
  });
}

function applyRepulsion(nodes: SimNode[], repel: number, alpha: number) {
  if (nodes.length <= BARNES_HUT_THRESHOLD) {
    repelPairs(nodes, repel, alpha);
    return;
  }
  repelQuadtree(nodes, repel, alpha);
  collideGrid(nodes);
}

export function createSimulation(
  seeds: { id: string; x: number; y: number; radius: number; radialTarget?: number; group?: string }[],
  previous?: Simulation,
): Simulation {
  const nodes = seeds.map((seed) => {
    const old = previous?.byId.get(seed.id);
    return {
      id: seed.id,
      x: old?.x ?? seed.x,
      y: old?.y ?? seed.y,
      vx: old?.vx ?? 0,
      vy: old?.vy ?? 0,
      radius: seed.radius,
      radialTarget: seed.radialTarget,
      group: seed.group,
      fx: null,
      fy: null,
    };
  });
  return { nodes, byId: new Map(nodes.map((node) => [node.id, node])), alpha: 1, alphaTarget: 0 };
}

interface Cluster {
  members: SimNode[];
  x: number;
  y: number;
  radius: number;
}

function clusterOf(members: SimNode[]): Cluster {
  let x = 0, y = 0, spread = 0, radius = 0;
  for (const node of members) {
    x += node.x / members.length;
    y += node.y / members.length;
    radius = Math.max(radius, node.radius);
  }
  for (const node of members) spread += ((node.x - x) ** 2 + (node.y - y) ** 2) / members.length;
  // A filled disc has a radius of sqrt(2) times its root mean square distance.
  return { members, x, y, radius: Math.sqrt(2 * spread) + radius };
}

/** Hold each group together and keep other groups and loose nodes out of it. */
function applyClusters(nodes: SimNode[], strength: number, alpha: number) {
  const groups = new Map<string, SimNode[]>();
  const loose: Cluster[] = [];
  for (const node of nodes) {
    if (node.group === undefined) loose.push({ members: [node], x: node.x, y: node.y, radius: node.radius });
    else {
      const members = groups.get(node.group);
      if (members) members.push(node);
      else groups.set(node.group, [node]);
    }
  }
  const clusters = Array.from(groups.values(), clusterOf);
  for (const { members, x, y } of clusters) {
    for (const node of members) {
      node.vx += (x - node.x) * strength * alpha;
      node.vy += (y - node.y) * strength * alpha;
    }
  }
  const push = (cluster: Cluster, dx: number, dy: number) => {
    for (const node of cluster.members) {
      node.vx += dx;
      node.vy += dy;
    }
  };
  for (const [index, a] of clusters.entries()) {
    for (const b of [...clusters.slice(index + 1), ...loose]) {
      const dx = b.x - a.x || 0.01;
      const dy = b.y - a.y;
      const d = Math.hypot(dx, dy);
      const overlap = a.radius + b.radius + CLUSTER_GAP - d;
      if (overlap <= 0) continue;
      const force = overlap / d * strength * 2 * alpha / (a.members.length + b.members.length);
      push(a, -dx * force * b.members.length, -dy * force * b.members.length);
      push(b, dx * force * a.members.length, dy * force * a.members.length);
    }
  }
  return new Map(Array.from(groups.keys(), (key, index) => [key, clusters[index]!]));
}

/** Whether the simulation still has work to do. */
export function isActive(sim: Simulation) {
  return sim.alpha >= ALPHA_MIN || sim.alphaTarget > 0;
}

/** Advance one tick. Returns the mean speed, for tests and diagnostics. */
export function tick(sim: Simulation, edges: readonly SpringEdge[], forces: GraphForces): number {
  sim.alpha += (sim.alphaTarget - sim.alpha) * ALPHA_DECAY;
  const alpha = sim.alpha;
  const { nodes, byId } = sim;
  if (nodes.length === 0) return 0;

  const clusters = applyClusters(nodes, forces.cluster, alpha);

  // Each node is pulled towards the origin. A center-of-mass correction
  // would push everything away from a node dragged far out, so there is
  // none; this pull alone keeps the field from drifting.
  for (const node of nodes) {
    node.vx -= node.x * forces.center * alpha;
    node.vy -= node.y * forces.center * alpha;
    if (node.radialTarget !== undefined) {
      // The frontier sits at the edge of its own cluster, or of the field.
      const center = clusters.get(node.group ?? "");
      const dx = node.x - (center?.x ?? 0);
      const dy = node.y - (center?.y ?? 0);
      const distance = Math.max(1, Math.hypot(dx, dy));
      const strength = (node.radialTarget - distance) / distance * 0.045 * alpha;
      node.vx += dx * strength;
      node.vy += dy * strength;
    }
  }

  applyRepulsion(nodes, forces.repel, alpha);

  // A node with many dependencies must not be thrown out by their sum.
  const degree = new Map<SimNode, number>();
  for (const edge of edges) {
    if (!edge.staged) continue;
    for (const node of [byId.get(edge.source), byId.get(edge.target)]) {
      if (node) degree.set(node, (degree.get(node) ?? 0) + 1);
    }
  }
  for (const edge of edges) {
    const source = byId.get(edge.source);
    const target = byId.get(edge.target);
    if (!source || !target) continue;
    if (edge.staged) {
      const missing = forces.dependency - (target.x + target.vx - source.x - source.vx);
      if (missing <= 0) continue;
      const push = missing * DEPENDENCY_STRENGTH * alpha * 0.5;
      source.vx -= push / Math.sqrt(degree.get(source) ?? 1);
      target.vx += push / Math.sqrt(degree.get(target) ?? 1);
      continue;
    }
    const dx = target.x + target.vx - source.x - source.vx;
    const dy = target.y + target.vy - source.y - source.vy;
    const d = Math.max(1, Math.hypot(dx, dy));
    const force = ((d - forces.distance) / d) * forces.link * alpha;
    source.vx += dx * force * 0.5;
    source.vy += dy * force * 0.5;
    target.vx -= dx * force * 0.5;
    target.vy -= dy * force * 0.5;
  }

  let speed = 0;
  for (const node of nodes) {
    if (node.fx !== null && node.fy !== null) {
      node.x = node.fx;
      node.y = node.fy;
      node.vx = 0;
      node.vy = 0;
      continue;
    }
    node.vx *= 1 - VELOCITY_DECAY;
    node.vy *= 1 - VELOCITY_DECAY;
    const v = Math.hypot(node.vx, node.vy);
    if (v > MAX_SPEED) {
      node.vx = (node.vx / v) * MAX_SPEED;
      node.vy = (node.vy / v) * MAX_SPEED;
    }
    node.x += node.vx;
    node.y += node.vy;
    speed += Math.hypot(node.vx, node.vy);
  }
  return speed / nodes.length;
}

/** Run until cold (or `maxTicks`), for reduced motion and tests. */
export function settle(sim: Simulation, edges: readonly SpringEdge[], forces: GraphForces, maxTicks = 600) {
  for (let i = 0; i < maxTicks && isActive(sim); i += 1) tick(sim, edges, forces);
}

export function reheat(sim: Simulation, alpha = 0.6) {
  sim.alpha = Math.max(sim.alpha, alpha);
}

export function bounds(sim: Simulation) {
  if (sim.nodes.length === 0) return { minX: -100, minY: -100, maxX: 100, maxY: 100 };
  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  for (const node of sim.nodes) {
    minX = Math.min(minX, node.x - node.radius);
    minY = Math.min(minY, node.y - node.radius);
    maxX = Math.max(maxX, node.x + node.radius);
    maxY = Math.max(maxY, node.y + node.radius);
  }
  return { minX, minY, maxX, maxY };
}
