// @vitest-environment node
import { expect, it } from "vitest";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { resolveTreeNode } from "./tree-node-link";

const time = "2026-12-01T00:00:00Z";
const live = {
  id: "live", project_id: "p", workspace_id: "ws", title: "Result", status: "running",
  created_at: time, updated_at: time, relation_type: "ROOT",
};

it("uses only live, in-project survivors and never follows the historical target", () => {
  const tree = PropositionTreeSchema.parse({
    nodes: [live, { ...live, id: "foreign", project_id: "other" }, { ...live, id: "outside", workspace_id: "other" }],
    redirects: [
      { node_id: "live", resolved_id: "missing" },
      { node_id: "gone", resolved_id: null, target_id: "live" },
      { node_id: "dangling", resolved_id: "missing" },
      { node_id: "wrong-project", resolved_id: "foreign" },
      { node_id: "wrong-workspace", resolved_id: "outside" },
    ],
  });
  expect(resolveTreeNode(tree, "ws", "p", "live")?.id).toBe("live");
  for (const id of ["gone", "dangling", "unknown", "wrong-project", "wrong-workspace", ""]) {
    expect(resolveTreeNode(tree, "ws", "p", id)).toBeNull();
  }
});

it("keeps direct links working on servers without redirects and leaves unknown IDs unresolved", () => {
  const tree = PropositionTreeSchema.parse({ nodes: [live] });
  expect(resolveTreeNode(tree, "ws", "p", "live")?.id).toBe("live");
  expect(resolveTreeNode(tree, "ws", "p", "old")).toBeNull();
});
