import type { PropositionTree } from "@multica/core/api/schemas";

export function treeNodeHref(projectPath: string, nodeId: string): string {
  return `${projectPath}?view=tree&node=${encodeURIComponent(nodeId)}`;
}

/** The server collapses merge chains. Only a live node in this tree can be a destination. */
export function resolveTreeNode(
  tree: PropositionTree | undefined,
  wsId: string,
  projectId: string,
  id: string | null | undefined,
) {
  if (!tree || !id) return null;
  const direct = tree.nodes.find((node) => node.id === id);
  const resolved = direct ? null : tree.redirects?.find((row) => row.node_id === id)?.resolved_id;
  const node = direct ?? (resolved ? tree.nodes.find((item) => item.id === resolved) : null);
  return node?.workspace_id === wsId && node.project_id === projectId ? node : null;
}
