"use client";

import { useState } from "react";
import { useUpdatePropositionSummary } from "@multica/core/projects/mutations";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { RichContent } from "../../rich-content";
import { useQuery } from "@tanstack/react-query";
import { ApiError } from "@multica/core/api";
import type { AgentWaitingEvent, NodeMessage, PropositionTree } from "@multica/core/api/schemas";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectConsensusOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { ConversationWait } from "../../common/agent-waiting-events";
import type { NodeWork } from "../../issues/components/proposition-graph-model";
import { Link2 } from "lucide-react";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { AppLink, useNavigation } from "../../navigation";

export type SummaryDraft = { base: string; text: string };

export function CopyNodeLinkButton({ href }: { href: string }) {
  const { t } = useT("projects");
  const router = useNavigation();
  const label = t(($) => $.tree.conversation.copy_node_link);
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-sm"
      aria-label={label}
      title={label}
      onClick={async () => {
        const copied = await copyText(router.getShareableUrl(href));
        if (copied) toast.success(t(($) => $.detail.toast_link_copied));
        else toast.error(t(($) => $.tree.conversation.copy_node_link_failed));
      }}
    >
      <Link2 />
    </Button>
  );
}

export function ProjectNodeOverview({ node, workStatus, workState, resourceWaits, hasProof, draft, onDraft }: {
  hasProof?: boolean;
  workStatus?: NodeWork["status"];
  /** See buildNodeStates. */
  workState?: string;
  resourceWaits?: AgentWaitingEvent[];
  node: PropositionTree["nodes"][number];
  draft?: SummaryDraft;
  onDraft: (value?: SummaryDraft) => void;
}) {
  const save = useUpdatePropositionSummary(node.workspace_id, node.project_id);
  const [preview, setPreview] = useState(false);
  const { t: common } = useT("common");
  const invalid = draft && (new TextEncoder().encode(draft.text).length > 32 * 1024 || draft.text.includes("\0"));
  const conflict = draft && (draft.base !== node.summary && draft.text !== node.summary ||
    save.error instanceof ApiError && save.error.status === 409);
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  const { t: issueT } = useT("issues");
  const status = node.status;
  const concluded = status === "proved" || status === "refuted";
  const { t: chatT } = useT("chat");
  const statusLabel = workState === "resource_waiting" ? chatT(($) => $.resource_wait.title)
    : workState === "queued" ? chatT(($) => $.resource_wait.queued)
    : workState === "unknown" ? chatT(($) => $.resource_wait.unknown)
    : workState === "running" && !concluded ? t(($) => $.tree.status.running)
    : workState === "idle" ? t(($) => $.tree.conversation.idle)
    : workState === "review" ? issueT(($) => $.status.in_review)
    : workState === "blocked" ? issueT(($) => $.status.blocked)
    : status === "pending" || status === "running" || status === "proved" ||
    status === "refuted" || status === "pruned" ? t(($) => $.tree.status[status]) : status;

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center gap-1">
        <span className="mr-auto font-medium">{t(($) => $.tree.inspector.summary)}</span>
        {draft ? (
          <>
            <Button size="sm" variant="ghost" onClick={() => setPreview(!preview)}>
              {preview ? t(($) => $.home.edit) : t(($) => $.tree.inspector.preview)}
            </Button>
            <Button size="sm" variant="ghost" disabled={save.isPending} onClick={() => onDraft()}>
              {common(($) => $.cancel)}
            </Button>
            <Button size="sm" disabled={save.isPending || invalid || conflict || draft.text === draft.base}
              onClick={() => save.mutate({ nodeId: node.id, summary: draft.text, base: draft.base }, { onSuccess: () => onDraft() })}>
              {common(($) => $.save)}
            </Button>
          </>
        ) : (
          <Button size="sm" variant="outline" onClick={() => {
            save.reset();
            setPreview(false);
            onDraft({ text: node.summary, base: node.summary });
          }}>{t(($) => $.home.edit)}</Button>
        )}
      </div>
      {draft && !preview ? (
        <Textarea aria-label={t(($) => $.tree.inspector.summary)} className="min-h-44 font-mono text-body"
          disabled={save.isPending} value={draft.text} autoFocus
          onChange={(event) => onDraft({ ...draft, text: event.currentTarget.value })} />
      ) : <RichContent content={draft?.text ?? node.summary} />}
      {draft && (invalid || conflict || save.isError) && (
        <p role="alert" className="text-caption text-destructive">
          {invalid ? t(($) => $.tree.inspector.invalid_summary) : conflict ? t(($) => $.tree.inspector.conflict) : t(($) => $.tree.inspector.save_error)}
        </p>
      )}
      {resourceWaits?.map((row) => <ConversationWait key={row.id} row={row} />)}
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-2">
        {!hasProof && (
          <>
            <dt className="text-muted-foreground">{t(($) => $.tree.inspector.status)}</dt>
            <dd>{workStatus && concluded ? issueT(($) => $.status[workStatus]) : statusLabel}</dd>
            {workStatus && concluded ? (
              <>
                <dt className="text-muted-foreground">{t(($) => $.tree.inspector.verdict)}</dt>
                <dd>{statusLabel}</dd>
              </>
            ) : (
              <>
                <dt className="text-muted-foreground">{t(($) => $.tree.inspector.progress)}</dt>
                <dd>{workStatus && node.progress_done >= node.progress_total
                  ? issueT(($) => $.status[workStatus])
                  : <>{concluded ? node.progress_total : node.progress_done} / {node.progress_total}</>}</dd>
              </>
            )}
          </>
        )}
        <dt className="text-muted-foreground">{t(($) => $.tree.branch.relation)}</dt>
        <dd>{node.relation_type}</dd>
        {node.wait_tag && (
          <>
            <dt className="text-muted-foreground">{t(($) => $.tree.inspector.waiting)}</dt>
            <dd className="[overflow-wrap:anywhere]">{node.wait_tag}</dd>
          </>
        )}
      </dl>
      {node.issue_id && (
        <AppLink href={paths.issueDetail(node.issue_id)} className="text-primary underline underline-offset-2">
          {t(($) => $.tree.inspector.open_issue)}
        </AppLink>
      )}
    </div>
  );
}

