"use client";

import { useState } from "react";
import { Ban, Check, ChevronDown, Circle, History, RotateCcw } from "lucide-react";
import type { ResearchActivity } from "@multica/core/api/schemas";
import { isIssueStatusCategory, type IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { useTimelineHistory } from "@multica/core/issues/timeline-history";
import { useLiveIssueTimeline } from "../hooks/use-issue-timeline";
import { LoadPreviousBar } from "./load-previous-bar";
import { issueHistory, singleNodeIssue, type NodeIssues } from "./proposition-graph-model";

type IssueProps = { issue: ResearchActivity; statuses: IssueStatusCatalog };

function CompletionHistory({ issue, statuses }: IssueProps) {
  const { t } = useT("projects");
  const { t: common } = useT("common");
  const locale = useLocale();
  const { data, isPending, refetch } = useLiveIssueTimeline(issue.issue_id);
  const { hasPrevious, previousStatus, loadPrevious } = useTimelineHistory(issue.issue_id);
  if (isPending) return <p role="status">{common(($) => $.loading)}</p>;
  if (!data) return (
    <div role="alert">
      {t(($) => $.tree.node_issues.error)}
      <Button size="sm" variant="ghost" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button>
    </div>
  );
  const events = issueHistory(data, issue.title, statuses.categoryOf);
  // Status changes older than the loaded part of the timeline are not listed
  // yet, so "none" is only a fact once there is no more history.
  const older = hasPrevious && (
    <LoadPreviousBar status={previousStatus} onClick={() => void loadPrevious()} />
  );
  if (!events.length) return older || <p className="text-muted-foreground">{t(($) => $.tree.node_issues.empty)}</p>;
  return (
    <>
    {older}
    <ol className="space-y-1.5 text-caption">
      {events.map(({ id, createdAt, kind, title }) => {
        const date = new Date(createdAt);
        const Icon = kind === "completed" ? Check : kind === "reopened" ? RotateCcw : Ban;
        return (
          <li key={id} className="flex items-start gap-1.5">
            <Icon aria-hidden className={cn("mt-0.5 size-3.5 shrink-0", kind === "completed" && "text-success", kind === "reopened" && "text-info")} />
            <time dateTime={createdAt} title={date.toLocaleString(locale, { timeZone: "UTC", timeZoneName: "short" })} className="shrink-0 tabular-nums text-muted-foreground">
              {date.toLocaleDateString(locale, { month: "short", day: "numeric", year: "numeric", timeZone: "UTC", timeZoneName: "short" })}
            </time>
            <span>{t(($) => $.tree.node_issues[kind])}{title !== issue.title && ` · ${title}`}</span>
          </li>
        );
      })}
    </ol>
    </>
  );
}

function IssueLink({ issue, statuses, compact, sharedTitle }: IssueProps & { compact?: boolean; sharedTitle?: boolean }) {
  const paths = useWorkspacePaths();
  const { t } = useT("issues");
  const status = issue.status;
  const label = isIssueStatusCategory(status) ? t(($) => $.status[status]) : statuses.labelOf(status);
  const category = statuses.categoryOf(status);
  const Icon = category === "done" ? Check : category === "cancelled" ? Ban : Circle;
  return (
    <AppLink href={paths.issueDetail(issue.issue_id)} title={`${issue.identifier} · ${label} · ${issue.title}`}
      className="group/issue min-w-0 flex-1 rounded-sm outline-none focus-visible:ring-2 focus-visible:ring-ring">
      <span className="flex items-center gap-1 text-caption leading-4">
        <Icon aria-hidden className={cn("size-3 shrink-0", category === "done" ? "text-success" : category === "cancelled" ? "text-muted-foreground" : "text-info")} />
        <span className="truncate font-medium group-hover/issue:underline">{issue.identifier}</span>
        <span className="truncate text-muted-foreground">{label}</span>
      </span>
      <span className={cn("block leading-4 group-hover/issue:underline", compact && "truncate", sharedTitle && "sr-only")}>{issue.title}</span>
    </AppLink>
  );
}

const popupClass = "max-h-[min(24rem,60vh)] w-[min(23rem,90vw)] overflow-y-auto overscroll-contain p-3 [overflow-wrap:anywhere]";
const triggerClass = "shrink-0 cursor-pointer rounded-md p-1.5 text-muted-foreground outline-none hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring data-open:bg-muted";

function IssueRow({ issue, statuses }: IssueProps) {
  const { t } = useT("projects");
  const [expanded, setExpanded] = useState(false);
  const label = t(($) => $.tree.node_issues.history, { identifier: issue.identifier });
  return (
    <li className="space-y-1.5 py-1.5">
      <div className="flex items-center gap-1">
        <IssueLink issue={issue} statuses={statuses} />
        <button type="button" aria-expanded={expanded} title={label} aria-label={label}
          className={triggerClass} onClick={() => setExpanded(!expanded)}>
          <History className="size-4" />
        </button>
      </div>
      {expanded && <CompletionHistory issue={issue} statuses={statuses} />}
    </li>
  );
}

export function PropositionIssues({ groups, statuses, sharedTitle }: {
  groups: NodeIssues;
  statuses: IssueStatusCatalog;
  sharedTitle: boolean;
}) {
  const { t } = useT("projects");
  const { t: issueT } = useT("issues");
  const single = singleNodeIssue(groups);
  if (single) {
    const label = t(($) => $.tree.node_issues.history, { identifier: single.identifier });
    return (
      <>
        <IssueLink issue={single} statuses={statuses} compact sharedTitle={sharedTitle} />
        <Popover>
          <PopoverTrigger aria-label={label} title={label} className={triggerClass}>
            <History className="size-4" />
          </PopoverTrigger>
          <PopoverContent data-graph-panel className={popupClass}>
            <PopoverTitle>{label}</PopoverTitle>
            <IssueLink issue={single} statuses={statuses} />
            <CompletionHistory issue={single} statuses={statuses} />
          </PopoverContent>
        </Popover>
      </>
    );
  }

  const labels = {
    open: t(($) => $.tree.node_issues.open),
    done: issueT(($) => $.status.done),
    cancelled: issueT(($) => $.status.cancelled),
  };
  return (["open", "done", "cancelled"] as const).map((key) => {
    const issues = groups[key];
    if (key === "cancelled" && !issues.length) return null;
    const label = `${labels[key]} ${issues.length}`;
    return (
      <Popover key={key}>
        <PopoverTrigger aria-label={label} title={label} disabled={!issues.length}
          className={cn(triggerClass, "flex min-w-0 shrink items-center gap-1 px-1 text-caption disabled:cursor-default disabled:opacity-60")}>
          {key === "cancelled" ? <Ban aria-hidden className="size-3.5" /> : <span className="truncate">{labels[key]}</span>}
          <span className="font-medium tabular-nums text-foreground">{issues.length}</span>
          {!!issues.length && <ChevronDown aria-hidden className="size-3 shrink-0" />}
        </PopoverTrigger>
        <PopoverContent data-graph-panel className={popupClass}>
          <PopoverTitle>{label}</PopoverTitle>
          <ul className="divide-y">
            {issues.map((issue) => <IssueRow key={issue.issue_id} issue={issue} statuses={statuses} />)}
          </ul>
        </PopoverContent>
      </Popover>
    );
  });
}
