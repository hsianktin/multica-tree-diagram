"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { issueDetailOptions } from "@multica/core/issues/queries";
import {
  computeListOptions,
  useCancelComputeJob,
  type ComputeHost,
  type ComputeGang,
  type ComputeJob,
} from "@multica/core/compute";
import { useT, useTimeAgo } from "../i18n";
import { AppLink, useOptionalNavigation } from "../navigation";
import { PageHeader } from "../layout/page-header";
import {
  formatBytes,
  formatDuration,
  fingerprintSummary,
  formatRate,
  chartLines,
  hostCpuBar,
  hostDiskBar,
  hostMemoryBar,
  isActiveJob,
  jobPercent,
  rateValues,
  sortJobs,
  sparklinePoints,
  statusTone,
  trendTone,
} from "./compute-model";
import { TONE_DOT, TONE_TEXT, classLabel, statusLabel, trendLabel } from "./compute-labels";

export function ComputePage() {
  const { t } = useT("runtimes");
  const wsId = useWorkspaceId();
  const { data, isLoading } = useQuery(computeListOptions(wsId));
  // `?job=<id>` (from the compute popover) scrolls to and marks that job.
  const selectedJobId = useOptionalNavigation()?.searchParams.get("job") ?? null;
  const hosts = data?.hosts ?? [];
  const jobs = useMemo(() => sortJobs(data?.jobs ?? []), [data?.jobs]);
  const active = jobs.filter(isActiveJob);
  const finished = jobs.filter((j) => !isActiveJob(j));

  return (
    <div className="flex min-h-0 flex-1 flex-col" data-testid="compute-page">
      <PageHeader>
        <div className="flex min-w-0 flex-1 items-baseline gap-2">
          <h1 className="truncate text-body font-medium">{t(($) => $.compute.title)}</h1>
          <span className="hidden truncate text-caption text-muted-foreground sm:inline">
            {t(($) => $.compute.subtitle)}
          </span>
        </div>
      </PageHeader>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex w-full max-w-[1440px] flex-col gap-8 p-4 sm:p-6">
          <section className="flex flex-col gap-3">
            <SectionTitle>{t(($) => $.compute.hosts)}</SectionTitle>
            {hosts.length === 0 ? (
              <p className="text-caption text-muted-foreground">
                {isLoading ? "…" : t(($) => $.compute.no_hosts)}
              </p>
            ) : (
              <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
                {hosts.map((h) => (
                  <HostCard key={h.machine_id ?? h.daemon_id} host={h} />
                ))}
              </div>
            )}
          </section>

          {jobs.length === 0 && !isLoading ? (
            <div className="flex flex-col items-center gap-2 rounded-lg border border-dashed px-6 py-12 text-center">
              <p className="text-body font-medium">{t(($) => $.compute.empty_title)}</p>
              <p className="max-w-md text-caption text-muted-foreground">{t(($) => $.compute.empty_body)}</p>
            </div>
          ) : (
            <>
              <JobSection title={t(($) => $.compute.active)} jobs={active} wsId={wsId} selectedJobId={selectedJobId} />
              <JobSection title={t(($) => $.compute.recent)} jobs={finished} wsId={wsId} selectedJobId={selectedJobId} />
            </>
          )}
        </div>
      </div>
    </div>
  );
}

function SectionTitle({ children, count }: { children: React.ReactNode; count?: number }) {
  return (
    <h2 className="flex items-baseline gap-2 text-caption font-medium uppercase tracking-wide text-muted-foreground">
      {children}
      {count !== undefined && <span className="tabular-nums">{count}</span>}
    </h2>
  );
}

