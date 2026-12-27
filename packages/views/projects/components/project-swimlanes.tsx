"use client";

import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, ChevronDown, ChevronUp, GitFork } from "lucide-react";
import { computeListOptions } from "@multica/core/compute";
import { projectSwimlanesOptions, projectTreeOptions } from "@multica/core/projects/queries";
import { useProjectTreeScope } from "@multica/core/realtime";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { ProjectComputeJobs } from "../../compute/compute-activity";
import { useLocale, useT } from "../../i18n";
import {
  buildSwimlaneRows,
  SWIMLANE_WINDOW_MS,
  swimlaneIntervals,
  TELEMETRY_STATES,
  wallClockByState,
  type SwimlaneFilters,
  type TelemetryState,
} from "./project-swimlane-model";

const stateStyles: Record<TelemetryState, string> = {
  queue_key: "bg-warning",
  wait_reply: "bg-destructive/60",
  pending_sched: "bg-muted-foreground/65",
  wait_bg: "bg-warning/50",
  thinking: "bg-chart-2",
  generating: "bg-info",
  exec_cmd: "bg-success",
  tool: "bg-primary/70",
  compute_queued: "bg-brand/20 [background-image:repeating-linear-gradient(135deg,var(--brand)_0_1px,transparent_1px_4px)]",
  compute_running: "bg-[color:color-mix(in_oklch,var(--brand),var(--success))]",
};

const ticks = [0, 0.25, 0.5, 0.75, 1];

// Start narrow viewports at the current time. Keep this ref stable so
// polling and progress updates never reset a user's horizontal scroll.
function showLatest(element: HTMLDivElement | null) {
  if (element) element.scrollLeft = element.scrollWidth;
}

type TimelineProps = {
  wsId: string;
  projectId: string;
  filters: SwimlaneFilters;
  focusId: string | null;
  onFiltersChange: (filters: SwimlaneFilters) => void;
  onOpenNode: (nodeId: string | null) => void;
};

function useSwimlanes(wsId: string, projectId: string) {
  const telemetry = useQuery(projectSwimlanesOptions(wsId, projectId));
  const compute = useQuery(computeListOptions(wsId, { projectId }));
  const window = useMemo(() => telemetry.data ? swimlaneIntervals(telemetry.data, compute.data) : null,
    [telemetry.data, compute.data]);
  const totals = useMemo(() => wallClockByState(window?.intervals ?? []), [window]);
  const computePartial = compute.isError || window?.computePartial;
  return { telemetry, window, totals, jobs: compute.data?.jobs, computePartial };
}

function useDurationFormatter() {
  const locale = useLocale();
  return useMemo(() => {
    const format = (unit: string) => new Intl.NumberFormat(locale, { style: "unit", unit, maximumFractionDigits: 1 });
    const hours = format("hour");
    const minutes = format("minute");
    const seconds = format("second");
    const ms = format("millisecond");
    return (duration: number) => {
      if (duration >= 3_600_000) return hours.format(duration / 3_600_000);
      if (duration >= 60_000) return minutes.format(duration / 60_000);
      if (duration >= 1_000 || duration === 0) return seconds.format(duration / 1_000);
      return ms.format(duration);
    };
  }, [locale]);
}

function ClockLegend({ totals }: { totals: ReturnType<typeof wallClockByState> }) {
  const { t } = useT("projects");
  const duration = useDurationFormatter();
  return (
    <ul className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-muted-foreground">
      {TELEMETRY_STATES.map((state) => (
        <li key={state} className="flex items-center gap-1.5" data-telemetry-state={state} data-duration-ms={totals.get(state)}>
          <span aria-hidden="true" className={cn("size-2 shrink-0 rounded-[2px]", stateStyles[state])} />
          {t(($) => $.telemetry.state[state])}
          <span className="tabular-nums text-foreground">{duration(totals.get(state) ?? 0)}</span>
        </li>
      ))}
    </ul>
  );
}

