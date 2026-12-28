import { useMemo, useRef } from "react";
import { ArrowUpRight, CheckCircle2, ChevronDown, Clock3, Cpu, Flag, XCircle } from "lucide-react";
import { useWorkspacePaths } from "@multica/core/paths";
import { cn } from "@multica/ui/lib/utils";
import { jobPercent, isActiveJob } from "../compute/compute-model";
import { statusLabel } from "../compute/compute-labels";
import { useLocale, useT } from "../i18n";
import { StatusIcon } from "../issues/components/status-icon";
import { AppLink } from "../navigation";
import {
  busy,
  density,
  isRunning,
  placement,
  slots,
  spans,
  stretches,
  windows,
  waitIntervals,
  type Range,
  type Span,
  type Work,
} from "./model";
import { useAgentWaitLabel, ResourceWaitBadge } from "../common/agent-waiting-events";
import { Fold, useChangeCue } from "./motion";

export type Axis = { now: number; range: Range; time: Intl.DateTimeFormat };
export const waitStripes = "bg-[repeating-linear-gradient(90deg,currentColor_0_3px,transparent_3px_6px)]";
export const stripes = "bg-[repeating-linear-gradient(115deg,currentColor_0_3px,transparent_3px_6px)]";
export const columns =
  "grid grid-cols-[minmax(0,1fr)_2.5rem] items-center @min-[690px]:grid-cols-[minmax(0,36fr)_minmax(0,52fr)_minmax(8.5rem,12fr)_2.5rem]";

function ticks(range: Range) {
  return range === "3d" ? [0, 100 / 3, 200 / 3] : [0, 25, 50, 75];
}

export function Scale({ axis }: { axis: Axis }) {
  const { t } = useT("workspace");
  return (
    <div className="relative mx-3 h-6 text-caption tabular-nums text-muted-foreground">
      {ticks(axis.range).map((i) => (
        <span key={i} className="absolute whitespace-nowrap" style={{ left: i + "%" }}>
          {axis.time.format(axis.now - windows[axis.range] * 86400000 * (1 - i / 100))}
        </span>
      ))}
      <span className="absolute right-0 font-medium text-foreground">{t(($) => $.home.now)}</span>
    </div>
  );
}

export function useLabels() {
  const { t: issues } = useT("issues");
  const { t } = useT("workspace");
  const { t: chatT } = useT("chat");
  const { t: projectT } = useT("projects");
  return (status: string) => {
    switch (status) {
      case "idle": return projectT(($) => $.tree.conversation.idle);
      case "pending": return projectT(($) => $.tree.status.pending);
      case "stale": return projectT(($) => $.tree.status.stale);
      case "pruned": return projectT(($) => $.tree.status.pruned);
      case "resource_waiting": return chatT(($) => $.resource_wait.title);
      case "unknown": return chatT(($) => $.resource_wait.unknown);
      case "in_review":
        return t(($) => $.home.review);
      case "blocked":
        return t(($) => $.home.blocked);
      case "proved":
        return t(($) => $.home.proved);
      case "refuted":
        return t(($) => $.home.refuted);
      case "done":
      case "completed":
      case "succeeded":
        return t(($) => $.home.done);
      case "running":
        return issues(($) => $.execution_log.status_running);
      case "in_progress":
        return t(($) => $.home.active);
      case "dispatching":
      case "dispatched":
      case "queued":
        return t(($) => $.home.queued);
      case "deferred":
        return issues(($) => $.execution_log.status_scheduled);
      case "waiting_local_directory":
        return issues(($) => $.execution_log.status_waiting_local_directory);
      case "failed":
        return t(($) => $.home.failed);
      case "cancelled":
        return t(($) => $.home.cancelled);
      case "todo":
        return t(($) => $.home.todo);
      case "backlog":
        return t(($) => $.home.backlog);
      case "milestone":
        return t(($) => $.home.milestone);
      default:
        return t(($) => $.home.open);
    }
  };
}

// Hours with one decimal, or minutes. Long enough to compare, short enough for a track.
export function useDuration() {
  const locale = useLocale();
  return useMemo(() => {
    const unit = (unit: "minute" | "hour") =>
      new Intl.NumberFormat(locale, { style: "unit", unit, unitDisplay: "short", maximumFractionDigits: 1 });
    const minute = unit("minute");
    const hour = unit("hour");
    return (ms: number) =>
      ms < 3_600_000 ? minute.format(Math.max(1, Math.round(ms / 60_000))) : hour.format(ms / 3_600_000);
  }, [locale]);
}

