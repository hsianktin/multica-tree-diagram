// @vitest-environment node
import { describe, expect, it } from "vitest";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { reorganizeChoices, reorganizeSurvivor } from "./tree-reorganize-model";

const time = "2026-12-14T00:00:00Z";
// root ─┬─ a ── a1 ── a2      (a1 and a2 have no linked issue)
//       └─ b
const tree = PropositionTreeSchema.parse({
  nodes: [
    ["root", null], ["a", "root"], ["a1", "a"], ["a2", "a1"], ["b", "root"],
  ].map(([id, parent]) => ({
    id, parent_node_id: parent, project_id: "p", workspace_id: "ws", title: id!.toUpperCase(),
    issue_id: id === "a1" || id === "a2" ? null : `issue-${id}`,
    status: "running", relation_type: "SUBSET", created_at: time, updated_at: time,
  })),
});
const ids = (choices: ReturnType<typeof reorganizeChoices>) => choices.destinations.map(({ node }) => node.id);

describe("reorganizeChoices", () => {
  it("never offers the node itself or its subtree, so no change can make a cycle", () => {
    for (const action of ["move", "merge", "demote"] as const) {
      const choices = reorganizeChoices(tree, "a", action);
      expect(ids(choices)).not.toContain("a");
      expect(ids(choices)).not.toContain("a1");
      expect(ids(choices)).not.toContain("a2");
      expect(choices.excluded).toMatchObject({ self: 1, descendant: 2 });
    }
  });

  it("drops the current parent only for a move, where it would be a no-op", () => {
    expect(ids(reorganizeChoices(tree, "a1", "move"))).toEqual(["root", "b"]);
    expect(reorganizeChoices(tree, "a1", "move").excluded.current_parent).toBe(1);
    expect(ids(reorganizeChoices(tree, "a1", "merge"))).toEqual(["root", "a", "b"]);
    expect(ids(reorganizeChoices(tree, "a1", "demote"))).toEqual(["root", "a", "b"]);
  });

  it("offers a conversion only targets with a linked issue, which the server requires", () => {
    const choices = reorganizeChoices(tree, "b", "demote");
    expect(ids(choices)).toEqual(["root", "a"]);
    expect(choices.excluded).toEqual({ self: 1, descendant: 0, current_parent: 0, no_issue: 2 });
    expect(ids(reorganizeChoices(tree, "b", "merge"))).toContain("a1");
    expect(reorganizeChoices(tree, "b", "move").excluded.no_issue).toBe(0);
  });

  it("lists destinations in tree order with their ancestor path", () => {
    const choices = reorganizeChoices(tree, "b", "merge");
    expect(choices.destinations.map(({ node, path }) => [node.id, path])).toEqual([
      ["root", []], ["a", ["ROOT"]], ["a1", ["ROOT", "A"]], ["a2", ["ROOT", "A", "A1"]],
    ]);
  });

  it("blocks a root or unknown source", () => {
    expect(reorganizeChoices(tree, "root", "move")).toMatchObject({ blocked: "root", destinations: [] });
    expect(reorganizeChoices(tree, "gone", "merge")).toMatchObject({ blocked: "missing", destinations: [] });
  });

  it("survives a cyclic or orphaned snapshot without looping", () => {
    const broken = PropositionTreeSchema.parse({
      nodes: [["x", "y"], ["y", "x"], ["z", "missing"], ["w", "z"]].map(([id, parent]) => ({
        id, parent_node_id: parent, project_id: "p", workspace_id: "ws", title: id,
        status: "running", relation_type: "SUBSET", created_at: time, updated_at: time,
      })),
    });
    expect(ids(reorganizeChoices(broken, "w", "merge"))).toEqual(["z"]);
  });
});

describe("reorganizeSurvivor", () => {
  it("focuses the moved node, or the destination that absorbed it", () => {
    const result = { node_id: "source", target_id: "target" };
    expect(reorganizeSurvivor("move", result)).toBe("source");
    expect(reorganizeSurvivor("merge", result)).toBe("target");
    expect(reorganizeSurvivor("demote", result)).toBe("target");
  });
});
