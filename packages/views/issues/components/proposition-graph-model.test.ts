// @vitest-environment node

import { expect, it } from "vitest";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { applyPropositionPositions, branchPath, groupNodeIssues, issueHistory, buildPropositionGraphModel, clusterOutlines, dependencyEdges, frontierTargets, nodeClusters, nodeRadii, propositionSprings } from "./proposition-graph-model";

import { createSimulation, DEFAULT_FORCES, isActive, settle } from "./issue-graph-physics";

it("preserves parent-to-child direction within the same millisecond", () => {
  const parentId = "00000000-0000-4000-8000-000000000002";
  const childId = "00000000-0000-4000-8000-000000000001";
  const fixture = {
    project_id: "project",
    workspace_id: "workspace",
    status: "pending",
    updated_at: "2026-12-09T00:00:00.124000Z",
  };
  const tree = PropositionTreeSchema.parse({
    // The endpoint orders nodes by the full database timestamp, then ID.
    nodes: [
      { ...fixture, id: parentId, title: "Parent", relation_type: "ROOT", created_at: "2026-12-09T00:00:00.123100Z" },
      { ...fixture, id: childId, title: "Child", relation_type: "AND", parent_node_id: parentId, created_at: "2026-12-09T00:00:00.123900Z" },
    ],
  });

  const graph = buildPropositionGraphModel(tree, false);
  expect(graph.edges.map(({ from, to }) => [from.item.id, to.item.id])).toEqual([[parentId, childId]]);
});

const builtIn = buildIssueStatusCatalog(undefined);
const categoryOf = (status: string) => status === "accepted" ? "done" : builtIn.categoryOf(status);

it("keeps a pending follow-up visible through collapsed ancestors until it concludes", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-12-12", updated_at: "2026-12-12" };
  const graph = (status: string) => buildPropositionGraphModel(PropositionTreeSchema.parse({ nodes: [
    { ...base, id: "root", relation_type: "ROOT", title: "Pilot", status: "proved" },
    { ...base, id: "route", parent_node_id: "root", relation_type: "OR", title: "Retired route", status: "pruned" },
    { ...base, id: "child", parent_node_id: "route", relation_type: "SUBSET", title: "Follow-up", status },
  ] }), true);
  expect(graph("pending").nodes).toHaveLength(3);
  expect(graph("proved").nodes).toHaveLength(1);
});

it("groups each issue once by current category, excluding the manager log", () => {
  const row = { node_id: "a", issue_id: "one", binding: "direct", identifier: "R-1", title: "Pilot",
    last_activity_at: "2026-12-12", comment_count: 0, run_count: 1, status: "in_review" };
  const tree = PropositionTreeSchema.parse({ issue_activity: [
    row, { ...row, binding: "inherited" },
    { ...row, issue_id: "two", binding: "inherited", status: "accepted" },
    { ...row, issue_id: "three", status: "cancelled" },
    { ...row, issue_id: "four", node_id: "b", binding: "manager" },
  ] });
  const issues = groupNodeIssues(tree, categoryOf);
  expect([...issues.keys()]).toEqual(["a"]);
  expect(issues.get("a")).toMatchObject({
    open: [{ issue_id: "one" }], done: [{ issue_id: "two" }], cancelled: [{ issue_id: "three" }],
  });
});

it("records actual completions and reopenings with the title at that time", () => {
  const changes = [
    ["status_changed", "todo", "in_progress"],
    ["status_changed", "in_progress", "accepted"],
    ["status_changed", "accepted", "done"],
    ["title_changed", "Pilot", "Follow-up"],
    ["status_changed", "done", "in_review"],
    ["status_changed", "in_review", "cancelled"],
    ["status_changed", "cancelled", "todo"],
    ["status_changed", "todo", "done"],
    ["status_changed", undefined, "done"],
  ];
  const entries = changes.map(([action, from, to], index) => ({
    type: "activity" as const, actor_id: "a", actor_type: "member", id: String(index),
    created_at: "2026-12-12T00:00:00Z", action, details: { from, to },
  }));
  expect(issueHistory(entries, "Follow-up", categoryOf)).toMatchObject([
    { id: "1", kind: "completed", title: "Pilot" },
    { id: "4", kind: "reopened", title: "Follow-up" },
    { id: "5", kind: "cancelled", title: "Follow-up" },
    { id: "6", kind: "reopened", title: "Follow-up" },
    { id: "7", kind: "completed", title: "Follow-up" },
  ]);
});

