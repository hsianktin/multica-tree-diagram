"use client";

import { CheckCircle2, Circle, CircleAlert, ChevronDown, Flag, Link2, Plus, Unlink } from "lucide-react";
import { useId, useRef, useState } from "react";
import { toast } from "sonner";
import type { IssueProgressTarget } from "@multica/core/api/schemas";
import { useQuery } from "@tanstack/react-query";
import { useWorkspacePaths } from "@multica/core/paths";
import { usePublishIssueProgressMilestone, useSetIssueProgressFollow } from "@multica/core/projects/mutations";
import { issueProgressOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { useT, useTimeAgo } from "../../i18n";
import { AppLink } from "../../navigation";
import { IssuePickerModal } from "../../modals/issue-picker-modal";

interface ProgressProps {
  wsId: string;
  target: IssueProgressTarget;
}

interface PickerProps extends ProgressProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

export function IssueProgressPicker({ wsId, target, open, onOpenChange }: PickerProps) {
  const { t } = useT("projects");
  const progress = useQuery({ ...issueProgressOptions(wsId, target), enabled: open });
  const follow = useSetIssueProgressFollow(wsId, target);
  const link = (sourceId: string) => {
    follow.mutate({ sourceId, follow: true }, {
      onError: () => toast.error(t(($) => $.tree.progress.follow_error)),
    });
  };

  if (!open) return null;
  const candidates = progress.data?.candidates.filter((c) => !c.following && c.issue_id !== target.issueId) ?? [];
  return (
    <IssuePickerModal
      open={open}
      onOpenChange={onOpenChange}
      title={t(($) => target.nodeId ? $.tree.progress.link_node : $.tree.progress.link_issue)}
      description={t(($) => $.tree.progress.shared_hint)}
      scope={{
        candidates,
        notice: progress.isPending ? t(($) => $.tree.progress.loading)
          : progress.isError ? t(($) => $.tree.progress.load_error)
            : !candidates.length ? t(($) => $.tree.progress.no_sources) : undefined,
        localOnly: !!target.nodeId,
        placeholder: t(($) => target.nodeId ? $.tree.progress.search_nodes : $.tree.progress.search_issues),
        onSelectId: link,
      }}
      onSelect={(issue) => link(issue.id)}
    />
  );
}

export function IssueProgress({ wsId, target }: ProgressProps) {
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  const timeAgo = useTimeAgo();
  const [open, setOpen] = useState(false);
  const addRef = useRef<HTMLButtonElement>(null);
  const progress = useQuery(issueProgressOptions(wsId, target));
  const follow = useSetIssueProgressFollow(wsId, target);
  const linkLabel = t(($) => target.nodeId ? $.tree.progress.link_node : $.tree.progress.link_issue);

  if (progress.isPending) return <p className="text-muted-foreground">{t(($) => $.tree.progress.loading)}</p>;
  if (progress.isError) {
    return (
      <div className="space-y-2">
        <p role="alert">{t(($) => $.tree.progress.load_error)}</p>
        <Button variant="outline" onClick={() => void progress.refetch()}>{t(($) => $.tree.retry)}</Button>
      </div>
    );
  }

  const { candidates, updates } = progress.data;
  const linked = candidates.filter((source) => source.following);
  function unlink(sourceId: string, title: string) {
    follow.mutate({ sourceId, follow: false }, {
      onSuccess: () => {
        requestAnimationFrame(() => addRef.current?.focus({ preventScroll: true }));
        toast(t(($) => $.tree.progress.disconnected, { title }), {
          action: {
            label: t(($) => $.tree.progress.undo),
            onClick: () => follow.mutate({ sourceId, follow: true }),
          },
        });
      },
    });
  }

  return (
    <section aria-label={t(($) => $.tree.progress.issue_dialog)} className="min-w-0 text-body">
      <div className="flex items-center justify-between gap-2">
        {!!linked.length && <h3 className="font-medium">{t(($) => $.tree.progress.issue_dialog)}</h3>}
        <Button ref={addRef} variant="ghost" size={linked.length ? "icon-sm" : "sm"}
          className={linked.length ? "size-10 text-muted-foreground" : "-ml-2 h-10 text-muted-foreground"}
          disabled={follow.isPending} aria-label={linkLabel} title={linkLabel}
          onClick={() => setOpen(true)}>
          {linked.length ? <Plus aria-hidden /> : <><Link2 aria-hidden />{linkLabel}</>}
        </Button>
      </div>
      <IssueProgressPicker wsId={wsId} target={target} open={open} onOpenChange={setOpen} />
      {linked.length > 0 && (
        <ul className="divide-y divide-surface-border">
          {linked.map((source) => {
            // The progress feed is ordered by occurred_at descending.
            const update = updates.find((item) => item.issue_id === source.issue_id);
            const anchor = update ? `#${update.source_type === "comment" ? "comment" : "activity"}-${update.id}` : "";
            const name = update
              ? t(($) => !target.nodeId && update.kind === "done" ? $.tree.progress.issue_done
                : !target.nodeId && update.kind === "blocked" ? $.tree.progress.issue_blocked
                  : $.tree.progress[update.kind], { title: source.title })
              : source.title;
            const Icon = !update ? Circle : update.kind === "done" ? CheckCircle2 : update.kind === "blocked" ? CircleAlert : Flag;
            return (
              <li key={source.id} className="flex min-w-0 items-center gap-1">
                <AppLink href={paths.issueDetail(source.issue_id) + anchor} aria-label={name} title={name}
                  className="flex min-h-10 min-w-0 flex-1 items-center gap-2 hover:text-info">
                  <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
                  <span className="min-w-0 flex-1 truncate">{source.title}</span>
                  <span className="shrink-0 text-caption text-muted-foreground">
                    {update ? <time dateTime={update.occurred_at}>{timeAgo(update.occurred_at)}</time> : <span className="sr-only">{t(($) => $.tree.progress.no_recent)}</span>}
                  </span>
                </AppLink>
                <Button variant="ghost" size="icon-sm" className="size-10 text-muted-foreground"
                  aria-label={t(($) => $.tree.progress.unlink, { title: source.title })}
                  title={t(($) => $.tree.progress.unlink, { title: source.title })}
                  disabled={follow.isPending} onClick={() => unlink(source.id, source.title)}>
                  <Unlink aria-hidden />
                </Button>
              </li>
            );
          })}
        </ul>
      )}
      {follow.isError && <p role="alert">{t(($) => $.tree.progress.follow_error)}</p>}
      {target.nodeId && <NodeMilestone wsId={wsId} target={target} />}
    </section>
  );
}

function NodeMilestone({ wsId, target }: ProgressProps) {
  const { t } = useT("projects");
  const inputId = useId();
  const [commentLink, setCommentLink] = useState("");
  const milestone = usePublishIssueProgressMilestone(wsId, target);
  const commentId = /#comment-([a-f\d]{8}(?:-[a-f\d]{4}){3}-[a-f\d]{12})$/i.exec(commentLink.trim())?.[1];
  return (
    <details className="group py-1">
      <summary className="flex cursor-pointer list-none items-center gap-2 py-3 font-medium">
        <Flag aria-hidden className="size-4 text-muted-foreground" />
        {t(($) => $.tree.progress.publish)}
        <ChevronDown aria-hidden className="ml-auto size-4 text-muted-foreground group-open:rotate-180" />
      </summary>
      <form className="space-y-2 pb-3" onSubmit={(event) => {
        event.preventDefault();
        if (commentId) milestone.mutate(commentId, { onSuccess: () => setCommentLink("") });
      }}>
        <label htmlFor={inputId} className="block font-semibold">{t(($) => $.tree.progress.comment_link)}</label>
        <Input id={inputId} value={commentLink} onChange={(event) => setCommentLink(event.target.value)}
          aria-describedby={`${inputId}-hint`} autoComplete="off" />
        <p id={`${inputId}-hint`} className="text-caption text-muted-foreground">{t(($) => $.tree.progress.milestone_hint)}</p>
        <Button type="submit" variant="outline" size="sm" disabled={!commentId || milestone.isPending}>
          {t(($) => $.tree.progress.publish)}
        </Button>
        {milestone.isSuccess && <p role="status">{t(($) => $.tree.progress.published)}</p>}
        {milestone.isError && <p role="alert">{t(($) => $.tree.progress.publish_error)}</p>}
      </form>
    </details>
  );
}