function HostCard({ host: h }: { host: ComputeHost }) {
  const { t } = useT("runtimes");
  const timeAgo = useTimeAgo();
  const mem = hostMemoryBar(h.host);
  const cpu = hostCpuBar(h.host);
  const disk = hostDiskBar(h.host);
  const used = h.host.mem_total_bytes - h.host.mem_available_bytes;
  const free = { key: "free", className: "bg-muted", label: t(($) => $.compute.ram_free) };
  return (
    <div className={cn("flex flex-col gap-3 rounded-lg border p-4", !h.online && "opacity-60")} data-testid="compute-host">
      <div className="flex items-center gap-2">
        <span className={cn("size-2 shrink-0 rounded-full", h.online ? "bg-success" : "bg-muted-foreground/50")} />
        <span className="truncate text-body font-medium">{h.hostname || h.daemon_id}</span>
        {h.compute_only && (
          <span className="shrink-0 rounded-sm border px-1.5 text-micro text-muted-foreground" data-testid="compute-host-only">
            {t(($) => $.compute.compute_only)}
          </span>
        )}
        <span className="ml-auto shrink-0 text-caption text-muted-foreground">
          {h.online ? t(($) => $.compute.online) : t(($) => $.compute.offline)}
        </span>
      </div>
      <UsageBar
        testId="compute-host-ram"
        title={t(($) => $.compute.ram)}
        summary={t(($) => $.compute.ram_of, { used: formatBytes(used), total: formatBytes(h.host.mem_total_bytes) })}
        segments={[
          { key: "other", frac: mem.other, className: "bg-muted-foreground/40", label: t(($) => $.compute.ram_others) },
          { key: "jobs", frac: mem.jobs, className: "bg-brand", label: t(($) => $.compute.ram_jobs) },
          { key: "reserved", frac: mem.reserved, className: "bg-brand/35", label: t(($) => $.compute.ram_reserved) },
        ]}
        free={free}
      />
      <UsageBar
        testId="compute-host-cpu"
        title={t(($) => $.compute.cpu)}
        summary={t(($) => $.compute.cores_load, { cpus: h.host.cpus, load: h.host.load1.toFixed(1) })}
        segments={[
          { key: "other", frac: cpu.other, className: "bg-muted-foreground/40", label: t(($) => $.compute.cpu_others) },
          { key: "jobs", frac: cpu.jobs, className: "bg-brand", label: t(($) => $.compute.cpu_jobs, { cores: h.host.jobs_cores }) },
        ]}
        free={free}
      />
      {disk.total > 0 && (
        <UsageBar
          testId="compute-host-disk"
          title={t(($) => $.compute.disk)}
          summary={t(($) => $.compute.disk_of, {
            used: formatBytes(h.host.disk_total_bytes - h.host.disk_free_bytes),
            total: formatBytes(h.host.disk_total_bytes),
          })}
          segments={[{ key: "used", frac: disk.other, className: "bg-muted-foreground/40", label: t(($) => $.compute.disk_used) }]}
          free={free}
        />
      )}
      <dl className="grid grid-cols-2 gap-x-3 gap-y-1 text-caption">
        <dd className="tabular-nums text-muted-foreground">{t(($) => $.compute.disk_free, { free: formatBytes(h.host.disk_free_bytes) })}</dd>
        <dd className="tabular-nums text-muted-foreground">{t(($) => $.compute.jobs_counts, { running: h.host.jobs_running, queued: h.host.jobs_queued })}</dd>
      </dl>
      {h.host.fingerprint && (
        <p className="truncate text-micro text-muted-foreground" title={fingerprintSummary(h.host.fingerprint, true)} data-testid="compute-host-env">
          {fingerprintSummary(h.host.fingerprint, true)}
        </p>
      )}
      <p className="text-micro text-muted-foreground">{t(($) => $.compute.last_report, { time: timeAgo(h.reported_at) })}</p>
    </div>
  );
}