const centerDistance = (a: { x: number; y: number; radius: number }, b: { x: number; y: number; radius: number }) =>
  Math.hypot(a.x + a.radius - b.x - b.radius, a.y + a.radius - b.y - b.radius);

const proposition = (id: string, parent?: string) => ({
  id, title: id, parent_node_id: parent, relation_type: parent ? "AND" : "ROOT",
  status: "pending", workspace_id: "ws", project_id: "p", created_at: "2026-12-12", updated_at: "2026-12-12",
});

it("keeps a broad fan of siblings and linked cards clear", () => {
  const graph = buildPropositionGraphModel(PropositionTreeSchema.parse({
    nodes: [
      proposition("root"), proposition("branch", "root"), proposition("other", "root"),
      ...Array.from({ length: 23 }, (_, i) => proposition(String(i), "branch")),
    ],
    issue_activity: [{ node_id: "0", issue_id: "i", binding: "direct", identifier: "R-1", title: "Pilot",
      last_activity_at: "2026-12-12", comment_count: 0, run_count: 1, status: "in_review" }],
  }), false);
  const leaves = graph.nodes.slice(3);
  expect(new Set(leaves.map((node) => node.x)).size).toBeGreaterThan(4);
  expect(graph.edges).toHaveLength(25);
  for (const [i, a] of graph.nodes.entries()) {
    for (const b of graph.nodes.slice(i + 1)) {
      expect(centerDistance(a, b)).toBeGreaterThanOrEqual(a.radius + b.radius);
    }
  }
  expect(graph.edges.some(({ from, to }) => to.x < from.x)).toBe(true);
});

it("keeps an orphan and a cycle visible without recursing through either", () => {
  const graph = buildPropositionGraphModel(PropositionTreeSchema.parse({
    nodes: [proposition("orphan", "missing"), proposition("a", "b"), proposition("b", "a")],
  }), false);
  expect(new Set(graph.nodes.map(({ x, y }) => [x, y].join(","))).size).toBe(3);
  expect(graph.edges).toHaveLength(2);
});

it("connects saved inputs and retains independent nodes and structural edges", () => {
  const sharedId = "00000000-0000-4000-8000-000000000003";
  const proof = {
    input: {
      kind: "claim", arguments: [{ title: "", review: "checked", premise_ids: [sharedId] }],
      is_assumed: false, refutation: "", delivery: "",
    },
    status: "checked", arguments: [{ is_valid: true, missing: [], conditions: [] }], revision: 1,
  };
  const tree = PropositionTreeSchema.parse({
    nodes: [
      proposition("root"), proposition("phase", "root"), proposition("theorem", "root"),
      proposition("paper", "root"), proposition(sharedId), proposition("detached"),
      proposition("independent-input"), proposition("independent-result"),
    ],
    proofs: { phase: proof, theorem: proof },
    references: [
      { source_node_id: "paper", target_node_id: "phase" },
      { source_node_id: "paper", target_node_id: "theorem" },
      { source_node_id: "independent-result", target_node_id: "independent-input" },
    ],
  });
  const graph = buildPropositionGraphModel(tree, false);
  const position = (id: string) => graph.nodes.find(({ item }) => item.id === id)!;
  expect(position("detached")).toBeDefined();
  expect(graph.edges.map(({ from, to }) => [from.item.id, to.item.id])).toContainEqual(["root", "paper"]);
  expect(graph.nodes).toEqual(buildPropositionGraphModel({
    ...tree, references: [...tree.references!].reverse(),
  }, false).nodes);
});

