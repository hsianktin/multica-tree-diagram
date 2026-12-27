"use client";

import { useId, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, ArrowUpRight, Network } from "lucide-react";
import type { Issue, Project, TimelineEntry } from "@multica/core/types";
import type { PropositionTree, ResearchActivity } from "@multica/core/api/schemas";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectMessagesOptions, projectTreeOptions } from "@multica/core/projects/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { jobPercent } from "../../compute/compute-model";
import { useT } from "../../i18n";
import { useTimelineHistory } from "@multica/core/issues/timeline-history";
import { LoadPreviousBar } from "../../issues/components/load-previous-bar";
import { useLiveIssueTimeline } from "../../issues/hooks/use-issue-timeline";
import { AppLink } from "../../navigation";
import { RichContent } from "../../rich-content";
import { resolveTreeNode, treeNodeHref } from "./tree-node-link";
import { ProjectChatMessages, type ChatIssue } from "./project-chat-messages";

function ContextPanel({ title, href, action, children }: {
  title: string;
  href: string;
  action: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="flex min-h-0 min-w-0 flex-col text-body">
      <div className="flex shrink-0 items-center justify-between gap-2 text-caption">
        <button type="button" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}
          className="group flex min-w-0 items-center gap-1 py-2 font-medium hover:underline">
          <ChevronRight aria-hidden className="size-3.5 shrink-0 group-aria-expanded:rotate-90" />
          <span className="truncate">{title}</span>
        </button>
        <AppLink href={href} title={action} className="flex min-w-0 max-w-[65%] items-center gap-1 text-muted-foreground hover:text-foreground hover:underline">
          <span className="truncate">{action}</span><ArrowUpRight aria-hidden className="size-3.5 shrink-0" />
        </AppLink>
      </div>
      <div id={id} hidden={!open} className="min-h-0 max-h-64 overflow-y-auto overscroll-contain pb-3 [overflow-wrap:anywhere]">
        {open && children}
      </div>
    </div>
  );
}

export function LoadError({ retry }: { retry: () => void }) {
  const { t } = useT("projects");
  return (
    <div role="alert" className="flex items-center gap-2 text-caption">
      {t(($) => $.tree.conversation.context_error)}
      <Button type="button" size="sm" variant="outline" onClick={retry}>{t(($) => $.tree.retry)}</Button>
    </div>
  );
}

type IssueContextProps = { wsId: string; projectId: string; issueId: string };

export function ProjectIssueContext({ manager, primary, activity, ...props }: IssueContextProps & { manager: boolean; primary?: boolean; activity?: ResearchActivity }) {
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  return (
    <div className="px-3 py-1">
      {activity && (
        <div className="mt-1 space-y-1 text-caption">
          <div className="flex items-baseline gap-2">
            <span className="shrink-0 font-medium">{activity.identifier}</span>
            <span className="min-w-0 flex-1 truncate" title={activity.title}>{activity.title}</span>
            <span className="max-w-1/3 truncate text-muted-foreground">{activity.status.replaceAll("_", " ")}</span>
          </div>
          <div className="flex flex-wrap gap-x-3 text-muted-foreground">
            <span>{t(($) => $.tree.conversation.comments)} {activity.comment_count}</span>
            <span title={activity.last_task_id ?? undefined}>
              {t(($) => $.tree.conversation.runs)} {activity.run_count}
              {activity.last_task_status && ` · ${activity.last_task_status.replaceAll("_", " ")}`}
            </span>
            {activity.active_task_ids.length > 0 && (
              <span className="text-info">{t(($) => $.tree.conversation.active)} {activity.active_task_ids.length}</span>
            )}
            <time dateTime={activity.last_activity_at}>{new Date(activity.last_activity_at).toLocaleString()}</time>
          </div>
          {activity.active_jobs.map((job) => {
            const percent = jobPercent(job);
            const progress = job.progress;
            return (
              <AppLink key={job.id} href={paths.computeJob(job.id)} className="block truncate text-info hover:underline" title={job.id}>
                {t(($) => $.tree.conversation.compute)} · {job.workload} · {job.status} · {job.id.slice(0, 8)}
                {percent !== undefined && ` · ${Math.round(percent)}%`}
                {progress?.unit && ` · ${progress.done} ${progress.unit}`}
                {progress?.message && ` · ${progress.message}`}
              </AppLink>
            );
          })}
        </div>
      )}
      {primary ? (
        <AppLink href={paths.issueDetail(props.issueId)} className="flex items-center gap-1 py-2 text-caption text-muted-foreground hover:underline">
          {manager ? t(($) => $.manager.open_log) : t(($) => $.tree.inspector.open_issue)}
          <ArrowUpRight aria-hidden className="size-3.5" />
        </AppLink>
      ) : (
        <ContextPanel key={props.issueId}
          title={manager ? t(($) => $.tree.conversation.manager_log) : t(($) => $.tree.conversation.issue_context)}
          href={paths.issueDetail(props.issueId)}
          action={manager ? t(($) => $.manager.open_log) : t(($) => $.tree.inspector.open_issue)}>
          <IssueContextBody {...props} />
        </ContextPanel>
      )}
    </div>
  );
}

