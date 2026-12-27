"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  coordinationGroup,
  type CoordinationConversation,
  type CoordinationExchange,
  type CoordinationSelection,
  type ProjectCoordination,
} from "@multica/core/projects/coordination";
import type { PropositionTree } from "@multica/core/api/schemas";
import { projectTreeOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { IssueGraphView } from "../../../issues/components/issue-graph-view";
import type { TreeCoordination } from "../../../issues/components/proposition-coordination";
import { groupPairs } from "./stage";
import { isLost, useCoordinationText } from "./parts";

const MANAGER = "";

/**
 * The tree node a conversation belongs to, MANAGER for the project manager, or
 * null for people and work outside the tree.
 */
export function placeOnTree(conversations: ReadonlyMap<string, CoordinationConversation>, nodes: ReadonlySet<string>) {
  return (id: string): string | null => {
    const seen = new Set<string>();
    for (let c = conversations.get(id); c && !seen.has(c.id); c = c.parent_id ? conversations.get(c.parent_id) : undefined) {
      if (c.kind === "manager") return seen.size ? null : MANAGER;
      if (c.node_id && nodes.has(c.node_id)) return c.node_id;
      seen.add(c.id);
    }
    return null;
  };
}

/** The involved nodes and their ancestors, without the Front and the proof overlays. */
export function treeAround(tree: PropositionTree, involved: Iterable<string>, whole: boolean): PropositionTree {
  const byId = new Map(tree.nodes.map((n) => [n.id, n]));
  const keep = new Set<string>();
  for (const id of involved) {
    for (let n = byId.get(id); n && !keep.has(n.id); n = n.parent_node_id ? byId.get(n.parent_node_id) : undefined) keep.add(n.id);
  }
  return {
    ...tree,
    nodes: whole ? tree.nodes : tree.nodes.filter((n) => keep.has(n.id)),
    front: [], front_node_ids: [], critical_node_ids: [], references: [], proofs: undefined,
  };
}

/** Research: the exchanges drawn on the project's own tree. */
export function TreeTopology({ wsId, projectId, data, conversations, exchanges, every, chain, selection, onSelect }: {
  wsId: string;
  projectId: string;
  data: ProjectCoordination;
  conversations: ReadonlyMap<string, CoordinationConversation>;
  exchanges: CoordinationExchange[];
  every: boolean;
  chain: ReadonlySet<string>;
  selection: CoordinationSelection;
  onSelect: (s: CoordinationSelection) => void;
}) {
  const text = useCoordinationText();
  const { t } = text;
  const { data: tree, isError, refetch } = useQuery(projectTreeOptions(wsId, projectId));
  const place = useMemo(() => placeOnTree(conversations, new Set(tree?.nodes.map((n) => n.id))), [conversations, tree]);
  const chosen = selection.conversation ? place(selection.conversation) : null;
  const shown = useMemo(() => {
    if (!tree) return null;
    const pairs = groupPairs(exchanges, (e) => {
      const [from, to] = [place(e.from), place(e.to)];
      return from === null || to === null ? null : [from, to];
    });
    const drawn = pairs.reduce((n, p) => n + p.all.length, 0);
    const involved = [...pairs.flatMap((p) => [p.from, p.to]), ...exchanges.flatMap((e) => [place(e.from), place(e.to)]), ...data.waits.map((w) => place(w.issue_id)), chosen]
      .filter((id): id is string => !!id);
    return { pairs, unplaced: exchanges.length - drawn, tree: treeAround(tree, involved, every) };
  }, [tree, exchanges, place, data.waits, chosen, every]);

  if (!shown) {
    if (!isError) return <Skeleton className="h-96 w-full" />;
    return (
      <div role="alert" className="flex flex-col items-center gap-3 py-16 text-body text-muted-foreground">
        {t(($) => $.tree.load_error)}
        <Button variant="outline" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button>
      </div>
    );
  }
  const titles = new Map(shown.tree.nodes.map((n) => [n.id, n.title]));
  const name = (id: string) => (id === MANAGER ? t(($) => $.manager.button) : titles.get(id) ?? id);
  const manager = data.conversations.find((c) => c.kind === "manager");
  const overlay: TreeCoordination = {
    label: t(($) => $.coordination.topology_help),
    links: shown.pairs.map(({ from, to, all, worst, target }) => ({
      id: target.id,
      from: from || null,
      to: to || null,
      state: worst.state,
      group: coordinationGroup(worst),
      dashed: worst.basis !== "recorded",
      cut: isLost(worst),
      pressed: all.some((e) => e.id === selection.exchange),
      dimmed: chain.size ? !all.some((e) => chain.has(e.id)) : chosen !== null && from !== chosen && to !== chosen,
      label: t(($) => $.coordination.edge_count, { from: name(from), to: name(to), count: all.length, state: text.state(worst) }),
    })),
    onSelect: (id) => onSelect({ exchange: id }),
    manager: manager && {
      label: t(($) => $.manager.button),
      pressed: selection.conversation === manager.id,
      onSelect: () => onSelect({ conversation: manager.id }),
    },
  };
  const conversationOf = (node: string) =>
    data.conversations.find((c) => c.kind === "node" && c.node_id === node) ?? data.conversations.find((c) => c.node_id === node);
  return (
    <>
      <div data-stage="tree" className="flex h-[min(72svh,46rem)] min-h-96 overflow-hidden rounded-xl border border-surface-border">
        <IssueGraphView
          // The canvas frames itself once. Frame the whole tree again when it is asked for.
          key={every ? "whole" : "involved"}
          tree={shown.tree}
          projectId={projectId}
          coordination={overlay}
          selectedId={chosen || null}
          onSelectNode={(id) => {
            const c = conversationOf(id);
            onSelect(c && c.id !== selection.conversation ? { conversation: c.id } : {});
          }}
        />
      </div>
      {shown.unplaced > 0 && <p className="mt-2 text-caption text-muted-foreground">{t(($) => $.coordination.unplaced, { count: shown.unplaced })}</p>}
    </>
  );
}