it("recomputes force layout on reference edits and handles cycles", () => {
  const nodes = ["a", "b", "c", "d", "isolated"].map((id) => proposition(id));
  const graph = (edges: string[][]) => buildPropositionGraphModel(PropositionTreeSchema.parse({
    nodes,
    references: edges.map(([input, result]) => ({ source_node_id: result, target_node_id: input })),
  }), false);
  const x = (model: ReturnType<typeof graph>) => model.nodes.map((card) => card.x);
  const chain = [["a", "b"], ["b", "c"], ["c", "d"]];
  const ranks = x(graph(chain));
  const cycle = graph([...chain, ["c", "a"]]);
  expect(x(cycle)).not.toEqual(ranks);
  expect(new Set(cycle.nodes.map(({ x, y }) => [x, y].join(","))).size).toBe(nodes.length);
  expect(x(graph(chain))).toEqual(ranks);
  expect(graph([]).nodes).toHaveLength(nodes.length);
});

it("packs independent rooted trees and pushes dependent nodes further apart than parent and child", () => {
  const roots = ["a", "b"];
  const nodes = roots.flatMap((root) => [
    proposition(root), ...Array.from({ length: 5 }, (_, index) => proposition(`${root}-${index}`, root)),
  ]);
  const tree = PropositionTreeSchema.parse({ nodes });
  const packed = buildPropositionGraphModel(tree, false);
  const card = (model: typeof packed, id: string) => model.nodes.find(({ item }) => item.id === id)!;
  const distance = (model: typeof packed) => Math.hypot(card(model, "a-0").x - card(model, "b-0").x, card(model, "a-0").y - card(model, "b-0").y);
  const connected = buildPropositionGraphModel({
    ...tree, references: [{ source_node_id: "b-0", target_node_id: "a-0" }],
  }, false);
  const parentGap = Math.max(...connected.edges.map(({ from, to }) => centerDistance(from, to)));
  expect(distance(connected)).toBeGreaterThan(parentGap);
  expect(connected.nodes).toHaveLength(nodes.length);
  expect(connected.edges).toHaveLength(10);
});

it("moves a card and its edge endpoint without changing the automatic layout", () => {
  const base = buildPropositionGraphModel(PropositionTreeSchema.parse({
    nodes: [proposition("parent"), proposition("child", "parent")],
  }), false);
  const moved = applyPropositionPositions(base, new Map([["child", { x: 500, y: -20 }]]));
  expect(moved.nodes[0]).toBe(base.nodes[0]);
  expect(moved.edges[0]!.to).toBe(moved.nodes[1]);
  expect(moved.nodes[1]).toMatchObject({ x: 500, y: -20 });
  expect(base.nodes[1]!.y).not.toBe(-20);
});

it("lays out wide dependency fans without overlap", () => {
  const inputs = Array.from({ length: 35 }, (_, index) => `input-${index}`);
  const tree = PropositionTreeSchema.parse({
    nodes: [...inputs, "result", "paper", "independent"].map((id) => proposition(id)),
    references: [
      ...inputs.map((id) => ({ source_node_id: "result", target_node_id: id })),
      { source_node_id: "paper", target_node_id: "result" },
    ],
  });
  const graph = buildPropositionGraphModel(tree, false);
  for (const [index, a] of graph.nodes.entries()) {
    for (const b of graph.nodes.slice(index + 1)) {
      expect(centerDistance(a, b)).toBeGreaterThanOrEqual(a.radius + b.radius);
    }
  }
  expect(graph.nodes).toEqual(buildPropositionGraphModel({
    ...tree, references: [...tree.references!].reverse(),
  }, false).nodes);
});