function JobSection({
  title,
  jobs,
  wsId,
  selectedJobId,
}: {
  title: string;
  jobs: ComputeJob[];
  wsId: string;
  selectedJobId: string | null;
}) {
  if (jobs.length === 0) return null;
  return (
    <section className="flex flex-col gap-3">
      <SectionTitle count={jobs.length}>{title}</SectionTitle>
      <ul className="flex flex-col gap-2">
        {jobs.map((job) => (
          <JobRow key={job.id} job={job} wsId={wsId} selected={job.id === selectedJobId} />
        ))}
      </ul>
    </section>
  );
}

function JobRow({ job, wsId, selected }: { job: ComputeJob; wsId: string; selected: boolean }) {
  const { t } = useT("runtimes");
  const rowRef = useRef<HTMLLIElement>(null);
  useEffect(() => {
    if (selected) rowRef.current?.scrollIntoView?.({ block: "center" });
  }, [selected]);
  const paths = useWorkspacePaths();
  const cancel = useCancelComputeJob(wsId);
  const { data: issue } = useQuery({
    ...issueDetailOptions(wsId, job.owner_issue_id),
    enabled: !!job.owner_issue_id,
    staleTime: 60_000,
  });
  const active = isActiveJob(job);
  const percent = jobPercent(job);
  const p = job.progress;
  const r = job.resources;
  const unit = p?.unit || "units";
  const tone = statusTone(job);
  const rates = rateValues(p?.rate_series);

  return (
    <li
      ref={rowRef}
      className={cn("flex flex-col gap-3 rounded-lg border p-3 sm:p-4", selected && "border-brand ring-1 ring-brand")}
      data-testid="compute-job"
      data-selected={selected || undefined}
      aria-current={selected || undefined}
    >
      <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
        <span className={cn("size-2 shrink-0 rounded-full", TONE_DOT[tone])} />
        <span className="min-w-0 truncate text-body font-medium">{job.workload || job.id.slice(0, 8)}</span>
        <span className="rounded-sm border px-1.5 text-micro text-muted-foreground">{classLabel(t, job.class)}</span>
        <span className={cn("text-caption", TONE_TEXT[tone])}>
          {job.cancel_pending ? t(($) => $.compute.cancelling) : statusLabel(t, job.status)}
        </span>
        {p && active && (
          <span className={cn("text-caption", TONE_TEXT[trendTone(p.trend)])} data-testid="compute-trend">
            · {trendLabel(t, p.trend)}
          </span>
        )}
        <span className="ml-auto flex items-center gap-2">
          {active && !job.cancel_pending && (
            <Button
              size="sm"
              variant="outline"
              disabled={cancel.isPending}
              onClick={() =>
                cancel.mutate(job.id, { onError: () => toast.error(t(($) => $.compute.cancel_failed)) })
              }
            >
              {t(($) => $.compute.cancel)}
            </Button>
          )}
        </span>
      </div>

      {p && (
        <div className="flex flex-col gap-1.5">
          <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
            <div
              className={cn("h-full rounded-full", active ? "bg-brand" : "bg-muted-foreground/50")}
              style={{ width: `${percent ?? 0}%` }}
            />
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-caption">
            <span className="tabular-nums">
              {percent !== undefined && <span className="font-medium">{percent.toFixed(0)}% </span>}
              <span className="text-muted-foreground">
                {p.total ? `${p.done} / ${p.total} ${unit}` : `${p.done} ${unit}`}
              </span>
            </span>
            {active && <span className="tabular-nums text-muted-foreground">{formatRate(p.rate_short, unit)}</span>}
            {active && rates.length >= 2 && <Sparkline values={rates} />}
            {active && p.eta_seconds !== undefined && (
              <span className="tabular-nums">{t(($) => $.compute.eta, { eta: formatDuration(p.eta_seconds) })}</span>
            )}
            {p.message && <span className="min-w-0 truncate text-muted-foreground">{p.message}</span>}
          </div>
        </div>
      )}

      {job.status === "queued" && job.admission?.reason && (
        <p className="text-caption text-warning">{t(($) => $.compute.waiting, { reason: job.admission.reason })}</p>
      )}

      <dl className="grid grid-cols-2 gap-x-4 gap-y-1 text-caption sm:grid-cols-4 lg:grid-cols-6">
        {r && (
          <>
            <Metric label={t(($) => $.compute.cpu)}>
              {active ? `${Math.round(r.cpu_util * 100)}%` : `${r.cpu_seconds.toFixed(0)} CPU-s`}
              {r.pinned_cpu !== undefined && (
                <span className="text-muted-foreground"> · {t(($) => $.compute.pinned, { cpu: r.pinned_cpu })}</span>
              )}
            </Metric>
            <Metric label={t(($) => $.compute.ram)}>
              {active ? formatBytes(r.rss_bytes) : "—"}
              <span className="text-muted-foreground"> · {t(($) => $.compute.peak, { value: formatBytes(r.peak_rss_bytes) })}</span>
            </Metric>
            <Metric label={t(($) => $.compute.disk)}>
              {active ? `${formatBytes(r.write_bytes_per_s)}/s` : formatBytes(Math.max(r.write_bytes, r.output_bytes))}
            </Metric>
          </>
        )}
        <Metric label={t(($) => $.compute.agent)}>{job.owner_agent_name || job.owner_agent_id.slice(0, 8)}</Metric>
        {job.issue_assignee_agent_id && (
          <Metric label={t(($) => $.compute.issue_assignee)}>{job.issue_assignee_agent_name || job.issue_assignee_agent_id.slice(0, 8)}</Metric>
        )}
        <Metric label={t(($) => $.compute.host)}>{job.hostname || "—"}</Metric>
        <Metric label={t(($) => $.compute.issue)}>
          {job.owner_issue_id ? (
            <AppLink href={paths.issueDetail(job.owner_issue_id)} className="hover:underline" title={issue?.title}>
              {issue?.identifier ?? job.owner_issue_id.slice(0, 8)}
            </AppLink>
          ) : (
            "—"
          )}
        </Metric>
      </dl>

      {(job.prediction || job.actual) && (
        <p className="text-caption text-muted-foreground tabular-nums">
          {job.prediction &&
            t(($) => $.compute.predicted, {
              rss: formatBytes(job.prediction.peak_rss_bytes),
              wall: formatDuration(job.prediction.wall_seconds),
            })}
          {job.prediction && job.actual && " → "}
          {job.actual &&
            t(($) => $.compute.actual, {
              rss: formatBytes(job.actual.peak_rss_bytes),
              wall: formatDuration(job.actual.wall_seconds),
            })}
        </p>
      )}
      {r && <JobCharts resources={r} />}
      {(job.code_revision || job.fingerprint) && (
        <p className="truncate text-caption text-muted-foreground" data-testid="compute-job-env">
          {job.code_revision && (
            <span className="font-mono">
              {job.code_revision.slice(0, 12)}
              {job.dirty && ` ${t(($) => $.compute.dirty)}`}
            </span>
          )}
          {job.code_revision && job.fingerprint && " · "}
          {job.fingerprint && fingerprintSummary(job.fingerprint, false)}
        </p>
      )}
      {job.placement && (
        <p
          className="truncate text-caption text-muted-foreground tabular-nums"
          title={job.placement.reason}
          data-testid="compute-job-placement"
        >
          {job.placement.pending
            ? t(($) => $.compute.placement_pending)
            : t(($) => $.compute.placement_from, { path: job.placement.shared_workdir ?? "" })}
          {job.placement.staging &&
            !job.placement.staging.error &&
            ` · ${t(($) => $.compute.placement_staged, {
              files: job.placement.staging.files,
              bytes: formatBytes(job.placement.staging.bytes),
              wall: formatDuration(job.placement.staging.seconds),
            })}`}
          {job.placement.copy_back &&
            ` · ${
              job.placement.copy_back.error
                ? t(($) => $.compute.placement_copy_failed, { error: job.placement.copy_back.error })
                : t(($) => $.compute.placement_copied, {
                    files: job.placement.copy_back.files,
                    bytes: formatBytes(job.placement.copy_back.bytes),
                  })
            }`}
        </p>
      )}
      {job.gang && (
        <p className="truncate text-caption text-muted-foreground tabular-nums" data-testid="compute-job-gang">
          {gangSummary(t, job.gang)}
        </p>
      )}
      {!active && job.exit?.message && job.status === "failed" && (
        <p className="truncate text-caption text-destructive" title={job.exit.message}>
          {job.exit.class}: {job.exit.message}
        </p>
      )}
    </li>
  );
}

