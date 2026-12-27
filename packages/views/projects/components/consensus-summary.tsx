"use client";

import { useCallback, useMemo, useRef, useState } from "react";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, ApiError } from "@multica/core/api";
import type { ConsensusEntity, ProjectConsensus } from "@multica/core/api/schemas";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectKeys } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { RichContent } from "../../rich-content";
import { consensusSummaryMarkdown, type buildConsensusWikilinks } from "./consensus-wikilinks";

interface Props {
  entity: ConsensusEntity;
  entities: ConsensusEntity[];
  links: ReturnType<typeof buildConsensusWikilinks>["links"];
}

export function ConsensusSummary({ entity, entities, links }: Props) {
  const { t } = useT("projects");
  const { t: common } = useT("common");
  const { workspace_id: wsId, project_id: projectId } = entity;
  const projectPath = useWorkspacePaths().projectDetail(projectId);
  const href = useCallback((id: string) => projectPath + "?view=consensus&entity=" + encodeURIComponent(id), [projectPath]);
  const incoming = new Set(links.filter(({ to }) => to === entity.id).map(({ from }) => from));
  const backlinks = entities.filter((item) => incoming.has(item.id));
  const [draft, setDraft] = useState<{ text: string; base: string } | null>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const client = useQueryClient();
  const queryKey = projectKeys.consensus(wsId, projectId);
  const save = useMutation({
    mutationFn: ({ text, base }: NonNullable<typeof draft>) =>
      api.updateConsensusSummary(wsId, projectId, entity.id, text, base),
    onSuccess: (saved, { base }) => {
      client.setQueryData<ProjectConsensus>(queryKey, (graph) => graph && ({
        ...graph,
        entities: graph.entities.map((item) => item.id === saved.id && item.updated_at === base ? saved : item),
      }));
      setDraft(null);
    },
    onSettled: () => client.invalidateQueries({ queryKey, exact: true }),
  });
  const invalid = draft && (new TextEncoder().encode(draft.text).length > 32 * 1024 || draft.text.includes("\0"));
  const conflict = draft && (draft.base !== entity.updated_at || (save.error instanceof ApiError && save.error.status === 409));
  const markdown = useMemo(() => consensusSummaryMarkdown(entity, entities, href, {
    missing: t(($) => $.consensus.missing_target),
    ambiguous: t(($) => $.consensus.ambiguous_target),
  }), [entity, entities, href, t]);

  return (
    <section className="min-w-0 space-y-2 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-1">
        <h3 className="mr-auto text-body font-medium">{t(($) => $.consensus.summary)}</h3>
        {draft ? (
          <>
            <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => setDraft(null)}>
              {common(($) => $.cancel)}
            </Button>
            <Button size="sm" disabled={save.isPending || invalid || conflict || draft.text === entity.summary}
              onClick={() => save.mutate(draft)}>{common(($) => $.save)}</Button>
          </>
        ) : (
          <Button size="sm" variant="outline" onClick={() => {
            save.reset();
            setDraft({ text: entity.summary, base: entity.updated_at });
          }}>{t(($) => $.home.edit)}</Button>
        )}
      </div>
      {draft ? (
        <>
          <Textarea ref={input} autoFocus aria-label={t(($) => $.consensus.summary)}
            className="min-h-44 font-mono text-body" value={draft.text} disabled={save.isPending}
            onChange={(event) => setDraft({ ...draft, text: event.currentTarget.value })} />
          <select className="w-full rounded-md border bg-background p-2 text-body"
            aria-label={t(($) => $.consensus.insert_link)} value="" disabled={save.isPending || entities.length < 2}
            onChange={(event) => {
              const field = input.current;
              if (!field || !event.target.value) return;
              field.setRangeText("[[id:" + event.target.value + "]]", field.selectionStart, field.selectionEnd, "end");
              setDraft({ ...draft, text: field.value });
              field.focus();
            }}>
            <option value="" disabled>{t(($) => $.consensus.insert_link)}</option>
            {entities.filter((item) => item.id !== entity.id).map((item) => (
              <option key={item.id} value={item.id}>{item.title} · {item.id}</option>
            ))}
          </select>
          <p className="text-caption text-muted-foreground">{t(($) => $.consensus.link_hint)}</p>
          {(invalid || conflict || save.isError) && (
            <p role="alert" className="text-caption text-destructive">
              {invalid ? t(($) => $.tree.inspector.invalid_summary) : conflict ? t(($) => $.tree.inspector.conflict) : t(($) => $.tree.inspector.save_error)}
            </p>
          )}
        </>
      ) : <RichContent density="compact" content={markdown} />}
      <h3 className="pt-2 text-body font-medium">{t(($) => $.consensus.backlinks)}</h3>
      {backlinks.length ? (
        <ul className="space-y-1">
          {backlinks.map((item) => (
            <li key={item.id}><AppLink className="text-body text-primary underline" href={href(item.id)}>{item.title}</AppLink></li>
          ))}
        </ul>
      ) : <p className="text-body text-muted-foreground">{t(($) => $.consensus.no_backlinks)}</p>}
    </section>
  );
}