it("directs arrows to the boundary of the target in either direction", () => {
  expect(branchPath({ x: 200, y: 0, radius: 50 }, { x: 0, y: 0, radius: 50 })).toBe("M200,50 L100,50");
  expect(branchPath({ x: 0, y: 0, radius: 50 }, { x: 0, y: 200, radius: 50 })).toBe("M50,100 L50,200");
  const diagonal = branchPath({ x: 0, y: 0, radius: 20 }, { x: 90, y: 90, radius: 30 });
  const [fromX, fromY, toX, toY] = diagonal.match(/[\d.]+/g)!.map(Number);
  expect(Math.hypot(fromX! - 20, fromY! - 20)).toBeCloseTo(20);
  expect(Math.hypot(toX! - 120, toY! - 120)).toBeCloseTo(30);
  for (const target of [{ x: 100, y: 100 }, { x: 10, y: 0 }, { x: 0, y: 0 }]) {
    const path = branchPath({ x: 0, y: 0, radius: 20 }, { ...target, radius: 20 }, -36);
    const coordinates = path.match(/-?[\d.]+/g)!.map(Number);
    const [startX, startY] = coordinates;
    const [endX, endY] = coordinates.slice(-2);
    expect(Math.hypot(startX! - 20, startY! - 20)).toBeCloseTo(20);
    expect(Math.hypot(endX! - target.x - 20, endY! - target.y - 20)).toBeCloseTo(20);
  }
});

it("moves the actual frontier outwards and reuses the layout for title updates", () => {
  const nodes = [proposition("root"), ...Array.from({ length: 24 }, (_, i) => proposition(String(i), "root"))];
  const tree = PropositionTreeSchema.parse({ nodes, front_node_ids: ["0", "1"] });
  const cache = {};
  const graph = buildPropositionGraphModel(tree, false, undefined, cache);
  const center = { x: graph.width / 2, y: graph.height / 2 };
  const distances = graph.nodes.map(({ x, y, radius }) => Math.hypot(x + radius - center.x, y + radius - center.y));
  expect((distances[1]! + distances[2]!) / 2).toBeGreaterThan(distances.reduce((a, b) => a + b) / distances.length);
  expect(buildPropositionGraphModel(tree, false).nodes).toEqual(graph.nodes);
  const updated = buildPropositionGraphModel({ ...tree, nodes: tree.nodes.map(node => ({ ...node, title: "changed" })) }, false, undefined, cache);
  expect(updated.nodes.map(({ x, y }) => [x, y])).toEqual(graph.nodes.map(({ x, y }) => [x, y]));
  expect(updated.nodes[0]!.item.title).toBe("changed");
});

it("moves two nodes apart when only a dependency between them is added on identical seeds", () => {
  const nodes = [proposition("root"), proposition("leaf", "root"), proposition("input")];
  const tree = PropositionTreeSchema.parse({ nodes, front_node_ids: ["leaf"] });
  const linked = {
    ...tree,
    references: [{ source_node_id: "leaf", target_node_id: "input" }],
  };
  const make = () => createSimulation([
    { id: "root", x: -100, y: 0, radius: 10 },
    { id: "leaf", x: -50, y: 0, radius: 10 },
    { id: "input", x: 200, y: 0, radius: 10 },
  ]);
  const unlinked = make(), connected = make();
  const branches = [{ source: "root", target: "leaf" }];
  const edges = propositionSprings(branches, dependencyEdges(linked, new Set(nodes.map(node => node.id))));
  expect(edges).toHaveLength(2);
  settle(unlinked, branches, DEFAULT_FORCES);
  settle(connected, edges, DEFAULT_FORCES);
  const distance = (sim: typeof connected) => Math.hypot(
    sim.byId.get("input")!.x - sim.byId.get("leaf")!.x,
    sim.byId.get("input")!.y - sim.byId.get("leaf")!.y,
  );
  expect(distance(connected)).toBeGreaterThan(distance(unlinked) + 10);
  expect(isActive(unlinked)).toBe(false);
  expect(isActive(connected)).toBe(false);
  expect(linked.nodes).toEqual(tree.nodes);
});

