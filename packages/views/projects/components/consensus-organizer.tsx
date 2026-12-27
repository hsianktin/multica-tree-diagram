"use client";

import { useMemo, useState } from "react";
import { Check, Pencil, RotateCcw, X } from "lucide-react";
import type { ProjectConsensus, PropositionTree } from "@multica/core/api/schemas";
import { useAuthStore } from "@multica/core/auth";
import {
  consensusViewScope,
  EMPTY_CONSENSUS_SCOPE,
  useConsensusViewStore,
  type ConsensusFilter,
} from "@multica/core/projects";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { CONSENSUS_TYPES } from "./consensus-graph-model";
import {
  activeParentTopics,
  consensusTopics,
  filterConsensusIds,
  isConsensusFilterActive,
  missingConsensusReferences,
  sameConsensusFilter,
  treeOutline,
  type ConsensusTagsById,
} from "./consensus-organization";

type TreeNode = PropositionTree["nodes"][number];

/** The persisted organization scope for this reader in this project. */
export function useConsensusOrganizationScope(wsId: string, projectId: string) {
  const userId = useAuthStore((state) => state.user?.id ?? "");
  const scope = consensusViewScope(wsId, userId, projectId);
  const state = useConsensusViewStore((store) => store.scopes[scope] ?? EMPTY_CONSENSUS_SCOPE);
  return { scope, ...state };
}

/**
 * The set of consensus ids the organization controls leave visible. The parent
 * feeds it to the list and the topology; nothing here writes to the graph.
 */
export function useConsensusVisibleIds(
  entities: ProjectConsensus["entities"],
  filter: ConsensusFilter,
  tagsById: ConsensusTagsById,
  treeNodes: readonly TreeNode[],
): Set<string> {
  return useMemo(() => filterConsensusIds(entities, filter, { tagsById, treeNodes }), [entities, filter, tagsById, treeNodes]);
}

interface Props {
  wsId: string;
  projectId: string;
  entities: ProjectConsensus["entities"];
  tagsById: ConsensusTagsById;
  treeNodes: readonly TreeNode[];
  visibleCount: number;
}

function toggle(list: readonly string[], value: string) {
  return list.includes(value) ? list.filter((item) => item !== value) : [...list, value];
}