function Grid({ axis }: { axis: Axis }) {
  return ticks(axis.range).map((left) => (
    <span key={left} className="absolute inset-y-0 border-l border-border/50" style={{ left: left + "%" }} />
  ));
}

const outline = (values: number[]) => {
  const top = Math.max(1, ...values);
  const x = (i: number) => (100 * i) / slots + "%";
  const y = (v: number) => (v ? 100 * (1 - Math.sqrt(v / top)) : 100) + "%";
  return `polygon(0 100%,${values.map((v, i) => `${x(i)} ${y(v)},${x(i + 1)} ${y(v)}`).join()},100% 100%)`;
};

// Everything a group of rows did, on one track: agent runs above the line, compute jobs below.
export function Band({ works, axis }: { works: Work[]; axis: Axis }) {
  const { t } = useT("workspace");
  const duration = useDuration();
  const { t: chatT } = useT("chat");
  const waits = works.flatMap((work) => waitIntervals(work, axis.now, axis.range));
  const { runs, jobs, text } = useMemo(() => {
    const all = works.flatMap((work) => spans(work, axis.now, axis.range));
    const split = (job: boolean) => all.filter((s) => s.job === job);
    const [run, job] = [split(false), split(true)];
    return {
      runs: run.length ? outline(density(run, axis.now, axis.range)) : "",
      jobs: job.length ? outline(density(job, axis.now, axis.range)) : "",
      text: [
        run.length && `${t(($) => $.home.run)} ${duration(busy(run))}`,
        job.length && `${t(($) => $.home.job)} ${duration(busy(job))}`,
      ]
        .filter(Boolean)
        .join(" · "),
    };
  }, [works, axis, duration, t]);
  return (
    <div role="img" aria-label={[text, waits.length ? chatT(($) => $.resource_wait.title) : ""].filter(Boolean).join(" · ")} title={text}
      className={cn("relative mx-3 border-r border-foreground/35", waits.length ? "h-10" : "h-8")}>
      <Grid axis={axis} />
      {runs && (
        <span
          className={cn("absolute inset-x-0 top-0.5 bg-muted-foreground/55", jobs ? "h-[17px]" : "h-7")}
          style={{ clipPath: runs }}
        />
      )}
      {jobs && (
        <span
          className={cn(
            stripes,
            "absolute inset-x-0 -scale-y-100 bg-muted-foreground/20 text-muted-foreground",
            runs ? "top-[19px] h-[11px]" : "top-0.5 h-7 scale-y-100",
          )}
          style={{ clipPath: jobs }}
        />
      )}
      {waits.map(({ wait, start, end }) => (
        <span key={wait.id} className={cn(waitStripes, "absolute bottom-0.5 h-1.5 min-w-1 text-state-resource")}
          style={placement(new Date(start).toISOString(), new Date(end).toISOString(), axis.now, axis.range)} />
      ))}
    </div>
  );
}

