// @vitest-environment node
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { describe, expect, it } from "vitest";
import {
  buildCanvasEdges,
  consensusEdgeKind,
  consensusSeeds,
  localNeighborhood,
  searchConsensus,
  truncateLabel,
} from "./consensus-canvas-model";

type Edge = ProjectConsensus["edges"][number];
type Entity = ProjectConsensus["entities"][number];

function edge(id: string, from: string, to: string, edgeType: string): Edge {
  return { id, workspace_id: "ws", project_id: "p", created_at: "", from_entity_id: from, to_entity_id: to, edge_type: edgeType };
}
function entity(id: string, title: string): Entity {
  return { id, title, workspace_id: "ws", project_id: "p", entity_type: "LEMMA", summary: "", status: "valid", source_node_id: null, cited_node_ids: [], created_at: "", updated_at: "" };
}

describe("buildCanvasEdges", () => {
  const ids = new Set(["a", "b", "c"]);

  it("draws DEPENDS_ON from prerequisite to dependent and keeps the stored direction", () => {
    const [drawn] = buildCanvasEdges(ids, [edge("e", "a", "b", "DEPENDS_ON")], []);
    expect(drawn).toMatchObject({ kind: "DEPENDS_ON", source: "b", target: "a", storedFrom: "a", storedTo: "b" });
  });

  it("keeps DERIVES and CONTRADICTS in stored direction and maps unknown types to OTHER", () => {
    const drawn = buildCanvasEdges(ids, [edge("d", "a", "b", "DERIVES"), edge("x", "b", "c", "CONTRADICTS"), edge("n", "c", "a", "SUPERSEDES")], []);
    expect(drawn.map(({ kind, source, target, label }) => [kind, source, target, label])).toEqual([
      ["DERIVES", "a", "b", "DERIVES"],
      ["CONTRADICTS", "b", "c", "CONTRADICTS"],
      ["OTHER", "c", "a", "SUPERSEDES"],
    ]);
    expect(consensusEdgeKind("")).toBe("OTHER");
  });

  it("keeps a wikilink beside a typed edge on the same pair, dedupes links and drops self references", () => {
    const drawn = buildCanvasEdges(ids, [edge("e", "a", "b", "DERIVES")], [
      { from: "a", to: "b" }, { from: "a", to: "b" }, { from: "c", to: "c" }, { from: "b", to: "a" },
    ]);
    expect(drawn.map((item) => `${item.kind}:${item.source}>${item.target}`)).toEqual(["DERIVES:a>b", "WIKILINK:a>b", "WIKILINK:b>a"]);
  });

  it("omits edges whose endpoint is filtered out", () => {
    expect(buildCanvasEdges(new Set(["a"]), [edge("e", "a", "b", "DERIVES")], [{ from: "b", to: "a" }])).toEqual([]);
  });
});

describe("localNeighborhood", () => {
  const ids = new Set(["a", "b", "c", "d", "lonely"]);
  // a -> b -> c -> a is a cycle; d hangs off c.
  const edges = buildCanvasEdges(ids, [edge("1", "a", "b", "DERIVES"), edge("2", "b", "c", "DERIVES"), edge("3", "d", "c", "DEPENDS_ON")], [{ from: "c", to: "a" }]);

  it("walks relations in both directions, terminates on cycles and grows with depth", () => {
    expect([...localNeighborhood(edges, "a", 1)].sort()).toEqual([["a", 0], ["b", 1], ["c", 1]]);
    expect(localNeighborhood(edges, "a", 2).get("d")).toBe(2);
    expect(localNeighborhood(edges, "a", 10).size).toBe(4);
  });

  it("returns only the centre for a disconnected entity", () => {
    expect([...localNeighborhood(edges, "lonely", 3).keys()]).toEqual(["lonely"]);
  });
});

describe("search and seeds", () => {
  const entities = [entity("b-id", "Compactness lemma"), entity("a-id", "Bounded operator"), entity("c-id", "Spectral gap")];

  it("ranks titles, IDs and #topic tags", () => {
    expect(searchConsensus(entities, new Map(), "compact")[0]).toBe("b-id");
    expect(searchConsensus(entities, new Map([["c-id", ["analysis"]]]), "#analysis")).toEqual(["c-id"]);
    // A leading # searches topics only, so it never matches a title word.
    expect(searchConsensus(entities, new Map([["c-id", ["analysis"]]]), "#compact")).toEqual([]);
    expect(searchConsensus(entities, new Map([["c-id", ["analysis"]]]), "#")).toEqual([]);
    expect(searchConsensus(entities, new Map(), "a-id")[0]).toBe("a-id");
    expect(searchConsensus(entities, new Map(), "   ")).toEqual([]);
  });

  it("seeds deterministically regardless of input order", () => {
    const degree = new Map([["a-id", 4]]);
    const forward = consensusSeeds(entities, degree);
    const reverse = consensusSeeds([...entities].reverse(), degree);
    expect(forward).toEqual(reverse);
    expect(forward.find((seed) => seed.id === "a-id")!.radius).toBeGreaterThan(forward.find((seed) => seed.id === "b-id")!.radius);
  });

  it("truncates labels by code point", () => {
    expect(truncateLabel("short")).toBe("short");
    expect(Array.from(truncateLabel("𝔸".repeat(40), 10))).toHaveLength(10);
  });
});
