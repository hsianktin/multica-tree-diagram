"use client";

import { useId, useState } from "react";
import { ApiError } from "@multica/core/api";
import type { PropositionProofInput, PropositionTree } from "@multica/core/api/schemas";
import { useSavePropositionProof } from "@multica/core/projects/mutations";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";

const kinds = ["claim", "assumption", "manuscript", "audit"] as const;
const deliveries = ["todo", "running", "done"] as const;
const reviews = ["unchecked", "gap", "checked"] as const;
const selectClass = "w-full rounded-md border bg-background px-2 py-1 text-body";
const initialInput: PropositionProofInput = {
  kind: "claim", arguments: [], is_assumed: false, refutation: "", delivery: "",
};

export function ProjectNodeProof({ node, tree, onOpenNode }: {
  node: PropositionTree["nodes"][number];
  tree: PropositionTree;
  onOpenNode?: (id: string) => void;
}) {
  const { t } = useT("projects");
  const { t: common } = useT("common");
  const headingId = useId();
  const save = useSavePropositionProof(node.workspace_id, node.project_id);
  const record = tree.proofs?.[node.id];
  const [draft, setDraft] = useState<{ input: PropositionProofInput; revision: number }>();
  // An older server omits proofs. An empty map means the editor is available.
  if (!tree.proofs) return null;

  const nodes = new Map(tree.nodes.map((item) => [item.id, item]));
  const retiredTitles = new Map(tree.redirects?.map((redirect) => [redirect.node_id, redirect.title]));
  const title = (id: string) => nodes.get(id)?.title ?? retiredTitles.get(id) ?? id;
  const nodeList = (ids: string[]) => (
    <ul className="space-y-1">
      {ids.map((id) => (
        <li key={id} className="break-words">
          {onOpenNode && nodes.has(id) ? (
            <button type="button" className="text-left text-primary underline underline-offset-2" onClick={() => onOpenNode(id)}>
              {title(id)}
            </button>
          ) : title(id)}
        </li>
      ))}
    </ul>
  );
  const input = draft?.input;
  const isActivity = input?.kind === "manuscript" || input?.kind === "audit";
  const change = (patch: Partial<PropositionProofInput>) =>
    setDraft((current) => current && { ...current, input: { ...current.input, ...patch } });
  const setArgument = (index: number, patch: Partial<PropositionProofInput["arguments"][number]>) =>
    change({ arguments: input?.arguments.map((argument, i) => i === index ? { ...argument, ...patch } : argument) });

  return (
    <section aria-labelledby={headingId} className="my-4 space-y-3 border-t pt-3">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 id={headingId} className="font-medium">{t(($) => $.tree.proof.label)}</h3>
        {!draft && (
          <Button size="sm" variant="outline" onClick={() => {
            save.reset();
            setDraft({ input: record?.input ?? initialInput, revision: record?.revision ?? 0 });
          }}>
            {t(($) => $.tree.proof.configure)}
          </Button>
        )}
      </div>
      {record && (
        <div className="space-y-2 text-body">
          <p>{t(($) => $.tree.proof[record.input.kind])} · {t(($) => $.tree.proof[record.status])}</p>
          {record.input.refutation && <div className="whitespace-pre-wrap break-words">
            <p className="font-medium">{t(($) => $.tree.proof.refutation)}</p>
            <p>{record.input.refutation}</p>
          </div>}
          {record.input.arguments.length > 0 && (
            <ol className="space-y-2">
              {record.input.arguments.map((argument, index) => {
                const path = record.arguments[index];
                return (
                  <li key={index} className="space-y-1 rounded-md bg-muted/40 p-2">
                    <p className="break-words font-medium">{argument.title || t(($) => $.tree.proof.argument, { number: index + 1 })}</p>
                    <p className="text-muted-foreground">
                      {t(($) => $.tree.proof[argument.review === "checked" ? "checked_review" : argument.review])}
                      {path?.is_valid && ` · ${t(($) => $.tree.proof.valid)}`}
                    </p>
                    {path && path.conditions.length > 0 && (
                      <p>{t(($) => $.tree.proof.conditional_on, { conditions: path.conditions.map(title).join(", ") })}</p>
                    )}
                    {argument.premise_ids.length > 0 && nodeList(argument.premise_ids)}
                    {path && path.missing.length > 0 && (
                      <div className="text-destructive">
                        <p>{t(($) => $.tree.proof.missing)}</p>
                        {nodeList(path.missing)}
                      </div>
                    )}
                  </li>
                );
              })}
            </ol>
          )}
        </div>
      )}
      {draft && input && (
        <form className="space-y-3" onSubmit={(event) => {
          event.preventDefault();
          save.mutate({ nodeId: node.id, baseRevision: draft.revision, input }, { onSuccess: () => setDraft(undefined) });
        }}>
          <fieldset className="space-y-3" disabled={save.isPending}>
            <label className="block space-y-1">
              <span>{t(($) => $.tree.proof.kind)}</span>
              <select className={selectClass} value={input.kind} onChange={(event) => {
                const kind = kinds.find((candidate) => candidate === event.currentTarget.value);
                if (!kind) return;
                if (kind === "manuscript" || kind === "audit") {
                  change({ kind, delivery: input.delivery || "todo", arguments: [], refutation: "", is_assumed: false });
                } else {
                  change({ kind, delivery: "", is_assumed: kind === "assumption" && input.is_assumed });
                }
              }}>
                {kinds.map((kind) => <option key={kind} value={kind}>{t(($) => $.tree.proof[kind])}</option>)}
              </select>
            </label>
            {isActivity ? (
              <label className="block space-y-1">
                <span>{t(($) => $.tree.proof.delivery)}</span>
                <select className={selectClass} value={input.delivery} onChange={(event) => {
                  const delivery = deliveries.find((value) => value === event.currentTarget.value);
                  if (delivery) change({ delivery });
                }}>
                  {deliveries.map((value) => <option key={value} value={value}>{t(($) => $.tree.proof[value])}</option>)}
                </select>
              </label>
            ) : (
              <>
                {input.kind === "assumption" && (
                  <label className="flex items-center gap-2">
                    <input type="checkbox" checked={input.is_assumed} onChange={(event) => change({ is_assumed: event.currentTarget.checked })} />
                    {t(($) => $.tree.proof.assumed_input)}
                  </label>
                )}
                {input.arguments.map((argument, index) => (
                  <fieldset key={index} className="space-y-2 rounded-md border p-2">
                    <legend>{t(($) => $.tree.proof.argument, { number: index + 1 })}</legend>
                    <Input aria-label={t(($) => $.tree.proof.argument_title)} placeholder={t(($) => $.tree.proof.argument_title)}
                      maxLength={128} value={argument.title} onChange={(event) => setArgument(index, { title: event.currentTarget.value })} />
                    <label className="block space-y-1">
                      <span>{t(($) => $.tree.proof.review)}</span>
                      <select className={selectClass} value={argument.review} onChange={(event) => {
                        const review = reviews.find((value) => value === event.currentTarget.value);
                        if (review) setArgument(index, { review });
                      }}>
                        {reviews.map((value) => (
                          <option key={value} value={value}>{t(($) => $.tree.proof[value === "checked" ? "checked_review" : value])}</option>
                        ))}
                      </select>
                    </label>
                    <select aria-label={t(($) => $.tree.proof.premises)} className={selectClass} value=""
                      disabled={argument.premise_ids.length >= 128}
                      onChange={(event) => setArgument(index, { premise_ids: [...argument.premise_ids, event.currentTarget.value], review: "unchecked" })}>
                      <option value="" disabled>{t(($) => $.tree.proof.premises)}</option>
                      {tree.nodes.filter((candidate) => candidate.id !== node.id && !argument.premise_ids.includes(candidate.id)).map((candidate) => (
                        <option key={candidate.id} value={candidate.id}>{candidate.title}</option>
                      ))}
                    </select>
                    <ul className="space-y-1">
                      {argument.premise_ids.map((id) => (
                        <li key={id} className="flex items-center justify-between gap-1">
                          <span className="min-w-0 break-words">{title(id)}</span>
                          <Button type="button" size="sm" variant="ghost" aria-label={`${t(($) => $.tree.proof.remove_premise)} ${title(id)}`}
                            onClick={() => setArgument(index, { premise_ids: argument.premise_ids.filter((value) => value !== id), review: "unchecked" })}>
                            {t(($) => $.tree.proof.remove_premise)}
                          </Button>
                        </li>
                      ))}
                    </ul>
                    <Button type="button" size="sm" variant="ghost" onClick={() =>
                      change({ arguments: input.arguments.filter((_, i) => i !== index) })}>
                      {t(($) => $.tree.proof.remove_argument)}
                    </Button>
                  </fieldset>
                ))}
                <Button type="button" size="sm" variant="outline" disabled={input.arguments.length >= 32}
                  onClick={() => change({ arguments: [...input.arguments, { title: "", premise_ids: [], review: "unchecked" }] })}>
                  {t(($) => $.tree.proof.add_argument)}
                </Button>
                <label className="block space-y-1">
                  <span>{t(($) => $.tree.proof.refutation)}</span>
                  <Textarea maxLength={2048} value={input.refutation} onChange={(event) => change({ refutation: event.currentTarget.value })} />
                </label>
              </>
            )}
            <div className="flex justify-end gap-2">
              <Button type="button" size="sm" variant="ghost" onClick={() => setDraft(undefined)}>{common(($) => $.cancel)}</Button>
              <Button type="submit" size="sm">{common(($) => $.save)}</Button>
            </div>
          </fieldset>
          {save.isError && (
            <p role="alert" className="text-destructive">
              {save.error instanceof ApiError && save.error.status === 409 && draft.revision !== (record?.revision ?? 0)
                ? t(($) => $.tree.proof.conflict) : t(($) => $.tree.proof.save_error)}
            </p>
          )}
        </form>
      )}
    </section>
  );
}
