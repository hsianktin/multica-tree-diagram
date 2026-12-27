import type { PropositionTree, TreeReorganizeAction } from "@multica/core/api/schemas";

type TreeNode = PropositionTree["nodes"][number];

export type ReorganizeDestination = { node: TreeNode; path: string[] };

/** Why a destination is withheld. The server re-checks every rule. */
export type ReorganizeExclusion = "self" | "descendant" | "current_parent" | "no_issue";

export type ReorganizeChoices =
  | { blocked: "missing" | "root"; destinations: []; excluded: Record<ReorganizeExclusion, number> }
  | { blocked: null; destinations: ReorganizeDestination[]; excluded: Record<ReorganizeExclusion, number> };

/**
 * Destinations a node can be moved, merged or demoted into without making a
 * cycle: never itself or its own subtree, never a root source, and for a move
 * never the parent it already has. A conversion needs a target with a linked
 * issue to hold the new issue, so the server refuses targets without one.
 */
export function reorganizeChoices(tree: PropositionTree, sourceId: string, action: TreeReorganizeAction): ReorganizeChoices {
  const excluded: Record<ReorganizeExclusion, number> = { self: 0, descendant: 0, current_parent: 0, no_issue: 0 };
  const byId = new Map(tree.nodes.map((node) => [node.id, node]));
  const source = byId.get(sourceId);
  if (!source) return { blocked: "missing", destinations: [], excluded };
  if (!source.parent_node_id) return { blocked: "root", destinations: [], excluded };

  const children = new Map<string, TreeNode[]>();
  for (const node of tree.nodes) {
    if (!node.parent_node_id || !byId.has(node.parent_node_id)) continue;
    children.set(node.parent_node_id, [...(children.get(node.parent_node_id) ?? []), node]);
  }
  const subtree = new Set<string>();
  const pending = [source.id];
  while (pending.length) {
    const id = pending.pop()!;
    if (subtree.has(id)) continue;
    subtree.add(id);
    for (const child of children.get(id) ?? []) pending.push(child.id);
  }

  // Depth-first from the roots so the list reads like the tree.
  const destinations: ReorganizeDestination[] = [];
  const seen = new Set<string>();
  const visit = (node: TreeNode, path: string[]) => {
    if (seen.has(node.id)) return;
    seen.add(node.id);
    if (node.id === source.id) excluded.self++;
    else if (subtree.has(node.id)) excluded.descendant++;
    else if (action === "move" && node.id === source.parent_node_id) excluded.current_parent++;
    else if (action === "demote" && !node.issue_id) excluded.no_issue++;
    else destinations.push({ node, path });
    for (const child of children.get(node.id) ?? []) visit(child, [...path, node.title]);
  };
  for (const node of tree.nodes) {
    if (!node.parent_node_id || !byId.has(node.parent_node_id)) visit(node, []);
  }
  return { blocked: null, destinations, excluded };
}

/** The node that should hold focus after a successful change. */
export function reorganizeSurvivor(action: TreeReorganizeAction, result: { node_id: string; target_id: string }) {
  return action === "move" ? result.node_id : result.target_id;
}
