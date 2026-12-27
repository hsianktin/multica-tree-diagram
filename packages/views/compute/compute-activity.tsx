"use client";

import { useQuery } from "@tanstack/react-query";
import { computeListOptions, type ComputeJob } from "@multica/core/compute";
import { useWorkspacePaths } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import { formatDuration, isActiveJob, jobPercent, sortJobs, statusTone, trendTone } from "./compute-model";
import { TONE_DOT, TONE_TEXT, statusLabel, trendLabel } from "./compute-labels";

export function ProjectComputeActivity({ wsId, projectId }: { wsId: string; projectId: string }) {
  const { data } = useQuery(computeListOptions(wsId, { projectId }));
  return <ProjectComputeJobs jobs={data?.jobs} />;
}

export function ProjectComputeJobs({ jobs: snapshot, since = Date.now() - 24 * 60 * 60 * 1000 }: {
  jobs?: ComputeJob[];
  since?: number;
}) {
  const { t } = useT("runtimes");
  const jobs = sortJobs((snapshot ?? []).filter((job) =>
    isActiveJob(job) || Date.parse(job.completed_at ?? job.created_at) >= since,
  ));
  if (!jobs.length) return null;
  return (
    <section className="my-2 min-w-0 rounded-md border p-2">
      <h3 className="px-1.5 text-caption font-medium">{t(($) => $.compute.chip_label_project)}</h3>
      <ul className="max-h-56 divide-y overflow-auto">
        {jobs.map((job) => <ComputeJobRow key={job.id} job={job} />)}
      </ul>
    </section>
  );
}

export function ComputeJobRow({ job, issueLabel, showProject, onNavigate }: {
  job: ComputeJob;
  issueLabel?: string;
  showProject?: boolean;
  onNavigate?: () => void;
}) {
  const { t } = useT("runtimes");
  const paths = useWorkspacePaths();
  const active = isActiveJob(job);
  const percent = jobPercent(job);
  const p = job.progress;
  const tone = statusTone(job);
  const meta: string[] = [];
  if (issueLabel) meta.push(issueLabel);
  if (job.owner_agent_name) meta.push(job.owner_agent_name);
  if (job.hostname) meta.push(job.hostname);
  if (active && p?.eta_seconds !== undefined) meta.push(t(($) => $.compute.eta, { eta: formatDuration(p.eta_seconds) }));

  if (p?.message) meta.push(p.message);
  const nodeHref = job.project_id && job.node_id
    ? `${paths.projectDetail(job.project_id)}?view=tree&node=${encodeURIComponent(job.node_id)}`
    : undefined;
  const label = [showProject && job.project_title, nodeHref ? job.node_title || job.node_id : job.issue_title].filter(Boolean).join(" · ");

  return (
    <li className="min-w-0">
      {label && (nodeHref || job.owner_issue_id) && (
        <AppLink
          href={nodeHref ?? paths.issueDetail(job.owner_issue_id)}
          onClick={onNavigate}
          className="block truncate px-1.5 pt-1 text-caption text-muted-foreground hover:text-foreground hover:underline"
          title={label}
        >
          {label}
        </AppLink>
      )}
      <AppLink
        href={paths.computeJob(job.id)}
        onClick={onNavigate}
        className="flex flex-col gap-1 rounded-md px-1.5 py-1.5 hover:bg-surface-hover"
        title={t(($) => $.compute.job_details)}
        data-testid="compute-popover-job"
      >
        <span className="flex min-w-0 items-center gap-1.5">
          <span className={cn("size-1.5 shrink-0 rounded-full", TONE_DOT[tone])} />
          <span className="min-w-0 truncate text-body font-medium">{job.workload || job.id.slice(0, 8)}</span>
          <span className={cn("shrink-0 text-caption", TONE_TEXT[tone])}>
            {job.cancel_pending ? t(($) => $.compute.cancelling) : statusLabel(t, job.status)}
          </span>
          {p && active && p.trend && p.trend !== "steady" && (
            <span className={cn("shrink-0 text-caption", TONE_TEXT[trendTone(p.trend)])}>· {trendLabel(t, p.trend)}</span>
          )}
          {percent !== undefined && (
            <span className="ml-auto shrink-0 text-caption font-medium tabular-nums">{percent.toFixed(0)}%</span>
          )}
        </span>
        {percent !== undefined && (
          <span className="block h-1 w-full overflow-hidden rounded-full bg-muted">
            <span
              className={cn("block h-full rounded-full", active ? "bg-brand" : "bg-muted-foreground/50")}
              style={{ width: `${percent}%` }}
            />
          </span>
        )}
        {meta.length > 0 && (
          <span className="truncate text-caption text-muted-foreground tabular-nums">{meta.join(" · ")}</span>
        )}
      </AppLink>
    </li>
  );
}
