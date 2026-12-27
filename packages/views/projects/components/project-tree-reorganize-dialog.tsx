"use client";

import { useId, useMemo, useState } from "react";
import { ApiError } from "@multica/core/api";
import {
  PropositionRelationTypes,
  TreeReorganizeActions,
  type PropositionRelationType,
  type PropositionTree,
  type TreeReorganizeAction,
} from "@multica/core/api/schemas";
import { useReorganizeProjectTree } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { reorganizeChoices, reorganizeSurvivor } from "./tree-reorganize-model";

type TreeNode = PropositionTree["nodes"][number];

// The header and footer stay put; only this body scrolls, so the footer can
// never cover the search box or a destination on a short screen.
const BODY = "-mx-4 min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain px-4 py-0.5";

function matches(candidate: TreeNode, path: string[], needle: string) {
  return !needle || [candidate.title, ...path].some((part) => part.toLowerCase().includes(needle));
}

/** A server rejection names its reason; anything else gets a generic line. */
function serverReason(error: unknown) {
  if (!(error instanceof ApiError) || error.status >= 500) return null;
  return error.message && !error.message.startsWith("API error:") ? error.message : null;
}

export function ProjectTreeReorganizeDialog({ wsId, projectId, tree, node, onClose, onDone }: {
  wsId: string;
  projectId: string;
  tree: PropositionTree;
  node: TreeNode;
  onClose: () => void;
  /** Called with the node that survives the change, once the tree is refreshed. */
  onDone: (focusId: string) => void;
}) {
  const { t } = useT("projects");
  const reorganize = useReorganizeProjectTree(wsId, projectId);
  const [action, setAction] = useState<TreeReorganizeAction>("move");
  const [relationType, setRelationType] = useState<PropositionRelationType>("SUBSET");
  const [query, setQuery] = useState("");
  const [targetId, setTargetId] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);
  const listId = useId();
  // Freeze the snapshot while the change is applied: the refreshed tree may
  // no longer contain the source, and the confirmation must stay put.
  const [frozen, setFrozen] = useState<PropositionTree | null>(null);
  const current = frozen ?? tree;
  const choices = useMemo(() => reorganizeChoices(current, node.id, action), [current, node.id, action]);
  const needle = query.trim().toLowerCase();
  const visible = choices.destinations.filter(({ node: candidate, path }) => matches(candidate, path, needle));
  // Only a destination the user can see may be reviewed: a refreshed tree or
  // a filter can hide the one picked, and a hidden pick is never submitted.
  const target = visible.find(({ node: candidate }) => candidate.id === targetId)?.node ?? null;
  const childCount = current.nodes.filter((child) => child.parent_node_id === node.id).length;
  const busy = reorganize.isPending;
  const excludedCount = choices.excluded.self + choices.excluded.descendant + choices.excluded.current_parent;
  const reason = serverReason(reorganize.error);

  const filter = (next: string) => {
    setQuery(next);
    const pick = choices.destinations.find(({ node: candidate }) => candidate.id === targetId);
    if (pick && !matches(pick.node, pick.path, next.trim().toLowerCase())) setTargetId(null);
  };
  const chooseAction = (next: TreeReorganizeAction) => {
    setAction(next);
    setTargetId(null);
    setConfirming(false);
    reorganize.reset();
  };
  const submit = () => {
    if (!target || busy) return;
    setFrozen(tree);
    reorganize.mutate(
      { action, nodeId: node.id, targetId: target.id, ...(action === "move" ? { relationType } : {}) },
      {
        onSuccess: (result) => onDone(reorganizeSurvivor(action, result)),
        onError: () => setFrozen(null),
      },
    );
  };

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent className="flex max-h-[90dvh] flex-col gap-4 overflow-hidden sm:max-w-lg" showCloseButton={false}>
        <DialogHeader className="shrink-0">
          <DialogTitle>{t(($) => $.tree.reorganize.title)}</DialogTitle>
          <DialogDescription className="max-h-[20dvh] overflow-y-auto [overflow-wrap:anywhere]">
            {t(($) => $.tree.reorganize.source, { title: node.title })}
          </DialogDescription>
        </DialogHeader>
        {choices.blocked ? (
          <>
            <p role="alert" className="text-destructive">{t(($) => $.tree.reorganize.blocked[choices.blocked])}</p>
            <DialogFooter className="shrink-0">
              <Button type="button" variant="outline" onClick={onClose}>{t(($) => $.tree.reorganize.cancel)}</Button>
            </DialogFooter>
          </>
        ) : confirming && target ? (
          <form className="flex min-h-0 flex-1 flex-col gap-4" onSubmit={(event) => { event.preventDefault(); submit(); }}>
            <div className={BODY}>
              <div className="space-y-2 rounded-md border bg-muted/40 p-3 [overflow-wrap:anywhere]">
                <p className="font-medium">
                  {t(($) => $.tree.reorganize.confirm[action], { source: node.title, target: target.title })}
                </p>
                <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
                  <li>{t(($) => $.tree.reorganize.consequence[action], { count: childCount, target: target.title })}</li>
                  {action === "move" && (
                    <li>{t(($) => $.tree.reorganize.relation_line, { relation: relationType })}</li>
                  )}
                  <li>{t(($) => $.tree.reorganize.safety)}</li>
                </ul>
              </div>
              {reorganize.isError && (
                <p role="alert" className="text-destructive [overflow-wrap:anywhere]">
                  {reason
                    ? t(($) => $.tree.reorganize.rejected, { reason })
                    : t(($) => $.tree.reorganize.error)}
                </p>
              )}
            </div>
            <DialogFooter className="shrink-0">
              <Button type="button" variant="outline" disabled={busy}
                onClick={() => { setConfirming(false); reorganize.reset(); }}>
                {t(($) => $.tree.reorganize.back)}
              </Button>
              <Button type="submit" variant={action === "move" ? "default" : "destructive"} disabled={busy} autoFocus>
                {busy ? t(($) => $.tree.reorganize.working) : t(($) => $.tree.reorganize.submit[action])}
              </Button>
            </DialogFooter>
          </form>
        ) : (
          <form className="flex min-h-0 flex-1 flex-col gap-4" onSubmit={(event) => {
            event.preventDefault();
            if (target) setConfirming(true);
          }}>
            <div className={BODY}>
              <fieldset className="grid gap-2 sm:grid-cols-3">
                <legend className="mb-1">{t(($) => $.tree.reorganize.action)}</legend>
                {TreeReorganizeActions.map((option) => (
                  <Label key={option} className={cn(
                    "flex items-start gap-2 rounded-md border px-3 py-2 font-normal",
                    action === option && "border-primary",
                  )}>
                    <input className="mt-0.5" type="radio" name="reorganize-action" value={option}
                      checked={action === option} onChange={() => chooseAction(option)} />
                    <span className="space-y-0.5">
                      <span className="block font-medium">{t(($) => $.tree.reorganize.actions[option])}</span>
                      <span className="block text-caption text-muted-foreground">{t(($) => $.tree.reorganize.hints[option])}</span>
                    </span>
                  </Label>
                ))}
              </fieldset>
              {action === "move" && (
                <label className="block space-y-1">
                  <span>{t(($) => $.tree.reorganize.relation)}</span>
                  <select
                    className="h-8 w-full rounded-md border bg-background px-2"
                    value={relationType}
                    onChange={(event) => setRelationType(event.target.value as PropositionRelationType)}
                  >
                    {PropositionRelationTypes.map((relation) => (
                      <option key={relation} value={relation}>
                        {relation} · {t(($) => $.tree.branch.relations[relation])}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              <div className="space-y-2">
                <label className="block space-y-1">
                  <span>{t(($) => $.tree.reorganize.destination)}</span>
                  <Input type="search" value={query} aria-controls={listId}
                    placeholder={t(($) => $.tree.reorganize.search)} onChange={(event) => filter(event.target.value)} />
                </label>
                <div
                  id={listId}
                  role="radiogroup"
                  aria-label={t(($) => $.tree.reorganize.destination)}
                  className="min-h-16 rounded-md border sm:max-h-64 sm:overflow-y-auto"
                >
                  {visible.length === 0 ? (
                    <p className="p-3 text-muted-foreground">{t(($) => $.tree.reorganize.no_destination)}</p>
                  ) : visible.map(({ node: candidate, path }) => (
                    <label key={candidate.id} className={cn(
                      "flex cursor-pointer items-start gap-2 border-b px-3 py-2 last:border-b-0 hover:bg-accent",
                      candidate.id === targetId && "bg-accent font-medium",
                    )}>
                      <input className="mt-1" type="radio" name="reorganize-target" value={candidate.id}
                        checked={candidate.id === targetId} onChange={() => setTargetId(candidate.id)} />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate" title={candidate.title}>{candidate.title}</span>
                        <span className="block truncate text-caption text-muted-foreground">
                          {[...path, t(($) => $.tree.status[candidate.status as keyof typeof $.tree.status], { defaultValue: candidate.status })].join(" › ")}
                        </span>
                      </span>
                    </label>
                  ))}
                </div>
                {excludedCount > 0 && (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.tree.reorganize.excluded, { count: excludedCount })}
                  </p>
                )}
                {choices.excluded.no_issue > 0 && (
                  <p className="text-caption text-muted-foreground">
                    {t(($) => $.tree.reorganize.excluded_no_issue, { count: choices.excluded.no_issue })}
                  </p>
                )}
              </div>
              {reorganize.isError && (
                <p role="alert" className="text-destructive [overflow-wrap:anywhere]">
                  {reason ? t(($) => $.tree.reorganize.rejected, { reason }) : t(($) => $.tree.reorganize.error)}
                </p>
              )}
            </div>
            <DialogFooter className="shrink-0">
              <Button type="button" variant="outline" onClick={onClose}>{t(($) => $.tree.reorganize.cancel)}</Button>
              <Button type="submit" disabled={!target}>{t(($) => $.tree.reorganize.review)}</Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
