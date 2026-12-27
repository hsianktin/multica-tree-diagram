// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { IssueGraphEdge } from "./issue-graph-model";
import {
  BARNES_HUT_THRESHOLD,
  DEFAULT_FORCES,
  bounds,
  createSimulation,
  isActive,
  reheat,
  settle,
  tick,
} from "./issue-graph-physics";
import {
  DEFAULT_GRAPH_SETTINGS,
  labelOpacity,
  normalizeGraphSettings,
} from "./issue-graph-settings";

const seeds = [
  { id: "a", x: 0, y: 0, radius: 8 },
  { id: "b", x: 5, y: 0, radius: 8 },
  { id: "c", x: 300, y: 300, radius: 8 },
];
const edges: IssueGraphEdge[] = [{ source: "a", target: "c", kind: "explicit" }];

function distance(sim: ReturnType<typeof createSimulation>, a: string, b: string) {
  const p = sim.byId.get(a)!;
  const q = sim.byId.get(b)!;
  return Math.hypot(p.x - q.x, p.y - q.y);
}

describe("issue graph physics", () => {
  it("settles: overlapping nodes separate, linked nodes approach the link distance, and the field cools", () => {
    const sim = createSimulation(seeds);
    settle(sim, edges, DEFAULT_FORCES);
    expect(isActive(sim)).toBe(false);
    expect(distance(sim, "a", "b")).toBeGreaterThan(16 + 14 - 1);
    expect(distance(sim, "a", "c")).toBeLessThan(Math.hypot(300, 300));
    expect(Math.abs(distance(sim, "a", "c") - DEFAULT_FORCES.distance)).toBeLessThan(DEFAULT_FORCES.distance);
  });

  it("is deterministic for the same seeds", () => {
    const one = createSimulation(seeds);
    const two = createSimulation(seeds);
    settle(one, edges, DEFAULT_FORCES);
    settle(two, edges, DEFAULT_FORCES);
    expect(one.nodes.map((n) => [n.x, n.y])).toEqual(two.nodes.map((n) => [n.x, n.y]));
  });

  it("holds a pinned node in place and pulls its linked neighbour after it", () => {
    const sim = createSimulation(seeds);
    settle(sim, edges, DEFAULT_FORCES);
    const before = { ...sim.byId.get("c")! };
    const pinned = sim.byId.get("a")!;
    pinned.fx = pinned.x + 600;
    pinned.fy = pinned.y;
    sim.alphaTarget = 0.3;
    reheat(sim, 0.3);
    for (let i = 0; i < 200; i += 1) tick(sim, edges, DEFAULT_FORCES);
    expect(sim.byId.get("a")!.x).toBe(pinned.fx);
    expect(sim.byId.get("c")!.x).toBeGreaterThan(before.x + 50);
  });

  it("pushes the target of a staged edge to the right of its source, up to the dependency distance", () => {
    const run = (gap: number, dependency: number, staged: boolean) => {
      const sim = createSimulation([{ id: "a", x: 0, y: 0, radius: 8 }, { id: "b", x: gap, y: 0, radius: 8 }]);
      settle(sim, staged ? [{ source: "a", target: "b", staged }] : [], { ...DEFAULT_FORCES, center: 0, repel: 0, dependency });
      return distance(sim, "a", "b");
    };
    expect(run(60, 300, true)).toBeGreaterThan(290);
    expect(run(60, 300, true)).toBeLessThanOrEqual(300);
    // It never pulls, and 0 turns it off.
    expect(run(500, 300, true)).toBeCloseTo(500);
    expect(run(60, 0, true)).toBeCloseTo(run(60, 0, false));
  });

  it("separates groups whose members start interleaved", () => {
    const mixed = Array.from({ length: 24 }, (_, index) => ({
      id: String(index), x: (index % 6) * 50, y: Math.floor(index / 6) * 50, radius: 16, group: index % 2 ? "odd" : "even",
    }));
    const purity = (cluster: number) => {
      const sim = createSimulation(mixed);
      settle(sim, [], { ...DEFAULT_FORCES, cluster });
      const same = sim.nodes.map((node) => sim.nodes.filter((other) => other !== node)
        .sort((a, b) => Math.hypot(a.x - node.x, a.y - node.y) - Math.hypot(b.x - node.x, b.y - node.y))
        .slice(0, 4).filter((other) => other.group === node.group).length / 4);
      return same.reduce((sum, value) => sum + value, 0) / same.length;
    };
    expect(purity(0.1)).toBeGreaterThan(0.85);
    expect(purity(0)).toBeLessThan(0.7);
  });

  it("keeps positions of nodes that survive a rebuild", () => {
    const sim = createSimulation(seeds);
    settle(sim, edges, DEFAULT_FORCES);
    const kept = { x: sim.byId.get("c")!.x, y: sim.byId.get("c")!.y };
    const next = createSimulation([...seeds, { id: "d", x: 0, y: 0, radius: 8 }], sim);
    expect(next.byId.get("c")).toMatchObject(kept);
    expect(next.byId.get("d")).toMatchObject({ x: 0, y: 0 });
  });

  it("reports bounds that enclose every node", () => {
    const sim = createSimulation(seeds);
    const box = bounds(sim);
    expect(box).toEqual({ minX: -8, minY: -8, maxX: 308, maxY: 308 });
  });
});