export function ProjectNodeConsensus({ wsId, projectId, nodeId, onOpenConsensus }: { wsId: string; projectId: string; nodeId: string; onOpenConsensus: (id: string) => void }) {
  const { t } = useT("projects");
  const { data, isPending, isError, error, refetch } = useQuery(projectConsensusOptions(wsId, projectId));

  if (isPending) return <p className="text-muted-foreground">{t(($) => $.tree.inspector.loading_consensus)}</p>;
  if (error instanceof ApiError && error.status === 404) {
    return <p className="text-muted-foreground">{t(($) => $.tree.inspector.consensus_unavailable)}</p>;
  }
  if (isError) {
    return (
      <div role="alert" className="space-y-2">
        <p>{t(($) => $.tree.inspector.consensus_error)}</p>
        <Button size="sm" variant="outline" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button>
      </div>
    );
  }
  const linked = data.entities.filter((record) => record.source_node_id === nodeId || record.cited_node_ids.includes(nodeId));
  if (!linked.length) return <p className="text-muted-foreground">{t(($) => $.tree.inspector.consensus_empty)}</p>;
  return (
    <ul className="space-y-3">
      {linked.map((record) => (
        <li key={record.id} className="space-y-1 rounded-lg bg-muted/40 px-3 py-2 [overflow-wrap:anywhere]">
          <p className="text-caption text-muted-foreground">{record.entity_type} · {record.status}</p>
          <Button variant="link" size="sm" className="h-auto p-0" data-open-consensus-id={record.id} onClick={() => onOpenConsensus(record.id)}>
            {record.title}
          </Button>
          {record.summary && <RichContent content={record.summary} density="compact" />}
        </li>
      ))}
    </ul>
  );
}

export function ProjectNodeLogs({ messages }: { messages: NodeMessage[] }) {
  const { t, i18n } = useT("projects");
  const entries = messages.filter((message) => message.role === "system" ||
    message.tag === "run_reply" || message.synced_to_main);
  if (!entries.length) return <p className="text-muted-foreground">{t(($) => $.tree.inspector.logs_empty)}</p>;

  return (
    <ol className="space-y-3">
      {entries.map((message) => (
        <li key={message.id} className="space-y-1 rounded-lg bg-muted/40 px-3 py-2">
          <p className="text-caption text-muted-foreground">
            <time dateTime={message.created_at}>{new Date(message.created_at).toLocaleString(i18n.language)}</time>
            {message.synced_to_main && <> · {t(($) => $.tree.inspector.synced)}</>}
          </p>
          <RichContent content={message.content} density="compact" />
        </li>
      ))}
    </ol>
  );
}