function gangSummary(t: ReturnType<typeof useT<"runtimes">>["t"], gang: ComputeGang): string {
  const id = gang.id.slice(0, 8);
  if (gang.role === "master") {
    const total = gang.members.reduce((n, m) => n + m.workers, 0);
    const groups = gang.members.map((m) => t(($) => $.compute.gang_group, { count: m.workers, host: m.host })).join(", ");
    return t(($) => $.compute.gang_master, { id, count: total, groups });
  }
  return t(($) => $.compute.gang_worker, {
    id,
    count: gang.workers ?? 0,
    master: gang.master_job_id.slice(0, 8),
    host: gang.master_host ?? "",
  });
}

interface UsageSegment {
  key: string;
  frac: number;
  className: string;
  label: string;
}

/** One stacked bar of a host resource with its legend. */
function UsageBar({
  testId,
  title,
  summary,
  segments,
  free,
}: {
  testId: string;
  title: string;
  summary: string;
  segments: UsageSegment[];
  free: Omit<UsageSegment, "frac">;
}) {
  return (
    <div className="flex flex-col gap-1.5" data-testid={testId}>
      <div className="flex items-baseline justify-between gap-2 text-caption">
        <span className="text-muted-foreground">{title}</span>
        <span className="truncate tabular-nums">{summary}</span>
      </div>
      <div className="flex h-2.5 w-full gap-px overflow-hidden rounded-full bg-muted" role="img" aria-label={`${title}: ${summary}`}>
        {segments
          .filter((seg) => seg.frac > 0)
          .map((seg) => (
            <div key={seg.key} className={seg.className} style={{ width: `${(seg.frac * 100).toFixed(2)}%` }} />
          ))}
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-micro text-muted-foreground">
        {[...segments, free].map((seg) => (
          <span key={seg.key} className="inline-flex items-center gap-1">
            <span className={cn("size-2 rounded-sm", seg.className)} />
            {seg.label}
          </span>
        ))}
      </div>
    </div>
  );
}

