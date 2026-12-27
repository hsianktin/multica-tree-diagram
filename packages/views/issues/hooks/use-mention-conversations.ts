"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { useCurrentWorkspace } from "@multica/core/paths";
import { projectDetailOptions, projectTreeOptions } from "@multica/core/projects/queries";
import type { MentionItem } from "../../editor/extensions/mention-suggestion";
import { useResearchProjectRenderContext } from "../../projects/research-project-render-context";

const nodeOrder: Record<string, number> = { running: 0, pending: 1, stale: 2 };

/**
 * The project's main conversation and its Research nodes, open nodes first, for
 * the `@` picker of a comment composer. Issues come from the picker's own search.
 */
export function useMentionConversations(): MentionItem[] {
  const wsId = useCurrentWorkspace()?.id ?? "";
  const projectId = useResearchProjectRenderContext();
  const { data: project } = useQuery({ ...projectDetailOptions(wsId, projectId ?? ""), enabled: !!wsId && !!projectId });
  const { data: tree } = useQuery({
    ...projectTreeOptions(wsId, projectId ?? ""),
    enabled: !!wsId && !!projectId && project?.mode === "research",
  });
  return useMemo(() => {
    const items: MentionItem[] = [];
    if (project?.manager_issue_id && project.manager_agent_id) {
      items.push({ id: project.id, label: project.title, type: "project", address: true });
    }
    const nodes = (tree?.nodes ?? []).filter((node) => node.status !== "pruned")
      .sort((a, b) => (nodeOrder[a.status] ?? 3) - (nodeOrder[b.status] ?? 3));
    for (const node of nodes) items.push({ id: node.id, label: node.title, type: "node", address: true });
    return items;
  }, [project, tree]);
}