function IssueContextBody({ wsId, projectId, issueId }: IssueContextProps) {
  const { t } = useT("common");
  const { data: issue, isPending, refetch } = useQuery(issueDetailOptions(wsId, issueId));
  if (isPending) return <p>{t(($) => $.loading)}</p>;
  if (issue?.id !== issueId || issue.workspace_id !== wsId || issue.project_id !== projectId) {
    return <LoadError retry={() => void refetch()} />;
  }
  return (
    <>
      <p className="mb-1 font-medium">{issue.identifier} · {issue.title}</p>
      {issue.description && <RichContent content={issue.description} density="compact" />}
      <IssueComments issueId={issueId} />
    </>
  );
}

function IssueComments({ issueId }: { issueId: string }) {
  const { t, i18n } = useT("projects");
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const { data, isPending, refetch } = useLiveIssueTimeline(issueId);
  const { hasPrevious, previousStatus, loadPrevious } = useTimelineHistory(issueId);
  const [limit, setLimit] = useState(5);
  if (isPending) return <p>{t(($) => $.tree.conversation.loading)}</p>;
  if (!data) return <LoadError retry={() => void refetch()} />;
  const comments = data.filter((entry) => entry.type === "comment");
  return (
    <>
      <h3 className="mt-3 font-medium">{t(($) => $.tree.conversation.comments)} ({comments.length}{hasPrevious && "+"})</h3>
      <ol className="divide-y">
        {comments.slice(-limit).reverse().map((comment) => (
          <li key={comment.id} className="py-2">
            <AppLink href={`${paths.issueDetail(issueId)}#comment-${comment.id}`}
              className="mb-1 block text-caption text-muted-foreground hover:underline">
              {getActorName(comment.actor_type, comment.actor_id)} · {new Date(comment.created_at).toLocaleString(i18n.language)}
            </AppLink>
            <RichContent content={comment.content ?? ""} attachments={comment.attachments} density="compact" />
          </li>
        ))}
      </ol>
      {comments.length > limit ? (
        <Button type="button" variant="ghost" size="sm" onClick={() => setLimit(limit + 10)}>
          {t(($) => $.tree.conversation.older_comments)}
        </Button>
      ) : hasPrevious && (
        <LoadPreviousBar status={previousStatus} onClick={() => {
          setLimit(limit + 10);
          void loadPrevious();
        }} />
      )}
    </>
  );
}

export function IssueProjectConversation({ wsId, project, issue, timeline }: {
  wsId: string;
  project: Pick<Project, "id" | "workspace_id" | "mode" | "manager_issue_id">;
  issue: Pick<Issue, "id" | "workspace_id" | "project_id" | "identifier">;
  timeline: TimelineEntry[];
}) {
  const { t } = useT("projects");
  const paths = useWorkspacePaths();
  const research = project.mode === "research" && project.workspace_id === wsId &&
    issue.workspace_id === wsId && issue.project_id === project.id;
  const { data: tree } = useQuery({ ...projectTreeOptions(wsId, project.id), enabled: research });
  if (!research) return null;
  const main = issue.id === project.manager_issue_id;
  const binding = tree?.issue_activity?.find((row) => row.issue_id === issue.id);
  const node = main ? null : resolveTreeNode(tree, wsId, project.id,
    binding ? binding.node_id : tree?.nodes.find((row) => row.issue_id === issue.id)?.id);
  // An unlinked issue must never fall back to Main Agent.
  const nodeId = main ? null : node?.id;
  if (nodeId === undefined || nodeId === "") return null;
  const query = new URLSearchParams({ view: "chat", ...(nodeId ? { node: nodeId } : {}) });
  return (
    <div className="mb-5 rounded-lg border px-3">
      {node && (
        <AppLink href={treeNodeHref(paths.projectDetail(project.id), node.id)}
          className="flex min-w-0 items-center gap-1.5 pt-2 text-body font-medium text-info hover:underline"
          title={node.title}>
          <Network aria-hidden className="size-4 shrink-0" />
          <span className="truncate">{t(($) => $.telemetry.open_tree_node, { title: node.title })}</span>
        </AppLink>
      )}
      <ContextPanel key={nodeId ?? "main"}
        title={main ? t(($) => $.tree.conversation.main_title) : t(($) => $.tree.conversation.node_title)}
        href={`${paths.projectDetail(project.id)}?${query}`}
        action={node
          ? t(($) => $.tree.conversation.open_node_chat, { title: node.title })
          : t(($) => $.tree.conversation.open_main_chat)}>
        <ConversationHistory wsId={wsId} projectId={project.id} nodeId={nodeId} tree={tree}
          issue={main || node?.issue_id === issue.id
            ? { timeline, href: paths.issueDetail(issue.id), identifier: issue.identifier }
            : undefined} />
      </ContextPanel>
    </div>
  );
}

function ConversationHistory({ wsId, projectId, nodeId, tree, issue }: {
  issue?: ChatIssue;
  wsId: string;
  projectId: string;
  nodeId: string | null;
  tree?: PropositionTree;
}) {
  const { t } = useT("projects");
  const { data, isPending, refetch } = useQuery(projectMessagesOptions(wsId, projectId, nodeId));
  if (isPending) return <p>{t(($) => $.tree.conversation.loading)}</p>;
  if (!data) return <LoadError retry={() => void refetch()} />;
  if (!data.length && !issue?.timeline.some((entry) => entry.type === "comment")) return <p>{t(($) => $.tree.conversation.no_messages)}</p>;
  return <ProjectChatMessages messages={data} tree={tree} issue={issue} />;
}