const CHART_W = 240;
const CHART_H = 40;

interface ChartSeries {
  label: string;
  values: number[];
  className: string;
}

/**
 * Small line chart of one measure over the job's recent samples. Every series
 * shares one axis from zero; hovering reads the values at that sample.
 */
function ResourceChart({
  testId,
  title,
  series,
  times,
  format,
}: {
  testId: string;
  title: string;
  series: ChartSeries[];
  times: string[];
  format: (v: number) => string;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const { max, lines } = chartLines(series.map((s) => s.values), CHART_W, CHART_H);
  const n = series[0]?.values.length ?? 0;
  if (n < 2 || lines.every((l) => !l)) return null;
  const at = hover ?? n - 1;
  const x = (at / (n - 1)) * CHART_W;
  const onMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const box = e.currentTarget.getBoundingClientRect();
    if (box.width <= 0) return;
    const frac = Math.min(1, Math.max(0, (e.clientX - box.left) / box.width));
    setHover(Math.round(frac * (n - 1)));
  };
  return (
    <div className="flex min-w-0 flex-col gap-1" data-testid={testId}>
      <div className="flex items-baseline justify-between gap-2 text-micro">
        <span className="text-muted-foreground">{title}</span>
        <span className="truncate tabular-nums" data-testid={`${testId}-value`}>
          {series.map((s) => `${series.length > 1 ? `${s.label} ` : ""}${format(s.values[at] ?? 0)}`).join(" · ")}
          {hover !== null && times[at] && (
            <span className="text-muted-foreground"> · {new Date(times[at]!).toLocaleTimeString()}</span>
          )}
        </span>
      </div>
      <svg
        viewBox={`0 0 ${CHART_W} ${CHART_H}`}
        preserveAspectRatio="none"
        className="h-10 w-full overflow-visible rounded-sm bg-muted/40"
        role="img"
        aria-label={`${title}: peak ${format(max)}`}
        onMouseMove={onMove}
        onMouseLeave={() => setHover(null)}
      >
        {lines.map((points, i) =>
          points ? (
            <polyline
              key={series[i]!.label}
              points={points}
              fill="none"
              stroke="currentColor"
              strokeWidth={1.5}
              strokeLinejoin="round"
              vectorEffect="non-scaling-stroke"
              className={series[i]!.className}
            />
          ) : null,
        )}
        {hover !== null && (
          <line x1={x} x2={x} y1={0} y2={CHART_H} stroke="currentColor" strokeWidth={1} vectorEffect="non-scaling-stroke" className="text-faint-foreground" />
        )}
      </svg>
      <div className="flex items-center justify-between gap-2 text-micro text-muted-foreground tabular-nums">
        <span>{series.length > 1 && series.map((s) => (
          <span key={s.label} className="mr-2 inline-flex items-center gap-1">
            <span className={cn("inline-block h-0.5 w-2.5 rounded-full bg-current", s.className)} />
            {s.label}
          </span>
        ))}</span>
        <span>max {format(max)}</span>
      </div>
    </div>
  );
}