function Track({ work, axis }: { work: Work; axis: Axis }) {
  const paths = useWorkspacePaths();
  const { t } = useT("workspace");
  const label = useLabels();
  const duration = useDuration();
  const all = useMemo(() => spans(work, axis.now, axis.range), [work, axis]);
  const waits = waitIntervals(work, axis.now, axis.range);
  const waitLabel = useAgentWaitLabel();
  const { t: chatT } = useT("chat");
  const lanes = useMemo(
    () => ({
      runs: stretches(all.filter((s) => !s.job), axis.range),
      // One bar per job while they can be told apart. Dozens of short jobs become stretches.
      jobs: work.jobs.length > 12 ? stretches(all.filter((s) => s.job), axis.range) : [],
    }),
    [all, axis, work.jobs.length],
  );
  const at = (time: number) => 100 * (1 + (time - axis.now) / (windows[axis.range] * 86_400_000));
  // Short bars have a minimum width. Near the end, let it grow to the left, not past now.
  const place = (s: Span) => {
    const width = at(s.end) - at(s.start) + "%";
    return at(s.end) > 98 ? { right: 100 - at(s.end) + "%", width } : { left: at(s.start) + "%", width };
  };
  const jobPlace = (start: string, end?: string) => {
    const box = placement(start, end, axis.now, axis.range);
    return end && at(Date.parse(end)) < 98 ? box : { right: end ? 100 - at(Date.parse(end)) + "%" : 0, width: box.width };
  };
  const tip = (s: Span) =>
    [
      s.job ? t(($) => $.home.job) : t(($) => $.home.run),
      s.failed && label("failed"),
      axis.time.format(s.start) + "–" + axis.time.format(s.end),
      t(($) => $.home.times, { n: s.runs }),
    ]
      .filter(Boolean)
      .join(" · ");
  const marks = work.segments.filter((s) => s.kind !== "run");
  const times = [...all.flatMap((s) => [s.start, s.end]), ...waits.flatMap((s) => [s.start, s.end]), ...marks.map((s) => Date.parse(s.start))];
  const first = times.length ? Math.max(0, at(Math.min(...times))) : 100;
  const last = times.length ? at(Math.max(...times)) : 100;
  const open = !work.completed && work.status !== "cancelled";
  const both = work.jobs.length > 0 && lanes.runs.length > 0;
  const total = all.length ? `${t(($) => $.home.times, { n: all.length })} · ${duration(busy(all))}` : "";
  // Put the total in the longest empty part, next to the work it describes.
  const before = first >= 100 - last;
  const roomy = Math.max(first, 100 - last) > 32;
  return (
    <div className={cn("relative mx-3 border-r border-foreground/35", waits.length ? "h-12" : "h-9")}>
      <Grid axis={axis} />
      {!times.length && !work.jobs.some((job) => job.status !== "queued") && (
        <span className="absolute inset-0 flex items-center gap-3 text-caption text-muted-foreground">
          <span className="flex-1 border-t border-dashed" />
          {/* What is waiting has not run yet, so it has no bar. */}
          {work.operation === "resource_waiting" ? chatT(($) => $.resource_wait.title)
            : work.operation === "unknown" ? chatT(($) => $.resource_wait.unknown)
              : work.segments.length || work.jobs.length ? t(($) => $.home.queued) : t(($) => $.home.noRecord)}
          <span className="flex-1 border-t border-dashed" />
        </span>
      )}
      {/* From the first record to the last one, and on to now while the work is unfinished. */}
      {times.length > 0 && (
        <>
          <span
            className="absolute top-1/2 h-px bg-muted-foreground/45"
            style={{ left: first + "%", width: last - first + "%" }}
          />
          {open && (
            <span
              className="absolute top-1/2 right-0 border-t border-dashed border-muted-foreground/45"
              style={{ left: last + "%" }}
            />
          )}
        </>
      )}
      {lanes.runs.map((s) => (
        <span
          key={s.start + "-" + s.end}
          title={tip(s)}
          className={cn(
            "absolute min-w-1.5 rounded-sm bg-muted-foreground/65 motion-safe:transition-[left,width] motion-safe:duration-300",
            both ? "top-1.5 h-2.5" : "top-2.5 h-4",
            s.failed && "bg-destructive",
            s.live &&
              "bg-info after:absolute after:top-1/2 after:right-0 after:size-2 after:-translate-y-1/2 after:rounded-full after:bg-info after:ring-2 after:ring-background",
          )}
          style={place(s)}
        />
      ))}
      {lanes.jobs.map((s) => (
        <span
          key={"job" + s.start + "-" + s.end}
          title={tip(s)}
          className={cn(
            stripes,
            "absolute min-w-1.5 rounded-sm bg-background text-muted-foreground",
            both ? "top-5 h-2.5" : "top-2.5 h-4",
            s.live && "text-info",
            s.failed && "text-destructive",
          )}
          style={place(s)}
        />
      ))}
      {!lanes.jobs.length &&
        work.jobs.map((job) => {
          if (job.status === "queued") return null;
          const start = job.started_at || job.created_at;
          if (!Number.isFinite(Date.parse(start))) return null;
          const live = job.status === "running";
          const end = job.completed_at || (live ? undefined : start);
          return (
            <AppLink
              key={job.id}
              href={paths.computeJob(job.id)}
              aria-label={t(($) => $.home.job) + " · " + job.id}
              title={[job.hostname, job.workload, job.status].filter(Boolean).join(" · ")}
              className={cn(
                "absolute flex h-5 min-w-2 items-center rounded focus-visible:ring-2 motion-safe:transition-[left,width] motion-safe:duration-300",
                both ? "top-4" : "top-2",
              )}
              style={jobPlace(start, end)}
            >
              <span
                className={cn(
                  stripes,
                  "block w-full rounded-sm bg-background text-muted-foreground hover:h-4",
                  both ? "h-2.5" : "h-4",
                  live && "text-info",
                  job.status === "failed" && "text-destructive",
                )}
              />
            </AppLink>
          );
        })}
      {marks.map((s) => (
        <span
          key={s.kind + s.id}
          title={[s.label, label(s.status), axis.time.format(Date.parse(s.start))].filter(Boolean).join(" · ")}
          className={cn(
            "absolute top-3.5 z-10 size-2 -translate-x-1/2 rounded-full bg-foreground ring-2 ring-background",
            s.status === "failed" && "bg-destructive",
            s.status === "done" && "bg-success",
            s.status === "blocked" && "bg-destructive",
          )}
          style={{ left: at(Date.parse(s.start)) + "%" }}
        />
      ))}
      {waits.map(({ wait, start, end }) => (
        <span key={wait.id} role="img" aria-label={waitLabel(wait)} title={[waitLabel(wait), axis.time.format(start) + "–" + axis.time.format(end)].join(" · ")}
          className={cn(waitStripes, "absolute bottom-0.5 h-2 min-w-1.5 rounded-sm text-state-resource")}
          style={placement(new Date(start).toISOString(), new Date(end).toISOString(), axis.now, axis.range)} />
      ))}
      {total && roomy && (
        <span
          className="pointer-events-none absolute top-1/2 -translate-y-1/2 whitespace-nowrap bg-background px-2 text-caption tabular-nums text-muted-foreground"
          style={before ? { right: 100 - first + "%" } : { left: `calc(${last}% + 8px)` }}
        >
          {total}
        </span>
      )}
    </div>
  );
}