it("sizes a node by what depends on it, its inputs, children and issues", () => {
  const ids = ["hub", "consumer-1", "consumer-2", "consumer-3", "parent", "child", "busy", "leaf"];
  const issue = (id: string, binding = "direct") => ({ node_id: "busy", issue_id: id, binding, identifier: id, title: id,
    last_activity_at: "2026-12-12", comment_count: 0, run_count: 1, status: "todo" });
  const reference = (n: number) => ({ source_node_id: `consumer-${n}`, target_node_id: "hub" });
  const tree = PropositionTreeSchema.parse({
    nodes: [proposition("top"), proposition("bare root"), ...ids.map((id) => proposition(id, id === "child" ? "parent" : "top"))],
    references: [reference(1), reference(2), reference(3)],
    issue_activity: [issue("one"), issue("one", "inherited"), issue("two")],
  });
  const radii = nodeRadii(tree);
  const size = (id: string) => radii.get(id)!;
  expect(size("hub")).toBeGreaterThan(size("consumer-1"));
  for (const id of ["consumer-1", "parent", "busy"]) expect(size(id)).toBeGreaterThan(size("leaf"));
  expect(size("child")).toBe(size("leaf"));
  expect(size("bare root")).toBeGreaterThan(size("leaf"));
  // A repeated reference is still one dependency, and a hub stays bounded.
  expect(nodeRadii({ ...tree, references: [...tree.references!, reference(1)] })).toEqual(radii);
  const fan = Array.from({ length: 400 }, (_, index) => proposition(`n${index}`, index ? "n0" : undefined));
  expect(nodeRadii(PropositionTreeSchema.parse({ nodes: fan })).get("n0")).toBe(40);
});

it("clusters each large branch, gives a nested one its own, and orders dependent branches left to right", () => {
  const branch = (id: string, parent: string, count: number) =>
    [proposition(id, parent), ...Array.from({ length: count }, (_, index) => proposition(`${id}-${index}`, id))];
  const tree = PropositionTreeSchema.parse({
    nodes: [proposition("root"), ...branch("inputs", "root", 8), ...branch("nested", "inputs-0", 6), ...branch("paper", "root", 8),
      proposition("small", "root"), proposition("small-0", "small")],
    references: [0, 1, 2, 3].map((index) => ({ source_node_id: `paper-${index}`, target_node_id: `inputs-${index + 1}` })),
  });
  const clusters = nodeClusters(tree);
  // The frontier is pushed to the edge of its own cluster, not of the whole field.
  const targets = frontierTargets(tree.nodes.map(({ id }) => id), new Set(["paper-1", "small"]), clusters);
  expect([...targets.keys()].sort()).toEqual(["paper-1", "small"]);
  expect(targets.get("paper-1")).toBeCloseTo(30 * Math.sqrt(9) * 2.3);
  expect(clusters.get("inputs-0")).toBe("inputs");
  expect(clusters.get("nested-3")).toBe("nested");
  expect(clusters.get("nested")).toBe("nested");
  for (const id of ["root", "small", "small-0"]) expect(clusters.has(id)).toBe(false);

  const graph = buildPropositionGraphModel(tree, false);
  const middle = (cluster: string) => {
    const xs = graph.nodes.filter(({ item }) => clusters.get(item.id) === cluster).map(({ x, radius }) => x + radius);
    return xs.reduce((sum, x) => sum + x, 0) / xs.length;
  };
  expect(middle("paper")).toBeGreaterThan(middle("inputs") + 100);
  expect(clusterOutlines(graph.nodes.map((node) => [node.item.id, node]), clusters).map(({ id }) => id).sort())
    .toEqual(["inputs", "nested", "paper"]);
});

it("outlines the hull of a cluster's centers", () => {
  const circle = (x: number, y: number) => ({ x: x - 20, y: y - 20, radius: 20 });
  const points = [circle(0, 0), circle(100, 0), circle(100, 100), circle(0, 100), circle(50, 50)];
  const [outline] = clusterOutlines(points.map((point, index) => [String(index), point]), new Map(points.map((_, index) => [String(index), "a"])));
  expect(outline).toMatchObject({ id: "a", path: "M0,0 L100,0 L100,100 L0,100 Z", x: 50 });
});
