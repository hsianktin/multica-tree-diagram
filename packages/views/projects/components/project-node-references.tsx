"use client";

import { useId, useState } from "react";
import type { PropositionTree } from "@multica/core/api/schemas";
import { useEditPropositionReference } from "@multica/core/projects/mutations";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { X } from "lucide-react";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { treeNodeHref } from "./tree-node-link";

export function ProjectNodeReferences({ node, tree, onOpenNode }: {
  node: PropositionTree["nodes"][number];
  tree: PropositionTree;
  onOpenNode?: (id: string) => void;
}) {
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  const selectId = useId();
  const [targetId, setTargetId] = useState("");
  const edit = useEditPropositionReference(node.workspace_id, node.project_id);
  const outgoing = new Set<string>();
  const incoming = new Set<string>();
  for (const edge of tree.references ?? []) {
    if (edge.source_node_id === node.id) outgoing.add(edge.target_node_id);
    if (edge.target_node_id === node.id) incoming.add(edge.source_node_id);
  }
  const candidates = tree.nodes.filter((other) => other.id !== node.id && !outgoing.has(other.id));
  const mutate = (id: string, remove: boolean) => edit.mutate({ sourceId: node.id, targetId: id, remove }, {
    onSuccess: () => { if (!remove) setTargetId(""); },
  });

  return (
    <section className="mt-4 space-y-3 border-t pt-3" aria-label={t(($) => $.tree.references.label)}>
      <h3 className="font-medium">{t(($) => $.tree.references.label)}</h3>
      {([["outgoing", outgoing], ["incoming", incoming]] as const).map(([direction, ids]) => (
        <div key={direction}>
          <h4 className="text-caption text-muted-foreground">{t(($) => $.tree.references[direction])}</h4>
          {ids.size === 0 ? <p className="text-caption text-muted-foreground">—</p> : (
            <ul className="space-y-1">
              {tree.nodes.filter((other) => ids.has(other.id)).map((other) => (
                <li key={other.id} className="flex flex-wrap items-center gap-2">
                  <AppLink className="min-w-0 break-words underline"
                    href={treeNodeHref(paths.projectDetail(node.project_id), other.id)}
                    onClick={(event) => {
                      if (!onOpenNode || event.button !== 0 || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey) return;
                      event.preventDefault();
                      onOpenNode(other.id);
                    }}>
                    {other.title}
                  </AppLink>
                  {other.issue_id && (
                    <AppLink className="text-caption text-muted-foreground underline" href={paths.issueDetail(other.issue_id)}>
                      {tree.issue_activity?.find((issue) => issue.issue_id === other.issue_id)?.identifier ?? t(($) => $.tree.inspector.open_issue)}
                    </AppLink>
                  )}
                  {direction === "outgoing" && (
                    <Button size="icon-sm" variant="ghost" disabled={edit.isPending}
                      aria-label={t(($) => $.tree.references.remove, { title: other.title })}
                      onClick={() => mutate(other.id, true)}>
                      <X />
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      ))}
      <label htmlFor={selectId} className="sr-only">{t(($) => $.tree.references.pick)}</label>
      <div className="flex flex-wrap items-center gap-2">
        <select id={selectId} className="min-h-9 min-w-0 flex-1 rounded-md border bg-background px-2"
          disabled={edit.isPending || !candidates.length}
          value={candidates.some((other) => other.id === targetId) ? targetId : ""}
          onChange={(event) => setTargetId(event.target.value)}>
          <option value="">{t(($) => $.tree.references.pick)}</option>
          {candidates.map((other) => <option key={other.id} value={other.id}>{other.title}</option>)}
        </select>
        <Button size="sm" variant="outline"
          disabled={edit.isPending || !candidates.some((other) => other.id === targetId)}
          onClick={() => mutate(targetId, false)}>
          {t(($) => $.tree.references.add)}
        </Button>
      </div>
      {edit.isError && <p role="alert" className="text-destructive">{t(($) => $.tree.references.failed)}</p>}
    </section>
  );
}