function Details({ work, stamp }: { work: Work; stamp: Intl.DateTimeFormat }) {
  const paths = useWorkspacePaths();
  const label = useLabels();
  const { t } = useT("workspace");
  const { t: runtimes } = useT("runtimes");
  const waitLabel = useAgentWaitLabel();
  const link = "flex min-h-9 items-center gap-2 rounded px-2 hover:bg-accent";
  const format = (date: string) =>
    Number.isFinite(Date.parse(date)) ? stamp.format(Date.parse(date)) : "";
  return (
    <div className="mx-2 mb-2 rounded-lg bg-muted/45 p-2 text-caption tabular-nums">
      {work.issues
        .filter((i) => i.id !== work.id)
        .map((issue) => (
          <AppLink
            key={issue.id}
            className={link}
            href={paths.issueDetail(issue.identifier || issue.id)}
          >
            <StatusIcon status={issue.status} className="size-3.5 shrink-0" />
            <span className="truncate">
              {issue.identifier} {issue.title}
            </span>
            <span className="ml-auto shrink-0 text-muted-foreground">{label(issue.status)}</span>
          </AppLink>
        ))}
      {work.jobs.map((job) => (
        <AppLink key={job.id} className={link} href={paths.computeJob(job.id)}>
          <Cpu className="size-4 shrink-0" />
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            {[job.workload, job.hostname, job.id.slice(0, 8), format(job.started_at || job.created_at)]
              .filter(Boolean)
              .join(" · ")}
          </span>
          {statusLabel(runtimes, job.status)} <ArrowUpRight className="size-4 shrink-0" />
        </AppLink>
      ))}
      {work.waits.map((wait) => (
        <div key={wait.id} className="flex min-h-8 flex-wrap items-center gap-2 px-2 py-1 text-state-resource">
          <Clock3 className="size-3.5" aria-hidden />
          <span>{waitLabel(wait)}</span>
          <span className="ml-auto">{format(wait.since ?? "")}{wait.until && " – " + format(wait.until)}</span>
        </div>
      ))}
      {work.segments.map((s) => (
        <div
          key={s.kind + s.id}
          className="flex min-h-8 flex-wrap items-center gap-x-2 px-2 py-1 text-muted-foreground"
        >
          {s.kind === "milestone" && <Flag className="size-3.5" />}
          <span>
            {format(s.start)}
            {s.end && " – " + format(s.end)}
          </span>
          <span className="min-w-0 truncate text-foreground">
            {s.label || (s.kind === "run" ? t(($) => $.home.run) : "")}
          </span>
          <span className="ml-auto">{label(s.status)}</span>
        </div>
      ))}
    </div>
  );
}

