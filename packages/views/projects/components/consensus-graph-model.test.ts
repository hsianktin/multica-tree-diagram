// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ConsensusEntity, ProjectConsensus } from "@multica/core/api/schemas";
import { consensusDisplayEndpoints, fuzzyScore, layoutConsensus, partitionProjectTargets, projectSearchTargets, rankProjectTargets } from "./consensus-graph-model";

const entity = (id: string, entityType = "LEMMA"): ConsensusEntity => ({
  id, workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01",
  entity_type: entityType, title: id === "e1" ? "Focused beam theorem" : "Edge case",
  summary: "Stability under weak coupling", status: "valid", source_node_id: "n1", cited_node_ids: ["n2"],
});
const graph: ProjectConsensus = {
  entities: [entity("e1"), entity("e2", "ASSUMPTION"), entity("e3", "DEAD_END"), entity("e4", "ARTIFACT")],
  edges: [
    // DEPENDS_ON is persisted dependent → prerequisite.
    { id: "edge", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", from_entity_id: "e1", to_entity_id: "e2", edge_type: "DEPENDS_ON" },
    { id: "edge2", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", from_entity_id: "e1", to_entity_id: "e3", edge_type: "DERIVES" },
  ],
};

describe("consensus graph", () => {
  it("places assumptions upstream while retaining stored and displayed directions", () => {
    const layout = layoutConsensus(graph);
    expect(layout.layers.map((layer) => layer.map((item) => item.id))).toEqual([["e2", "e4"], ["e1"], ["e3"]]);
    expect(layout.edges).toHaveLength(2);
    const dependency = layout.edges[0]!;
    expect(consensusDisplayEndpoints(dependency.edge)).toEqual({ from: "e2", to: "e1" });
    expect(dependency.storedFrom).toBe("e1");
    expect(dependency.storedTo).toBe("e2");
    expect(dependency.from.x).toBeLessThan(dependency.to.x);
    const derivation = layout.edges[1]!;
    expect(consensusDisplayEndpoints(derivation.edge)).toEqual({ from: "e1", to: "e3" });
    expect(derivation.from.x).toBeLessThan(derivation.to.x);
    const filtered = layoutConsensus(graph, new Set(["e1", "e4"]));
    expect(filtered.layers).toHaveLength(1);
    expect(filtered.edges).toHaveLength(0);
  });

  it("does not loop forever on a cycle", () => {
    const cyclic: ProjectConsensus = { ...graph, edges: [...graph.edges, { ...graph.edges[0]!, id: "back", from_entity_id: "e3", to_entity_id: "e1", edge_type: "CONTRADICTS" }] };
    expect(() => layoutConsensus(cyclic)).not.toThrow();
    expect(layoutConsensus(cyclic).layers.flat()).toHaveLength(4);
  });

  it("keeps late exact and fuzzy matches positive across accepted field lengths", () => {
    const lateSummary = "Background evidence. ".repeat(40) + "spectral resonance";
    const maxSummary = "x".repeat(32 * 1024 - "spectral resonance".length) + "spectral resonance";
    expect(fuzzyScore(lateSummary, "spectral resonance")).toBeGreaterThan(0);
    expect(fuzzyScore(maxSummary, "spectral resonance")).toBeGreaterThan(0);
    expect(fuzzyScore(maxSummary, "sptral resonance")).toBeGreaterThan(0);
    expect(fuzzyScore(maxSummary, "not-present-anywhere")).toBe(0);
    expect(fuzzyScore("spectral resonance", "spectral resonance")).toBeGreaterThan(fuzzyScore(`prefix ${lateSummary}`, "spectral resonance"));
    expect(fuzzyScore(lateSummary, "spectral resonance")).toBeGreaterThan(fuzzyScore(`prefix ${lateSummary}`, "spectral resonance"));
  });

  it("finds a late keyword and rejects a no-match control", () => {
    const targets = projectSearchTargets("p", "/ws/projects/p", { nodes: [] }, {
      entities: [
        { ...entity("late"), title: "Late evidence", summary: "Background evidence. ".repeat(40) + "spectral resonance" },
        { ...entity("control"), title: "Unrelated", summary: "Background evidence. ".repeat(40) },
      ],
      edges: [],
    });
    expect(rankProjectTargets(targets, "spectral resonance").map((target) => target.id)).toEqual(["late"]);
    expect(rankProjectTargets(targets, "unmatched-control")).toEqual([]);
  });

  it("ranks a populated workspace fixture in milliseconds", () => {
    const tree = { nodes: Array.from({ length: 1000 }, (_, index) => ({ id: `node-${index}`, title: `Proposition ${index}`, relation_type: "AND", status: "pending", summary: "coupled stability problem", wait_tag: "proof" })) } as Parameters<typeof projectSearchTargets>[2];
    const entities = Array.from({ length: 1000 }, (_, index) => ({ ...entity(`entity-${index}`), id: `entity-${index}`, title: `Consensus ${index}` }));
    const targets = projectSearchTargets("p", "/ws/projects/p", tree, { entities, edges: [] });
    const queries = ["stability", "cpl-stb", "node-999", "entity-500", "consensus", "missing"] as const;
    for (let index = 0; index < 10; index++) rankProjectTargets(targets, queries[index % queries.length]!);
    const samples: number[] = [];
    for (let index = 0; index < 100; index++) {
      const start = performance.now();
      rankProjectTargets(targets, queries[index % queries.length]!);
      samples.push(performance.now() - start);
    }
    samples.sort((a, b) => a - b);
    const mean = samples.reduce((sum, value) => sum + value, 0) / samples.length;
    const p95 = samples[94]!;
    console.log(`Search benchmark: ${targets.length} cached targets, 100 queries, mean ${mean.toFixed(3)} ms, p95 ${p95.toFixed(3)} ms`);
    expect(mean).toBeLessThan(50);
    expect(p95).toBeLessThan(100);
  });

  it("finds nodes and consensus by title, keyword, and exact ID across projects", () => {
    const tree = { nodes: [{ id: "node-target", title: "Root decomposition", relation_type: "ROOT", status: "proved", summary: "", wait_tag: "waiting-for-proof" }] } as Parameters<typeof projectSearchTargets>[2];
    const targets = [
      ...projectSearchTargets("p1", "/ws/projects/p1", tree, graph),
      ...projectSearchTargets("p2", "/ws/projects/p2", { nodes: [] }, { entities: [{ ...entity("other"), project_id: "p2" }], edges: [] }),
    ];
    expect(rankProjectTargets(targets, "decomposition")[0]!.href).toContain("p1?view=tree&node=node-target");
    expect(rankProjectTargets(targets, "Stability under").map((target) => target.id)).toContain("e1");
    expect(rankProjectTargets(targets, "e1")[0]!.id).toBe("e1");
    expect(rankProjectTargets(targets, "other")[0]!.href).toContain("p2?view=consensus");
    expect(rankProjectTargets(targets, "")).toEqual([]);
  });

  it("moves Consensus after the other targets and keeps each part in ranked order", () => {
    const target = (kind: "node" | "consensus", id: string) => ({ kind, id, projectId: "p", title: id, keywords: [], href: id });
    const ranked = [target("consensus", "c1"), target("node", "n1"), target("consensus", "c2"), target("node", "n2")];
    const { nodes, consensus } = partitionProjectTargets(ranked);
    expect([...nodes, ...consensus].map((entry) => entry.id)).toEqual(["n1", "n2", "c1", "c2"]);
    expect(partitionProjectTargets([])).toEqual({ nodes: [], consensus: [] });
  });
});