export function ProjectTelemetryDrawer({
  onOpenSwimlanes,
  health,
  ...props
}: Omit<TimelineProps, "focusId"> & { onOpenSwimlanes: () => void; health?: ReactNode }) {
  const { t } = useT("projects");
  const [open, setOpen] = useState(false);
  const contentId = useId();
  const summaryId = useId();
  const activity = useSwimlanes(props.wsId, props.projectId);
  const { telemetry, totals } = activity;
  const duration = useDurationFormatter();
  const total = Array.from(totals.values()).reduce((sum, ms) => sum + ms, 0);
  const stateTitle = (state: TelemetryState) => `${t(($) => $.telemetry.state[state])} · ${duration(totals.get(state) ?? 0)}`;
  const status = telemetry.data
    ? total === 0 ? t(($) => $.telemetry.no_spans) : duration(total)
    : telemetry.isPending ? t(($) => $.telemetry.loading) : t(($) => $.telemetry.load_error);

  return (
    <div className="min-w-0 shrink-0 bg-surface-raised" data-telemetry-drawer>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={contentId}
        aria-describedby={summaryId}
        onClick={() => setOpen(!open)}
        className="flex h-8 w-full cursor-pointer items-center gap-2.5 border-t px-3 text-left max-md:pe-[calc(var(--chat-launcher-clearance)*2)] text-caption hover:bg-accent focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <span className="shrink-0 font-medium">{t(($) => $.telemetry.last_24h)}</span>
        <span className="hidden shrink-0 tabular-nums text-muted-foreground sm:inline">{status}</span>
        {(telemetry.data?.truncated || activity.computePartial) && <span className="shrink-0 text-warning">{t(($) => $.telemetry.partial_short)}</span>}
        <span aria-hidden="true" className="flex h-1.5 min-w-8 flex-1 overflow-hidden rounded-full bg-muted">
          {TELEMETRY_STATES.map((state) => {
            const value = totals.get(state) ?? 0;
            return value > 0 && (
              <span key={state} title={stateTitle(state)} className={stateStyles[state]} style={{ width: `${value / total * 100}%` }} />
            );
          })}
        </span>
        <span className="flex shrink-0 items-center gap-1 text-muted-foreground">
          {open ? t(($) => $.telemetry.collapse) : t(($) => $.telemetry.expand)}
          {open ? <ChevronDown className="size-3.5" /> : <ChevronUp className="size-3.5" />}
        </span>
      </button>
      <span id={summaryId} className="sr-only">
        {telemetry.data ? TELEMETRY_STATES.map(stateTitle).join(", ") : status}
      </span>
      <div id={contentId} hidden={!open} className="max-h-[min(42dvh,26rem)] overflow-auto border-t">
        {open && (
          <>
            <div className="flex flex-wrap items-center gap-2 px-3 pt-2">
              {health}
              <Button variant="ghost" size="sm" className="ml-auto" onClick={onOpenSwimlanes}>
                {t(($) => $.telemetry.open_full)} <ArrowUpRight />
              </Button>
            </div>
            <SwimlaneTimeline
              {...props}
              focusId={null}
              onOpenNode={(nodeId) => {
                setOpen(false);
                props.onOpenNode(nodeId);
              }}
              activity={activity}
            />
          </>
        )}
      </div>
    </div>
  );
}

export function ProjectSwimlanes({ billing, ...props }: TimelineProps & { billing?: ReactNode }) {
  const { t } = useT("projects");
  const activity = useSwimlanes(props.wsId, props.projectId);
  useProjectTreeScope(props.wsId, props.projectId);
  return (
    <div className="min-h-0 min-w-0 flex-1 overflow-auto">
      <h2 className="px-4 pt-4 text-title-sm font-semibold">{t(($) => $.telemetry.last_24h)}</h2>
      <SwimlaneTimeline {...props} activity={activity} />
      {billing && <div className="px-4 pb-4">{billing}</div>}
    </div>
  );
}