export function ConsensusOrganizer({ wsId, projectId, entities, tagsById, treeNodes, visibleCount }: Props) {
  const { t } = useT("projects");
  const { scope, filter, views, activeViewId } = useConsensusOrganizationScope(wsId, projectId);
  const setFilter = useConsensusViewStore((store) => store.setFilter);
  const resetFilter = useConsensusViewStore((store) => store.resetFilter);
  const saveView = useConsensusViewStore((store) => store.saveView);
  const updateView = useConsensusViewStore((store) => store.updateView);
  const removeView = useConsensusViewStore((store) => store.removeView);
  const applyView = useConsensusViewStore((store) => store.applyView);
  const [naming, setNaming] = useState<{ id: string | null; name: string } | null>(null);

  const topics = useMemo(() => consensusTopics(tagsById), [tagsById]);
  const statuses = useMemo(() => [...new Set(entities.map((entity) => entity.status))].sort(), [entities]);
  const outline = useMemo(() => treeOutline(treeNodes), [treeNodes]);
  const nodeTitle = useMemo(() => new Map(treeNodes.map((node) => [node.id, node.title])), [treeNodes]);
  const missing = useMemo(
    () => missingConsensusReferences(filter, { topics, statuses, treeNodeIds: new Set(nodeTitle.keys()) }),
    [filter, topics, statuses, nodeTitle],
  );
  const parentTopics = useMemo(() => activeParentTopics(filter, topics, missing.topics), [filter, topics, missing.topics]);
  const activeView = views.find((view) => view.id === activeViewId) ?? null;
  const modified = activeView !== null && !sameConsensusFilter(activeView.filter, filter);
  const update = (patch: Partial<ConsensusFilter>) => setFilter(scope, { ...filter, ...patch });

  const chip = (label: string, pressed: boolean, onClick: () => void, isMissing = false) => (
    <Button key={label} size="sm" variant={pressed ? "secondary" : "outline"} aria-pressed={pressed}
      className={isMissing ? "text-destructive line-through" : undefined}
      aria-label={isMissing ? t(($) => $.consensus.organize.missing, { name: label }) : undefined}
      onClick={onClick}>{label}</Button>
  );

  const submitName = () => {
    if (!naming || !naming.name.trim()) return;
    if (naming.id) updateView(scope, naming.id, { name: naming.name });
    else saveView(scope, naming.name);
    setNaming(null);
  };

  return (
    <div className="mb-3 space-y-3" data-testid="consensus-organizer">
      <Input type="search" value={filter.text} aria-label={t(($) => $.consensus.organize.search_label)}
        placeholder={t(($) => $.consensus.organize.search_placeholder)}
        onChange={(event) => update({ text: event.target.value })} />

      <section aria-label={t(($) => $.consensus.organize.saved_views)} className="space-y-1">
        <h3 className="text-caption font-medium text-muted-foreground">{t(($) => $.consensus.organize.saved_views)}</h3>
        {!views.length && <p className="text-caption text-muted-foreground">{t(($) => $.consensus.organize.no_views)}</p>}
        <ul className="space-y-1">
          {views.map((view) => (
            <li key={view.id} className="flex items-center gap-1">
              <Button size="sm" variant={view.id === activeViewId ? "secondary" : "ghost"} aria-pressed={view.id === activeViewId}
                className={`min-w-0 flex-1 justify-start ${view.id === activeViewId ? "font-semibold" : ""}`}
                onClick={() => applyView(scope, view.id)}>
                <span className="truncate">{view.name}</span>
              </Button>
              <Button size="icon-sm" variant="ghost" aria-label={t(($) => $.consensus.organize.rename_view, { name: view.name })}
                onClick={() => setNaming({ id: view.id, name: view.name })}><Pencil /></Button>
              <Button size="icon-sm" variant="ghost" aria-label={t(($) => $.consensus.organize.remove_view, { name: view.name })}
                onClick={() => removeView(scope, view.id)}><X /></Button>
            </li>
          ))}
        </ul>
        {naming ? (
          <form className="flex items-center gap-1" onSubmit={(event) => { event.preventDefault(); submitName(); }}>
            <Input autoFocus value={naming.name} maxLength={80} aria-label={t(($) => $.consensus.organize.view_name)}
              onChange={(event) => setNaming({ ...naming, name: event.target.value })}
              onKeyDown={(event) => { if (event.key === "Escape") setNaming(null); }} />
            <Button type="submit" size="icon-sm" variant="ghost" disabled={!naming.name.trim()} aria-label={t(($) => $.consensus.organize.save)}><Check /></Button>
            <Button type="button" size="icon-sm" variant="ghost" aria-label={t(($) => $.consensus.organize.cancel)} onClick={() => setNaming(null)}><X /></Button>
          </form>
        ) : (
          <div className="flex flex-wrap gap-1">
            <Button size="sm" variant="outline" disabled={!isConsensusFilterActive(filter)} onClick={() => setNaming({ id: null, name: "" })}>
              {t(($) => $.consensus.organize.save_view)}
            </Button>
            {modified && activeView && (
              <Button size="sm" variant="outline" onClick={() => updateView(scope, activeView.id, { filter })}>
                {t(($) => $.consensus.organize.update_view)}
              </Button>
            )}
            <Button size="sm" variant="ghost" disabled={!isConsensusFilterActive(filter) && !activeViewId} onClick={() => resetFilter(scope)}>
              <RotateCcw />{t(($) => $.consensus.organize.reset)}
            </Button>
          </div>
        )}
      </section>

      <section aria-label={t(($) => $.consensus.organize.types)} className="space-y-1">
        <h3 className="text-caption font-medium text-muted-foreground">{t(($) => $.consensus.organize.types)}</h3>
        <div className="flex flex-wrap gap-1" aria-label="Filter consensus by type">
          {CONSENSUS_TYPES.map((type) => chip(type, filter.types.includes(type), () => update({ types: toggle(filter.types, type) })))}
        </div>
      </section>

      <section aria-label={t(($) => $.consensus.organize.statuses)} className="space-y-1">
        <h3 className="text-caption font-medium text-muted-foreground">{t(($) => $.consensus.organize.statuses)}</h3>
        <div className="flex flex-wrap gap-1">
          {statuses.map((status) => chip(status, filter.statuses.includes(status), () => update({ statuses: toggle(filter.statuses, status) })))}
          {missing.statuses.map((status) => chip(status, true, () => update({ statuses: toggle(filter.statuses, status) }), true))}
        </div>
      </section>

      <section aria-label={t(($) => $.consensus.organize.topics)} className="space-y-1">
        <h3 className="text-caption font-medium text-muted-foreground">{t(($) => $.consensus.organize.topics)}</h3>
        {!topics.length && !parentTopics.length && !missing.topics.length && <p className="text-caption text-muted-foreground">{t(($) => $.consensus.organize.no_topics)}</p>}
        <div className="flex max-h-32 flex-wrap gap-1 overflow-y-auto">
          {topics.map((topic) => chip(`#${topic}`, filter.topics.includes(topic), () => update({ topics: toggle(filter.topics, topic) })))}
          {parentTopics.map((topic) => chip(`#${topic}`, true, () => update({ topics: toggle(filter.topics, topic) })))}
          {missing.topics.map((topic) => chip(`#${topic}`, true, () => update({ topics: toggle(filter.topics, topic) }), true))}
        </div>
      </section>

      <section aria-label={t(($) => $.consensus.organize.branches)} className="space-y-1">
        <h3 className="text-caption font-medium text-muted-foreground">{t(($) => $.consensus.organize.branches)}</h3>
        <select className="block w-full rounded-md border bg-background p-1.5 text-body" value=""
          aria-label={t(($) => $.consensus.organize.add_branch)}
          onChange={(event) => { if (event.target.value) update({ branches: [...filter.branches, event.target.value] }); }}>
          <option value="">{t(($) => $.consensus.organize.add_branch)}</option>
          {outline.filter(({ node }) => !filter.branches.includes(node.id)).map(({ node, depth }) => (
            <option key={node.id} value={node.id}>{`${"  ".repeat(depth)}${node.title}`}</option>
          ))}
        </select>
        <ul className="flex flex-wrap gap-1">
          {filter.branches.map((id) => {
            const isMissing = missing.branches.includes(id);
            const label = nodeTitle.get(id) ?? id;
            return (
              <li key={id}>
                <Button size="sm" variant="secondary" className={`max-w-full ${isMissing ? "text-destructive line-through" : ""}`}
                  aria-label={t(($) => $.consensus.organize.remove_filter, { name: isMissing ? t(($) => $.consensus.organize.missing, { name: label }) : label })}
                  onClick={() => update({ branches: filter.branches.filter((branch) => branch !== id) })}>
                  <span className="truncate">{label}</span><X />
                </Button>
              </li>
            );
          })}
        </ul>
      </section>

      <p className="text-caption text-muted-foreground" aria-live="polite">
        {t(($) => $.consensus.organize.count, { visible: visibleCount, total: entities.length })}
      </p>
    </div>
  );
}
