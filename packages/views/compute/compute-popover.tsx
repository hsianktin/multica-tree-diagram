"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { cn } from "@multica/ui/lib/utils";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { useWorkspacePaths } from "@multica/core/paths";
import { issueDetailOptions } from "@multica/core/issues/queries";
import { computeListOptions, type ComputeJob, type ComputeScope } from "@multica/core/compute";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { sortJobs, summarizeIssueJobs } from "./compute-model";
import { ComputeJobRow } from "./compute-activity";

/** Jobs listed in the popover; the rest are counted and left to the compute view. */
const POPOVER_JOB_LIMIT = 6;

export type ComputePopoverScope = { issueId: string } | { projectId: string };

/**
 * Compact summary of the durable compute jobs on an issue (with its
 * sub-issues) or a project ("2 running · 43%"). Clicking it lists those jobs
 * with status and progress, each linking to its entry on the compute view.
 * Renders nothing when the scope has no jobs, so it can sit in a page header
 * unconditionally.
 */
export function ComputePopover({ wsId, scope }: { wsId: string; scope: ComputePopoverScope }) {
  const { t } = useT("runtimes");
  const paths = useWorkspacePaths();
  const [open, setOpen] = useState(false);
  const queryScope: ComputeScope = "issueId" in scope ? { issueId: scope.issueId } : { projectId: scope.projectId };
  const scopeId = "issueId" in scope ? scope.issueId : scope.projectId;
  const { data } = useQuery({ ...computeListOptions(wsId, queryScope), enabled: !!scopeId });
  const jobs = data?.jobs ?? [];
  const summary = summarizeIssueJobs(jobs);
  if (!summary) return null;

  const parts: string[] = [];
  if (summary.running > 0) parts.push(t(($) => $.compute.chip_running, { count: summary.running }));
  if (summary.queued > 0) parts.push(t(($) => $.compute.chip_queued, { count: summary.queued }));
  if (summary.running + summary.queued === 0) {
    if (summary.failed > 0) parts.push(t(($) => $.compute.chip_failed, { count: summary.failed }));
    if (summary.finished > 0) parts.push(t(($) => $.compute.chip_finished, { count: summary.finished }));
  }
  if (summary.percent !== undefined) parts.push(`${Math.round(summary.percent)}%`);
  const summaryText = parts.join(" · ");
  const active = summary.running + summary.queued > 0;
  const dot =
    summary.worstTrend === "stalled"
      ? "bg-destructive"
      : summary.worstTrend === "slowing"
        ? "bg-warning"
        : active
          ? "bg-success"
          : summary.failed > 0
            ? "bg-destructive"
            : "bg-muted-foreground/50";
  const label =
    "issueId" in scope ? t(($) => $.compute.chip_label) : t(($) => $.compute.chip_label_project);
  const accessibleLabel = `${label}: ${summaryText}`;
  const sorted = sortJobs(jobs);
  const shown = sorted.slice(0, POPOVER_JOB_LIMIT);
  const hidden = sorted.length - shown.length;
  const close = () => setOpen(false);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <button
            type="button"
            className="inline-flex h-6 min-w-6 items-center gap-1.5 rounded-full border px-2 text-caption tabular-nums text-muted-foreground hover:bg-surface-hover hover:text-foreground data-popup-open:bg-surface-hover data-popup-open:text-foreground"
            title={accessibleLabel}
            aria-label={accessibleLabel}
            data-testid="compute-popover-trigger"
          />
        }
      >
        <span className={cn("size-1.5 shrink-0 rounded-full", dot)} />
        <span className="truncate">{summaryText}</span>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-80 max-w-[calc(100vw-2rem)] gap-1 p-1.5" data-testid="compute-popover">
        <p className="px-1.5 pt-1 pb-0.5 text-caption font-medium text-muted-foreground">{label}</p>
        <ul className="flex flex-col">
          {shown.map((job) => (
            <PopoverJobRow
              key={job.id}
              job={job}
              wsId={wsId}
              showIssue={!("issueId" in scope) || job.owner_issue_id !== scope.issueId}
              onNavigate={close}
            />
          ))}
        </ul>
        <div className="flex items-center gap-2 border-t px-1.5 pt-1.5 pb-0.5 text-caption">
          {hidden > 0 && (
            <span className="text-muted-foreground tabular-nums">{t(($) => $.compute.popover_more, { count: hidden })}</span>
          )}
          <AppLink href={paths.compute()} onClick={close} className="ml-auto text-muted-foreground hover:text-foreground hover:underline">
            {t(($) => $.compute.open_compute)}
          </AppLink>
        </div>
      </PopoverContent>
    </Popover>
  );
}

function PopoverJobRow({
  job,
  wsId,
  showIssue,
  onNavigate,
}: {
  job: ComputeJob;
  wsId: string;
  showIssue: boolean;
  onNavigate: () => void;
}) {
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, job.owner_issue_id),
    enabled: showIssue && !!job.owner_issue_id,
    staleTime: 60_000,
  });
  return <ComputeJobRow job={job} issueLabel={showIssue ? issue?.identifier ?? job.owner_issue_id.slice(0, 8) : undefined} onNavigate={onNavigate} />;
}