export function WorkLine({
  work,
  project,
  axis,
  stamp,
  open,
  toggle,
}: {
  work: Work;
  project: string;
  axis: Axis;
  stamp: Intl.DateTimeFormat;
  open: boolean;
  toggle: (anchor: HTMLElement) => void;
}) {
  const paths = useWorkspacePaths();
  const label = useLabels();
  const { t } = useT("workspace");
  const node = work.kind === "node";
  const href = node
    ? paths.projectDetail(project) + "?view=chat&node=" + encodeURIComponent(work.id)
    : paths.issueDetail(work.identifier || work.id);
  const live = work.jobs.find(isActiveJob);
  const percent = live && jobPercent(live);
  const state = work.operation;
  const workflow = work.status;
  const latest = work.segments[0];
  const note = [
    work.identifier,
    live?.hostname || latest?.label,
    work.needs_me && t(($) => $.home.mine),
  ]
    .filter(Boolean)
    .join(" · ");
  const line = useRef<HTMLDivElement>(null);
  useChangeCue(line, [workflow, work.related_attention, state, live?.status, work.segments.some(isRunning)].join());
  const hasDetails = !!(
    work.issues.some((i) => i.id !== work.id) ||
    work.jobs.length ||
    work.segments.length || work.waits.length
  );
  return (
    <li data-work-id={work.id}>
      <div
        ref={line}
        className={cn(
          columns,
          "rounded-lg py-1 pl-2 transition-colors hover:bg-muted/50 focus-within:bg-muted/50",
        )}
      >
        <AppLink
          data-home-focus={work.id}
          href={href}
          className="flex min-h-11 min-w-0 items-center gap-3 rounded pr-2"
        >
          <span data-home-state={state} className="shrink-0">
            {node && workflow === "proved" ? <CheckCircle2 aria-hidden className="size-4 text-success" />
              : node && workflow === "refuted" ? <XCircle aria-hidden className="size-4 text-destructive" />
                : <StatusIcon status={node && workflow === "running" ? "in_progress" : workflow} className="size-4" />}
          </span>
          <div className="min-w-0">
            <div className="truncate font-medium" title={work.title}>
              {work.title}
            </div>
            <div className="flex min-w-0 items-baseline gap-1.5 text-caption text-muted-foreground">
              <span data-home-workflow={workflow} className={cn("shrink-0", workflow === "blocked" && "font-medium text-destructive")}>{label(workflow)}</span>
              <span className="min-w-0 truncate">
                <span className="@min-[690px]:hidden">
                  {label(state)}
                  {percent !== undefined && " · " + Math.round(percent) + "%"}
                  {note && " · "}
                </span>
                {note}
              </span>
            </div>
            {work.related_attention && (
              <div data-home-attention={work.related_attention} className="truncate text-caption text-muted-foreground"
                title={t(($) => $.home.relatedAttention, { status: label(work.related_attention) })}>
                {t(($) => $.home.relatedAttention, { status: label(work.related_attention) })}
              </div>
            )}
            <ResourceWaitBadge rows={work.waits.filter((wait) => !wait.until)} />
          </div>
        </AppLink>
        <div className="col-span-2 row-start-2 @min-[690px]:col-span-1 @min-[690px]:row-start-auto">
          <Track work={work} axis={axis} />
        </div>
        <div
          className={cn(
            "hidden text-right text-caption tabular-nums @min-[690px]:block",
            state === "resource_waiting" ? "text-state-resource" : state === "running" ? "text-info" : "text-muted-foreground",
          )}
        >
          {label(state)}
          {percent !== undefined && <div className="text-info">{Math.round(percent)}%</div>}
        </div>
        {hasDetails && (
          <button
            type="button"
            className="grid size-10 place-items-center rounded-md hover:bg-accent"
            aria-expanded={open}
            aria-label={t(($) => $.home.details) + " · " + work.title}
            onClick={(e) => toggle(e.currentTarget)}
          >
            <ChevronDown
              className={cn(
                "size-4 text-muted-foreground motion-safe:transition-transform",
                open && "rotate-180",
              )}
            />
          </button>
        )}
      </div>
      <Fold open={open}>
        <Details work={work} stamp={stamp} />
      </Fold>
    </li>
  );
}
