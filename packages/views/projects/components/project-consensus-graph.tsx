"use client";

import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { projectConsensusOptions, projectTreeOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useConsensusViewStore } from "@multica/core/projects";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { CONSENSUS_TYPES, layoutConsensus, type ConsensusType } from "./consensus-graph-model";
import { ConsensusGraphCanvas } from "./consensus-graph-canvas";
import { ConsensusSummary } from "./consensus-summary";
import { buildConsensusWikilinks } from "./consensus-wikilinks";
import { ConsensusOrganizer, useConsensusOrganizationScope, useConsensusVisibleIds } from "./consensus-organizer";

const NO_TREE_NODES: never[] = [];

interface Props {
  wsId: string;
  projectId: string;
  treeNodeHref: (id: string) => string;
  selectedId: string | null;
  onSelect: (id: string) => void;
}

export function ProjectConsensusGraph({ wsId, projectId, treeNodeHref, selectedId, onSelect }: Props) {
  const { t } = useT("projects");
  const ct = (key: "tab" | "title" | "publish" | "publish_action" | "loading" | "load_error" | "filter_empty" | "select_hint" | "source_node" | "cited_nodes" | "no_source" | "no_citations" | "refute" | "refute_error" | "publish_title" | "type" | "title_label" | "summary" | "none" | "publishing") => t(($) => $.consensus[key]);
  const queryClient = useQueryClient();
  const listRef = useRef<HTMLUListElement | null>(null);
  const { data: graph = { entities: [], edges: [] }, isPending, error, refetch } = useQuery(projectConsensusOptions(wsId, projectId));
  const { data: tree } = useQuery(projectTreeOptions(wsId, projectId));
  const { scope, filter } = useConsensusOrganizationScope(wsId, projectId);
  const resetFilter = useConsensusViewStore((store) => store.resetFilter);
  const [publishOpen, setPublishOpen] = useState(false);
  const [title, setTitle] = useState("");
  const [summary, setSummary] = useState("");
  const [entityType, setEntityType] = useState<ConsensusType>("LEMMA");
  const [sourceNodeId, setSourceNodeId] = useState("");
  const [submitError, setSubmitError] = useState<string | null>(null);
  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: projectConsensusOptions(wsId, projectId).queryKey });
    void queryClient.invalidateQueries({ queryKey: projectTreeOptions(wsId, projectId).queryKey });
  };
  const publish = useMutation({
    mutationFn: () => api.createProjectConsensus(wsId, projectId, {
      entityType, title: title.trim(), summary: summary.trim(), sourceNodeId: sourceNodeId || null,
      citedNodeIds: sourceNodeId ? [sourceNodeId] : [],
    }),
    onSuccess: (entity) => {
      setPublishOpen(false);
      setTitle("");
      setSummary("");
      setSubmitError(null);
      onSelect(entity.id);
      invalidate();
    },
    onError: (cause) => setSubmitError(cause instanceof Error ? cause.message : "Could not publish consensus"),
  });
  const refute = useMutation({
    mutationFn: (id: string) => api.refuteProjectConsensus(projectId, id),
    onSuccess: invalidate,
  });
  const treeNodes = tree?.nodes ?? NO_TREE_NODES;
  const entities = useMemo(() => graph.entities.filter((entity) =>
    entity.workspace_id === wsId && entity.project_id === projectId), [graph.entities, wsId, projectId]);
  const wikilinks = useMemo(() => buildConsensusWikilinks(entities), [entities]);
  const filtered = useConsensusVisibleIds(entities, filter, wikilinks.tagsById, treeNodes);
  const edges = useMemo(() => graph.edges.filter((edge) =>
    edge.workspace_id === wsId && edge.project_id === projectId), [graph.edges, wsId, projectId]);
  const visibleEntities = useMemo(() => layoutConsensus({ entities, edges }, filtered).layers.flat(),
    [entities, edges, filtered]);
  const selected = entities.find((entity) => entity.id === selectedId) ?? null;
  const nodeById = new Map((tree?.nodes ?? []).map((node) => [node.id, node]));

  // Selection also arrives from deep links, the node inspector, the canvas and
  // the command palette. Reveal it in the list once the fetched graph renders;
  // the canvas brings it into its own viewport.
  useLayoutEffect(() => {
    if (!selectedId) return;
    for (const item of listRef.current?.querySelectorAll<HTMLElement>("[data-consensus-id]") ?? []) {
      if (item.dataset.consensusId === selectedId) item.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    }
  }, [visibleEntities, selectedId]);

  return (
    <div data-testid="consensus-workspace" className="flex min-h-0 min-w-0 flex-1 flex-col lg:flex-row">
      <aside className="flex max-h-[50vh] w-full shrink-0 flex-col overflow-y-auto border-b p-3 lg:max-h-none lg:w-72 lg:border-r lg:border-b-0" aria-label="Consensus filters">
        <div className="mb-3 flex items-center justify-between gap-2">
          <h2 className="font-semibold">{ct("title")}</h2>
          <Button size="sm" onClick={() => setPublishOpen(true)}>{ct("publish")}</Button>
        </div>
        {/* Keyed by scope so an unfinished save or rename draft never carries into another user, project or workspace. */}
        <ConsensusOrganizer key={scope} wsId={wsId} projectId={projectId} entities={entities} tagsById={wikilinks.tagsById}
          treeNodes={treeNodes} visibleCount={filtered.size} />
        {/* The sidebar itself scrolls; a flexible list here would shrink to 0 px under the organizer. */}
        <div className="flex-none" aria-label="Consensus entities">
          {isPending && <p className="text-body text-muted-foreground">{ct("loading")}</p>}
          {error && <div role="alert"><p>{ct("load_error")}</p><Button variant="outline" size="sm" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button></div>}
          <ul ref={listRef} className="space-y-1">
            {visibleEntities.map((entity) => (
              <li key={entity.id}>
                <button type="button" data-consensus-id={entity.id} aria-pressed={selectedId === entity.id}
                  className={`w-full rounded-md px-2 py-1.5 text-left text-body hover:bg-accent ${selectedId === entity.id ? "bg-accent ring-1 ring-primary" : ""}`}
                  onClick={() => onSelect(entity.id)}>
                  <span className="block truncate font-medium">{entity.title}</span>
                  <span className="text-caption text-muted-foreground">{entity.entity_type} · {entity.status}</span>
                </button>
              </li>
            ))}
          </ul>
          {!isPending && !error && !visibleEntities.length && (
            <div className="space-y-2">
              <p className="text-body text-muted-foreground">{ct("filter_empty")}</p>
              {entities.length > 0 && <Button size="sm" variant="outline" onClick={() => resetFilter(scope)}>{t(($) => $.consensus.organize.reset)}</Button>}
            </div>
          )}
        </div>
      </aside>
      <section className="flex min-h-[360px] min-w-0 flex-none flex-col lg:flex-1 lg:overflow-y-auto" aria-label="Consensus topology">
        <ConsensusGraphCanvas key={scope} entities={visibleEntities} edges={edges} links={wikilinks.links}
          tagsById={wikilinks.tagsById} selectedId={selectedId} onSelect={onSelect} />
      </section>
      <aside className="w-full shrink-0 overflow-y-auto border-t p-4 lg:w-80 lg:border-l lg:border-t-0" aria-label="Consensus details">
        {!selected ? <p className="text-body text-muted-foreground">{ct("select_hint")}</p> : (
          <article data-testid="consensus-inspector" data-entity-id={selected.id} className="space-y-4">
            {!filtered.has(selected.id) && (
              <div role="status" className="space-y-2 rounded-md bg-muted p-2 text-body text-muted-foreground">
                <p>{t(($) => $.consensus.organize.hidden_selected)}</p>
                <Button size="sm" variant="outline" onClick={() => resetFilter(scope)}>{t(($) => $.consensus.organize.reset)}</Button>
              </div>
            )}
            <div><p className="text-caption text-muted-foreground">{selected.entity_type} · {selected.status}</p><h2 className="text-title font-semibold">{selected.title}</h2></div>
            <ConsensusSummary key={`${wsId}:${projectId}:${selected.id}`} entity={selected} entities={entities} links={wikilinks.links} />
            <div><h3 className="mb-2 text-body font-medium">{ct("source_node")}</h3>{selected.source_node_id ? <AppLink className="text-body text-primary underline" href={treeNodeHref(selected.source_node_id)}>{nodeById.get(selected.source_node_id)?.title ?? selected.source_node_id}</AppLink> : <p className="text-body text-muted-foreground">{ct("no_source")}</p>}</div>
            <div><h3 className="mb-2 text-body font-medium">{ct("cited_nodes")}</h3>{selected.cited_node_ids.length ? <ul className="space-y-1">{selected.cited_node_ids.map((id) => <li key={id}><AppLink className="text-body text-primary underline" href={treeNodeHref(id)}>{nodeById.get(id)?.title ?? id}</AppLink></li>)}</ul> : <p className="text-body text-muted-foreground">{ct("no_citations")}</p>}</div>
            {selected.entity_type === "ASSUMPTION" && selected.status === "valid" && <Button variant="destructive" disabled={refute.isPending} onClick={() => refute.mutate(selected.id)}>{ct("refute")}</Button>}
            {refute.isError && <p role="alert" className="text-body text-destructive">{ct("refute_error")}</p>}
          </article>
        )}
      </aside>
      <Dialog open={publishOpen} onOpenChange={(open) => { setPublishOpen(open); setSubmitError(null); }}>
        <DialogContent>
          <DialogHeader><DialogTitle>{ct("publish_title")}</DialogTitle></DialogHeader>
          <form className="space-y-3" onSubmit={(event) => { event.preventDefault(); publish.mutate(); }}>
            <label className="block text-body">{ct("type")}<select className="mt-1 block w-full rounded-md border bg-background p-2" value={entityType} onChange={(event) => setEntityType(event.target.value as ConsensusType)}>{CONSENSUS_TYPES.map((type) => <option key={type}>{type}</option>)}</select></label>
            <label className="block text-body">{ct("title_label")}<Input required maxLength={512} value={title} onChange={(event) => setTitle(event.target.value)} /></label>
            <label className="block text-body">{ct("summary")}<Textarea value={summary} onChange={(event) => setSummary(event.target.value)} /></label>
            <label className="block text-body">{ct("source_node")}<select className="mt-1 block w-full rounded-md border bg-background p-2" value={sourceNodeId} onChange={(event) => setSourceNodeId(event.target.value)}><option value="">{ct("none")}</option>{(tree?.nodes ?? []).map((node) => <option key={node.id} value={node.id}>{node.title}</option>)}</select></label>
            {submitError && <p role="alert" className="text-body text-destructive">{submitError}</p>}
            <DialogFooter><Button type="button" variant="outline" onClick={() => setPublishOpen(false)}>{t(($) => $.tree.branch.cancel)}</Button><Button type="submit" disabled={publish.isPending || !title.trim()}>{publish.isPending ? ct("publishing") : ct("publish_action")}</Button></DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  );
}
