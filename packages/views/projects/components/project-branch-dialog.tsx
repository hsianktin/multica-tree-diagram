"use client";

import { useState } from "react";
import type { PropositionTree } from "@multica/core/api/schemas";
import { useCreatePropositionNode } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { branchRelations } from "../../issues/components/proposition-graph-model";

export function ProjectBranchDialog({ wsId, projectId, parent, onClose, onCreated }: {
  wsId: string;
  projectId: string;
  parent?: PropositionTree["nodes"][number];
  onClose: () => void;
  onCreated?: (id: string) => void;
}) {
  const { t } = useT("projects");
  const create = useCreatePropositionNode(wsId, projectId);
  const [title, setTitle] = useState("");
  const [summary, setSummary] = useState("");
  const relations = parent ? branchRelations(parent) : [];
  const [relationType, setRelationType] = useState(relations[0]);
  const encoder = new TextEncoder();
  const invalidInput = encoder.encode(title.trim()).length > 512 || encoder.encode(summary).length > 32 * 1024 ||
    title.includes("\0") || summary.includes("\0");
  const invalid = invalidInput || (parent && (!relationType || !relations.includes(relationType)));

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !create.isPending) onClose(); }}>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-md" showCloseButton={false}>
        <DialogHeader>
          <DialogTitle>{parent ? t(($) => $.tree.branch.title) : t(($) => $.tree.root.create)}</DialogTitle>
          <DialogDescription className="[overflow-wrap:anywhere]">
            {parent ? t(($) => $.tree.branch.parent, { title: parent.title }) : t(($) => $.tree.root.description)}
          </DialogDescription>
          {parent && <p className="text-caption text-muted-foreground">{t(($) => $.tree.branch.verdict_guidance)}</p>}
        </DialogHeader>
        <form className="space-y-4" onSubmit={(event) => {
          event.preventDefault();
          if (invalid || !title.trim() || create.isPending || (parent && !relationType)) return;
          const input = { title: title.trim(), summary };
          create.mutate(parent && relationType ? { ...input, parentId: parent.id, relationType } : input, {
            onSuccess: (result) => {
              onCreated?.(result.node.id);
              onClose();
            },
          });
        }}>
          <label className="block space-y-1">
            <span>{parent ? t(($) => $.tree.branch.name) : t(($) => $.tree.root.name)}</span>
            <Input value={title} onChange={(event) => setTitle(event.target.value)} required disabled={create.isPending} />
          </label>
          {parent && <fieldset className="space-y-2" disabled={create.isPending}>
            <legend className="mb-1">{t(($) => $.tree.branch.relation)}</legend>
            {relations.map((relation) => (
              <Label key={relation} className="flex items-start gap-2 rounded-md border px-3 py-2">
                <input className="mt-0.5" type="radio" name="relation" value={relation}
                  checked={relationType === relation} onChange={() => setRelationType(relation)} />
                <span className="space-y-0.5">
                  <span className="block">{relation}</span>
                  <span className="block text-caption font-normal text-muted-foreground">
                    {relations.length === 1 ? t(($) => $.tree.branch.follow_up) : t(($) => $.tree.branch.relations[relation])}
                  </span>
                </span>
              </Label>
            ))}
          </fieldset>}
          <label className="block space-y-1">
            <span>{t(($) => $.tree.branch.constraints)}</span>
            <Textarea rows={2} value={summary} onChange={(event) => setSummary(event.target.value)} disabled={create.isPending} />
          </label>
          {invalidInput && <p role="alert" className="text-destructive">{t(($) => $.tree.branch.invalid)}</p>}
          {parent && relations.length === 0 && <p role="alert" className="text-destructive">{t(($) => $.tree.branch.closed)}</p>}
          {create.isError && <p role="alert" className="text-destructive">{parent ? t(($) => $.tree.branch.error) : t(($) => $.tree.root.error)}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={create.isPending} onClick={onClose}>
              {t(($) => $.tree.branch.cancel)}
            </Button>
            <Button type="submit" disabled={!title.trim() || invalid || create.isPending}>
              {create.isPending ? t(($) => $.tree.branch.creating) : parent ? t(($) => $.tree.branch.create) : t(($) => $.tree.root.create)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