describe("issue graph settings", () => {
  it("falls back to defaults for missing or invalid stored values and clamps ranges", () => {
    expect(normalizeGraphSettings(null)).toEqual(DEFAULT_GRAPH_SETTINGS);
    const settings = normalizeGraphSettings({
      search: "kept?",
      showCompleted: false,
      arrows: "yes",
      nodeSize: 99,
      forces: { repel: -5, distance: "far" },
    });
    expect(settings.search).toBe("");
    expect(settings.showCompleted).toBe(false);
    expect(settings.arrows).toBe(true);
    expect(settings.nodeSize).toBe(2.5);
    expect(settings.forces.repel).toBe(0);
    expect(settings.forces.distance).toBe(DEFAULT_FORCES.distance);
  });

  it("fades labels in above the zoom threshold and hides them past the hover-only end", () => {
    expect(labelOpacity(1, 1.1)).toBe(0);
    expect(labelOpacity(1.35, 1.1)).toBeCloseTo(1);
    expect(labelOpacity(3, 2.05)).toBe(0);
  });

  it("keeps a workspace-sized graph (Barnes–Hut path) finite, separated and cooling", () => {
    const count = BARNES_HUT_THRESHOLD * 4;
    // Deterministic pseudo-random seeds, with a clump of coincident nodes.
    let state = 7;
    const random = () => ((state = (state * 48271) % 2147483647) / 2147483647);
    const big = Array.from({ length: count }, (_, index) => ({
      id: `n${index}`,
      x: index < 20 ? 0 : (random() - 0.5) * 800,
      y: index < 20 ? 0 : (random() - 0.5) * 800,
      radius: 8,
    }));
    const links: IssueGraphEdge[] = big
      .slice(1, 200)
      .map((node, index) => ({ source: big[index]!.id, target: node.id, kind: "parent" as const }));
    const sim = createSimulation(big);
    const started = performance.now();
    settle(sim, links, DEFAULT_FORCES);
    const elapsed = performance.now() - started;
    expect(isActive(sim)).toBe(false);
    for (const node of sim.nodes) {
      expect(Number.isFinite(node.x) && Number.isFinite(node.y)).toBe(true);
    }
    // The coincident clump has been pulled apart.
    for (let index = 1; index < 20; index += 1) {
      expect(distance(sim, "n0", `n${index}`)).toBeGreaterThan(4);
    }
    // ~300 ticks of 880 nodes; generous bound so a slow CI box still passes,
    // but an O(n^2) regression at 10x this size would not.
    expect(elapsed).toBeLessThan(15000);
  });
});