/** CPU, memory and disk I/O over the job's recent samples, one chart each. */
function JobCharts({ resources }: { resources: NonNullable<ComputeJob["resources"]> }) {
  const { t } = useT("runtimes");
  const series = resources.series;
  if (series.length < 2) return null;
  const times = series.map((s) => s.t);
  return (
    <div className="grid grid-cols-1 gap-3 sm:grid-cols-3" data-testid="compute-job-charts">
      <ResourceChart
        testId="compute-chart-cpu"
        title={t(($) => $.compute.chart_cpu)}
        times={times}
        format={(v) => `${Math.round(v * 100)}%`}
        series={[{ label: "cpu", values: series.map((s) => s.cpu_util), className: "text-brand" }]}
      />
      <ResourceChart
        testId="compute-chart-ram"
        title={t(($) => $.compute.chart_ram)}
        times={times}
        format={formatBytes}
        series={[{ label: "rss", values: series.map((s) => s.rss_bytes), className: "text-brand" }]}
      />
      <ResourceChart
        testId="compute-chart-disk"
        title={t(($) => $.compute.chart_disk)}
        times={times}
        format={(v) => `${formatBytes(v)}/s`}
        series={[
          { label: t(($) => $.compute.chart_write), values: series.map((s) => s.write_bytes_per_s), className: "text-brand" },
          { label: t(($) => $.compute.chart_read), values: series.map((s) => s.read_bytes_per_s), className: "text-muted-foreground" },
        ]}
      />
    </div>
  );
}

function Metric({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col">
      <dt className="text-micro text-muted-foreground">{label}</dt>
      <dd className="truncate tabular-nums">{children}</dd>
    </div>
  );
}

function Sparkline({ values }: { values: number[] }) {
  const points = sparklinePoints(values, 64, 16);
  if (!points) return null;
  return (
    <svg width={64} height={16} viewBox="0 0 64 16" className="shrink-0 text-brand" aria-hidden="true">
      <polyline points={points} fill="none" stroke="currentColor" strokeWidth={1.5} strokeLinejoin="round" />
    </svg>
  );
}
