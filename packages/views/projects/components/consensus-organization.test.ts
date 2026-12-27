// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { EMPTY_CONSENSUS_FILTER, type ConsensusFilter } from "@multica/core/projects";
import {
  branchSubtree,
  consensusTopics,
  filterConsensusIds,
  missingConsensusReferences,
  activeParentTopics,
  parseConsensusQuery,
  sameConsensusFilter,
  treeOutline,
} from "./consensus-organization";

type Entity = ProjectConsensus["entities"][number];
const entity = (id: string, patch: Partial<Entity>): Entity => ({
  id, workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01",
  entity_type: "LEMMA", title: id, summary: "", status: "valid", source_node_id: null, cited_node_ids: [], ...patch,
});

// root ─ a ─ a1
//      └ b
const treeNodes = [
  { id: "root", parent_node_id: null, title: "Root" },
  { id: "a", parent_node_id: "root", title: "Branch A" },
  { id: "a1", parent_node_id: "a", title: "Leaf A1" },
  { id: "b", parent_node_id: "root", title: "Branch B" },
];
const entities = [
  entity("lemma-a", { title: "Compactness lemma", source_node_id: "a1", summary: "Uses #proof/induction" }),
  entity("assume-b", { entity_type: "ASSUMPTION", title: "Bounded drift", cited_node_ids: ["b"] }),
  // One finding sourced in B and cited from A: it belongs to both branch views.
  entity("shared", { title: "Shared estimate", source_node_id: "b", cited_node_ids: ["a"], status: "refuted" }),
  entity("orphan", { title: "Unsourced note", entity_type: "ARTIFACT" }),
];
const tagsById = new Map<string, string[]>([
  ["lemma-a", ["proof/induction"]],
  ["assume-b", ["model"]],
  ["shared", ["proof", "model"]],
]);
const context = { tagsById, treeNodes };
const ids = (filter: Partial<ConsensusFilter>) => [...filterConsensusIds(entities, { ...EMPTY_CONSENSUS_FILTER, ...filter }, context)].sort();

describe("filterConsensusIds", () => {
  it("keeps every entity for the empty filter", () => {
    expect(ids({})).toEqual(["assume-b", "lemma-a", "orphan", "shared"]);
  });

  it("matches source and cited branches through the whole subtree", () => {
    expect(ids({ branches: ["a"] })).toEqual(["lemma-a", "shared"]);
    expect(ids({ branches: ["b"] })).toEqual(["assume-b", "shared"]);
    expect(ids({ branches: ["root"] })).toEqual(["assume-b", "lemma-a", "shared"]);
  });

  it("lets one finding appear in several topic and branch views", () => {
    expect(ids({ topics: ["proof"] })).toEqual(["lemma-a", "shared"]);
    expect(ids({ topics: ["model"] })).toEqual(["assume-b", "shared"]);
    expect(ids({ branches: ["a"] })).toContain("shared");
    expect(ids({ branches: ["b"] })).toContain("shared");
  });

  it("ORs values within a dimension and intersects across dimensions", () => {
    expect(ids({ types: ["LEMMA", "ASSUMPTION"] })).toEqual(["assume-b", "lemma-a", "shared"]);
    expect(ids({ types: ["LEMMA"], topics: ["model"] })).toEqual(["shared"]);
    expect(ids({ types: ["LEMMA"], topics: ["model"], branches: ["a"], statuses: ["refuted"] })).toEqual(["shared"]);
    expect(ids({ types: ["LEMMA"], topics: ["model"], statuses: ["valid"] })).toEqual([]);
    expect(ids({ branches: ["a"], topics: ["model"] })).toEqual(["shared"]);
  });

  it("treats #topic tokens in text as required and words as substrings", () => {
    expect(ids({ text: "#proof #model" })).toEqual(["shared"]);
    expect(ids({ text: "#PROOF compact" })).toEqual(["lemma-a"]);
    expect(ids({ text: "estimate" })).toEqual(["shared"]);
    expect(ids({ text: "induction" })).toEqual(["lemma-a"]);
    expect(ids({ text: "missing-word" })).toEqual([]);
  });

  it("matches nested tags from their parent topic but not the reverse", () => {
    expect(ids({ topics: ["proof/induction"] })).toEqual(["lemma-a"]);
    expect(ids({ topics: ["pro"] })).toEqual([]);
  });

  it("keeps a branch that no longer exists from matching anything else", () => {
    expect(ids({ branches: ["deleted-node"] })).toEqual([]);
  });

  it("never mutates entities or tags", () => {
    const before = JSON.stringify({ entities, tags: [...tagsById] });
    ids({ types: ["LEMMA"], topics: ["proof"], branches: ["root"], text: "#model x" });
    expect(JSON.stringify({ entities, tags: [...tagsById] })).toBe(before);
  });
});

describe("organization helpers", () => {
  it("parses the query and normalizes topics", () => {
    expect(parseConsensusQuery("  Foo #Bar  # #baz/qux ")).toEqual({ words: ["foo", "#"], topics: ["bar", "baz/qux"] });
  });

  it("lists distinct topics and flags missing references", () => {
    expect(consensusTopics(tagsById)).toEqual(["model", "proof", "proof/induction"]);
    expect(missingConsensusReferences(
      { ...EMPTY_CONSENSUS_FILTER, topics: ["proof", "gone"], statuses: ["valid", "archived"], branches: ["a", "deleted"] },
      { topics: consensusTopics(tagsById), statuses: ["valid", "refuted"], treeNodeIds: new Set(treeNodes.map((node) => node.id)) },
    )).toEqual({ topics: ["gone"], statuses: ["archived"], branches: ["deleted"] });
  });

  it("keeps active topics that resolve only through nested tags", () => {
    const filter = { ...EMPTY_CONSENSUS_FILTER, topics: ["proof", "model", "gone"] };
    expect(activeParentTopics(filter, ["model", "proof/bycases"], ["gone"])).toEqual(["proof"]);
    expect(activeParentTopics(filter, ["model", "proof"], ["gone"])).toEqual([]);
  });

  it("compares filters regardless of order and surrounding whitespace", () => {
    expect(sameConsensusFilter({ ...EMPTY_CONSENSUS_FILTER, types: ["A", "B"], text: " x " }, { ...EMPTY_CONSENSUS_FILTER, types: ["B", "A"], text: "x" })).toBe(true);
    expect(sameConsensusFilter({ ...EMPTY_CONSENSUS_FILTER, types: ["A"] }, { ...EMPTY_CONSENSUS_FILTER, types: ["B"] })).toBe(false);
  });

  it("walks subtrees and outlines a tree, tolerating cycles", () => {
    expect([...branchSubtree(treeNodes, ["a"])].sort()).toEqual(["a", "a1"]);
    const cyclic = [...treeNodes, { id: "x", parent_node_id: "y", title: "X" }, { id: "y", parent_node_id: "x", title: "Y" }];
    expect([...branchSubtree(cyclic, ["x"])].sort()).toEqual(["x", "y"]);
    expect(treeOutline(cyclic).map(({ node, depth }) => `${node.id}:${depth}`)).toEqual(["root:0", "a:1", "a1:2", "b:1", "x:0", "y:0"]);
  });
});