function SwimlaneTimeline({
  wsId,
  projectId,
  filters,
  focusId,
  onFiltersChange,
  onOpenNode,
  activity: { telemetry, window, totals, jobs, computePartial },
}: TimelineProps & { activity: ReturnType<typeof useSwimlanes> }) {
  const { t } = useT("projects");
  const tree = useQuery(projectTreeOptions(wsId, projectId));
  const laneId = useId();
  const rows = useMemo(() => {
    if (!tree.data || !window || !telemetry.data) return [];
    return buildSwimlaneRows(tree.data, window.intervals, telemetry.data.task_statuses, filters, focusId);
  }, [tree.data, window, telemetry.data, filters, focusId]);
  const locale = useLocale();
  const time = useMemo(() => new Intl.DateTimeFormat(locale, { hour: "numeric", minute: "2-digit" }), [locale]);
  const timestamp = useMemo(() => new Intl.DateTimeFormat(locale, {
    month: "short", day: "numeric", hour: "numeric", minute: "2-digit", second: "2-digit",
  }), [locale]);
  const duration = useDurationFormatter();
  const focusedRow = useRef<HTMLButtonElement>(null);
  const scrolledTo = useRef<string | null>(null);
  const hasFocusRow = focusId !== null && rows.some(({ node }) => node?.id === focusId);
  useEffect(() => {
    if (!focusId) scrolledTo.current = null;
    if (!focusId || !hasFocusRow || scrolledTo.current === focusId) return;
    focusedRow.current?.focus({ preventScroll: true });
    focusedRow.current?.scrollIntoView({ block: "nearest", inline: "nearest" });
    scrolledTo.current = focusId;
  }, [focusId, hasFocusRow]);

  return (
    <section aria-label={t(($) => $.telemetry.timeline)} className="space-y-2 px-3 pb-3 pt-2 sm:px-4">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <label className="flex cursor-pointer items-center gap-2 text-caption">
          <Checkbox checked={filters.frontOnly} onCheckedChange={(frontOnly) => onFiltersChange({ ...filters, frontOnly })} />
          {t(($) => $.telemetry.front_only)}
        </label>
        <label className="flex cursor-pointer items-center gap-2 text-caption">
          <Checkbox checked={filters.hideFinished} onCheckedChange={(hideFinished) => onFiltersChange({ ...filters, hideFinished })} />
          {t(($) => $.telemetry.hide_finished)}
        </label>
      </div>
      {telemetry.data && <ClockLegend totals={totals} />}
      {window?.intervals.some((span) => span.job) && (
        <p className="text-caption text-muted-foreground">{t(($) => $.telemetry.overlap)}</p>
      )}
      {computePartial && <p role="status" className="text-caption text-warning">{t(($) => $.telemetry.compute_partial)}</p>}
      {telemetry.data?.truncated && <p role="status" className="text-caption text-warning">{t(($) => $.telemetry.partial)}</p>}
      {telemetry.isPending || tree.isPending ? (
        <Skeleton className="h-20 w-full" aria-label={t(($) => $.telemetry.loading)} />
      ) : !window || !tree.data ? (
        <div className="flex flex-wrap items-center gap-2 text-caption text-muted-foreground">
          <p role="alert">{t(($) => $.telemetry.load_error)}</p>
          <Button size="sm" variant="outline" onClick={() => {
            if (!window) void telemetry.refetch();
            if (!tree.data) void tree.refetch();
          }}>
            {t(($) => $.tree.retry)}
          </Button>
        </div>
      ) : rows.length === 0 ? (
        <p className="py-4 text-caption text-muted-foreground">
          {filters.frontOnly || filters.hideFinished ? t(($) => $.telemetry.no_matches) : t(($) => $.telemetry.no_spans)}
        </p>
      ) : (
        <div ref={showLatest} className="overflow-auto rounded-md border [--lane-label:9rem] sm:[--lane-label:13rem]">
          <div className="min-w-[calc(var(--lane-label)+28rem)]">
            <div className="grid grid-cols-[var(--lane-label)_1fr] border-b bg-muted/40 text-caption text-muted-foreground">
              <span className="sticky left-0 z-10 border-r bg-surface-raised px-2.5 py-1.5">{t(($) => $.telemetry.propositions)}</span>
              <div className="relative min-h-7 tabular-nums">
                {ticks.map((tick) => (
                  <time
                    key={tick}
                    title={timestamp.format(window.start + tick * SWIMLANE_WINDOW_MS)}
                    dateTime={new Date(window.start + tick * SWIMLANE_WINDOW_MS).toISOString()}
                    className={cn("absolute top-1/2 -translate-y-1/2 whitespace-nowrap",
                      tick === 0 ? "left-2" : tick === 1 ? "right-2" : "-translate-x-1/2")}
                    style={tick === 0 || tick === 1 ? undefined : { left: `${tick * 100}%` }}
                  >
                    {time.format(window.start + tick * SWIMLANE_WINDOW_MS)}
                  </time>
                ))}
              </div>
            </div>
            {rows.map(({ node, depth, active, tracks }) => {
              const id = node?.id ?? null;
              const title = node?.title ?? t(($) => $.telemetry.project_runs);
              const focused = id !== null && id === focusId;
              return (
                <button
                  key={id ?? "project-runs"}
                  ref={focused ? focusedRow : undefined}
                  type="button"
                  aria-label={t(($) => $.telemetry.open_tree_node, { title })}
                  onClick={() => onOpenNode(id)}
                  aria-describedby={tracks.some((track) => track[0]?.job) ? `${laneId}-${id ?? "project"}` : undefined}
                  data-lane-node={id ?? ""}
                  data-lane-depth={depth}
                  data-focused={focused || undefined}
                  className={cn(
                    "group/lane grid w-full cursor-pointer grid-cols-[var(--lane-label)_1fr] border-b text-left last:border-0 hover:bg-accent/50 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
                    focused && "bg-accent font-semibold text-foreground",
                  )}
                >
                  <span className="sticky left-0 z-10 flex min-w-0 items-center gap-1.5 border-r bg-surface-raised py-1.5 pr-2 group-hover/lane:bg-accent"
                    style={{ paddingInlineStart: `${0.625 + Math.min(depth, 7) * 0.625}rem` }}
                  >
                    {depth > 0 && <GitFork aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />}
                    <span title={title} className="min-w-0 truncate text-caption">{title}</span>
                    {active && <span className="shrink-0 rounded-sm bg-info/10 px-1 text-caption text-info">{t(($) => $.tree.front.badge)}</span>}
                  </span>
                  <span id={`${laneId}-${id ?? "project"}`} className="relative flex min-h-7 min-w-0 flex-col justify-center gap-0.5 overflow-hidden py-1">
                    {ticks.slice(1, -1).map((tick) => (
                      <span key={tick} aria-hidden="true" className="pointer-events-none absolute inset-y-0 border-l border-border/65" style={{ left: `${tick * 100}%` }} />
                    ))}
                    {tracks.map((track, index) => (
                      <span key={index} className="relative block h-2.5">
                        {track.map((span) => {
                          const state = t(($) => $.telemetry.state[span.state_kind]);
                          const detail = span.job
                            ? [span.job.workload || span.job.id, span.job.hostname].filter(Boolean).join(" · ")
                            : span.tool_name;
                          const name = detail ? `${state} · ${detail}` : state;
                          const times = `${timestamp.format(span.start)} – ${timestamp.format(span.end)}`;
                          const label = `${name} · ${times} · ${duration(span.end - span.start)}`;
                          return (
                            <span
                              key={span.id}
                              title={span.parallelism ? `${label} · ${t(($) => $.telemetry.parallel)}` : label}
                              data-lane-span={span.state_kind}
                              data-compute-job={span.job?.id}
                              data-parallel={span.parallelism || undefined}
                              className={cn("absolute inset-y-0 min-w-px rounded-[2px]", stateStyles[span.state_kind],
                                span.parallelism && "opacity-65 ring-1 ring-inset ring-foreground/30")}
                              style={{
                                left: `${(span.start - window.start) / SWIMLANE_WINDOW_MS * 100}%`,
                                width: `${(span.end - span.start) / SWIMLANE_WINDOW_MS * 100}%`,
                              }}
                            >
                              {span.job && <span className="sr-only">{label}. </span>}
                            </span>
                          );
                        })}
                      </span>
                    ))}
                  </span>
                </button>
              );
            })}
          </div>
        </div>
      )}
      <ProjectComputeJobs jobs={jobs} since={window?.start} />
    </section>
  );
}
