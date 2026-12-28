import type { AgentWaitingEvent } from "@multica/core/api/schemas";
import { isResourceWait, operationalState, type OperationalState } from "@multica/core/issues/surface/operational-state";
import type { ComputeJob } from "@multica/core/compute";
import type { ProgressRow, ProgressWindow, WorkspaceProgress } from "@multica/core/workspace/queries";
import { isActiveJob, sortJobs } from "../compute/compute-model";

export const windows = { "12h": 0.5, "24h": 1, "3d": 3, "7d": 7 } as const;
const day = 86_400_000;
export const filters = ["all", "mine", "active", "done"] as const;
export type Range = keyof typeof windows;
// Half a day is a closer view of the 24-hour response, so it needs no request of its own.
export const requestWindow = (range: Range): ProgressWindow => (range === "12h" ? "24h" : range);
export type Filter = (typeof filters)[number];

export type RunningTask = {
  id: string;
  agent?: string;
  start: string;
  project: string;
  issue: ProgressRow["issues"][number];
};

export function readFilters(params: URLSearchParams) {
  const window = params.get("window");
  // Undefined means the viewer has not chosen: the page opens where the work is.
  const range = (Object.keys(windows) as Range[]).find((key) => key === window);
  const filter = filters.find((key) => key === params.get("state")) ?? "all";
  return { range, filter, project: params.get("project") ?? "" };
}

export function isRunning(segment: ProgressRow["segments"][number]) {
  // Queued and dispatched runs don't have an end either.
  return segment.kind === "run" && segment.status === "running" && !segment.end;
}

// The timeline ends at the snapshot time. Clamp runs that straddle the window.
export function placement(start: string, end: string | undefined, now: number, range: Range) {
  const span = windows[range] * day;
  const offset = (date: string) =>
    Math.max(0, Math.min(100, 100 * (1 + (Date.parse(date) - now) / span)));
  const left = offset(start);
  const right = end ? offset(end) : 100;
  return { left: left + "%", width: Math.max(0, right - left) + "%" };
}

export function summarize(
  snapshot: WorkspaceProgress,
  jobs: ComputeJob[],
  range: Range,
  project: string,
  complete = true,
) {
  const now = Date.parse(snapshot.as_of);
  const since = now - windows[range] * day;
  const grouped = new Map<string, ComputeJob[]>();
  const seen = new Set<string>();
  for (const job of jobs) {
    if (!job.id || !job.owner_issue_id || seen.has(job.id)) continue;
    if (
      !isActiveJob(job) &&
      !(Date.parse(job.completed_at || job.started_at || job.created_at) >= since)
    )
      continue;
    seen.add(job.id);
    const list = grouped.get(job.owner_issue_id) ?? [];
    list.push(job);
    grouped.set(job.owner_issue_id, list);
  }

  const counts = { all: 0, mine: 0, active: 0, done: 0, computing: 0 };
  const running: RunningTask[] = [];
  const activeJobs = new Map<string, ComputeJob>();
  const projects = snapshot.projects
    .filter((p) => !project || project === p.id)
    .map((p) => {
      const rows = p.rows.flatMap((row) => {
        const ids = new Set(row.issues.map((i) => i.id));
        if (row.kind === "issue") ids.add(row.id);
        // The response can cover more than the chosen range.
        const segments = row.segments.filter((s) => !s.end ? s.kind === "run" || Date.parse(s.start) >= since : Date.parse(s.end) >= since);
        const waits = (row.waits ?? []).filter((wait) => ids.has(wait.issue_id ?? "") && (!wait.project_id || wait.project_id === p.id) &&
          !wait.chat_session_id && isResourceWait(wait) && (!wait.since || Date.parse(wait.since) <= now) &&
          (!wait.until || Date.parse(wait.until) >= since));
        const currentWaits = waits.filter((wait) => !wait.until);
        // Older snapshots combined root and descendant attention. The
        // related issues in the same response still carry their own status.
        const related = row.issues.filter((issue) => row.kind === "node" || issue.id !== row.id);
        const relatedAttention = row.related_attention ??
          (related.some((issue) => issue.status === "blocked") ? "blocked" :
            related.some((issue) => issue.status === "in_review") ? "in_review" : undefined);
        const visible = (row.visible || waits.length > 0) && (row.active || !!row.attention || !!relatedAttention ||
          row.status === "blocked" || row.status === "in_review" || !!segments.length || !!waits.length || !row.issues.length);
        const work = [...ids]
          .flatMap((id) => grouped.get(id) ?? [])
          .filter((job) => !job.project_id || job.project_id === p.id);
        if (!visible && !work.length) return [];
        for (const segment of segments) {
          if (!isRunning(segment)) continue;
          // The timeline can group several issue conversations under a root or research node.
          const issue = row.issues.find((i) => i.id === segment.issue_id);
          if (issue) {
            running.push({
              id: segment.id,
              agent: segment.label,
              start: segment.start,
              project: p.title,
              issue,
            });
          }
        }
        const live = work.filter(isActiveJob);
        const operation = operationalState({
          running: segments.some(isRunning) || live.some((job) => job.status === "running"),
          waiting: currentWaits.length > 0,
          queued: segments.some((segment) => segment.kind === "run" && !segment.end &&
            !currentWaits.some((wait) => wait.id === segment.id)) || live.some((job) => job.status !== "running"),
          complete: complete && snapshot.waits_complete === true && !snapshot.truncated,
        });
        const active = row.active || !!live.length || !!currentWaits.length;
        const flags = { all: true, mine: row.needs_me, active, done: row.completed };
        for (const key of filters) if (flags[key]) counts[key]++;
        for (const job of live) {
          if (activeJobs.has(job.id)) continue;
          activeJobs.set(job.id, {
            ...job,
            project_title: p.title,
            issue_title: job.issue_title || row.issues.find((issue) => issue.id === job.owner_issue_id)?.title || row.title,
          });
        }
        return [{ ...row, visible, related_attention: relatedAttention, segments, waits, operation, jobs: work, flags }];
      });
      return { ...p, rows, pulse: pulse(rows, p.last_progress?.at) };
    });
  // The list also covers conversations that have no row, such as a project manager's.
  const mentions = (snapshot.mentions ?? [])
    .filter((m) => !project || m.project_id === project)
    .map((m) => ({ ...m, project: snapshot.projects.find((p) => p.id === m.project_id)?.title }));
  if (snapshot.mentions) counts.mine = mentions.length;
  running.sort((a, b) => Date.parse(a.start) - Date.parse(b.start) || a.id.localeCompare(b.id));
  counts.computing = activeJobs.size;
  return { projects, counts, now, running, mentions, activeJobs: sortJobs([...activeJobs.values()]) };
}

export type MentionItem = ReturnType<typeof summarize>["mentions"][number];
export type Work = ProgressRow & { waits: AgentWaitingEvent[]; operation: OperationalState; jobs: ComputeJob[]; flags: Record<Filter, boolean> };

// Only observations with a real start can form an interval. A current
// directory lock still contributes to the row state without a fabricated bar.
export function waitIntervals(work: Work, now: number, range: Range) {
  const since = now - windows[range] * day;
  return work.waits.flatMap((wait) => {
    const start = Date.parse(wait.since ?? "");
    const end = wait.until ? Date.parse(wait.until) : now;
    return start <= now && end >= start && end >= since
      ? [{ wait, start: Math.max(start, since), end: Math.min(end, now) }] : [];
  });
}
export type Span = { start: number; end: number; job: boolean; live: boolean; failed: boolean; runs: number };

// Recorded execution inside the window, oldest first. Queued work has not executed yet.
export function spans(work: Work, now: number, range: Range): Span[] {
  const since = now - windows[range] * day;
  const out: Span[] = [];
  const add = (from: string | undefined, to: string | undefined, rest: Omit<Span, "start" | "end" | "runs">) => {
    const start = Date.parse(from ?? "");
    const end = to ? Date.parse(to) : rest.live ? now : start;
    if (start <= now && end >= start && end >= since)
      out.push({ ...rest, start: Math.max(start, since), end: Math.min(now, end), runs: 1 });
  };
  for (const s of work.segments)
    if (s.kind === "run" && (s.end || isRunning(s)))
      add(s.start, s.end, { job: false, live: isRunning(s), failed: s.status === "failed" });
  for (const j of work.jobs)
    if (j.status !== "queued" && j.started_at) add(j.started_at, j.completed_at, { job: true, live: j.status === "running", failed: j.status === "failed" });
  return out.sort((a, b) => a.start - b.start);
}

export const busy = (list: Span[]) => list.reduce((sum, s) => sum + s.end - s.start, 0);

// Runs a few minutes apart read as one stretch of work. Failures and live runs stay separate.
export function stretches(list: Span[], range: Range): Span[] {
  const gap = (windows[range] * day) / 96;
  const out: Span[] = [];
  for (const s of list) {
    const last = out[out.length - 1];
    if (last && last.live === s.live && last.failed === s.failed && s.start - last.end <= gap) {
      last.end = Math.max(last.end, s.end);
      last.runs++;
    } else out.push({ ...s });
  }
  return out;
}

export const slots = 72;
// Work done in each slice of the window: 1 is one run for the whole slice, 2 is two at once.
export function density(list: Span[], now: number, range: Range) {
  const size = (windows[range] * day) / slots;
  const since = now - windows[range] * day;
  const out = Array.from({ length: slots }, () => 0);
  for (const s of list) {
    const first = Math.max(0, Math.floor((s.start - since) / size));
    for (let i = first; i < slots && since + i * size <= s.end; i++) {
      const from = since + i * size;
      out[i]! += Math.max(0, Math.min(s.end, from + size) - Math.max(s.start, from)) / size;
      // However short, a run that happened must be visible.
      out[i] = Math.max(out[i]!, 0.15);
    }
  }
  return out;
}

// Open on 12 hours when at least three quarters of the last day's work happened there.
export function openingRange(snapshot: WorkspaceProgress): Range {
  const now = Date.parse(snapshot.as_of);
  const recent = (since: number) =>
    snapshot.projects
      .flatMap((p) => p.rows.flatMap((row) => row.segments))
      .reduce((sum, s) => {
        if (s.kind !== "run" || (!s.end && !isRunning(s))) return sum;
        const end = s.end ? Date.parse(s.end) : now;
        return sum + Math.max(0, end - Math.max(since, Date.parse(s.start)));
      }, 0);
  const all = recent(now - day);
  return all > 0 && recent(now - day / 2) >= 0.75 * all ? "12h" : "24h";
}

// A row earns a place on the timeline by having something on it.
export const isRecorded = (work: Work) => work.segments.length > 0 || work.jobs.length > 0 || work.waits.length > 0;

export type ProjectWork = ReturnType<typeof summarize>["projects"][number];

// What a project is doing now, and when it last moved. An issue left "in progress"
// or a queued run is not execution: only a running task or a running job counts.
function pulse(rows: Work[], known?: string) {
  let runs = 0;
  let jobs = 0;
  let queued = false;
  let waits = 0;
  let waitingSince = -Infinity;
  let began = -Infinity;
  let last = known ? Date.parse(known) : -Infinity;
  const at = (date?: string) => (date ? Date.parse(date) || -Infinity : -Infinity);
  for (const row of rows) {
    for (const wait of row.waits) {
      if (!wait.until) {
        waits++;
        waitingSince = Math.max(waitingSince, at(wait.since));
      }
      last = Math.max(last, at(wait.since), at(wait.until));
    }
    for (const s of row.segments) {
      if (isRunning(s)) {
        runs++;
        began = Math.max(began, at(s.start));
      } else if (s.kind === "run" && !s.end) {
        queued = true;
        continue;
      }
      last = Math.max(last, at(s.start), at(s.end));
    }
    for (const job of row.jobs) {
      if (job.status === "running") {
        jobs++;
        began = Math.max(began, at(job.started_at || job.created_at));
      } else if (isActiveJob(job)) {
        queued = true;
        continue;
      }
      last = Math.max(last, at(job.started_at), at(job.completed_at));
    }
  }
  return { runs, jobs, queued, waits, waitingSince, live: runs + jobs > 0, began, last };
}

// Running projects first, newest start on top, then by latest progress. Times compare by the
// minute. Equal projects keep the order of the response, which is title then ID.
export function rankProjects<T extends Pick<ProjectWork, "pulse">>(projects: T[]) {
  const minute = (time: number) => Math.floor(time / 60_000);
  const by = (a: number, b: number) => (a === b ? 0 : b > a ? 1 : -1);
  return [...projects].sort(
    (a, b) =>
      Number(b.pulse.live) - Number(a.pulse.live) ||
      (a.pulse.live
        ? by(minute(a.pulse.began), minute(b.pulse.began))
        : Number(b.pulse.waits > 0) - Number(a.pulse.waits > 0) ||
          by(minute(a.pulse.waits ? a.pulse.waitingSince : a.pulse.last), minute(b.pulse.waits ? b.pulse.waitingSince : b.pulse.last))),
  );
}

// What needs the viewer, then what is running. The rest is ordered by time spent.
function priority(work: Work) {
  if (work.needs_me) return 0;
  return work.operation === "running" ? 1 : work.operation === "resource_waiting" ? 2 : work.operation === "queued" ? 3 : 4;
}

export const staleDays = { min: 14, max: 90, limit: 3 } as const;

// Needs facts from outside the time window. Without them the answer is "unknown", never "stale".
export function isStale(p: ProjectWork, now: number) {
  const age = now - Date.parse(p.last_progress?.at ?? "");
  return (
    !!p.open &&
    (p.status === "planned" || p.status === "in_progress") &&
    !p.rows.some(isRecorded) &&
    age >= staleDays.min * day &&
    age <= staleDays.max * day
  );
}

// Rank the latest snapshot independently of manual expansion and scroll state.
export function arrange(
  projects: ProjectWork[],
  now: number,
  range: Range,
  hidden: (p: ProjectWork) => boolean,
) {
  const ranked = rankProjects(projects);
  // Within a priority, the work that took the most time comes first.
  const sorted = (rows: Work[]) =>
    rows
      .map((row) => ({ row, rank: priority(row), time: busy(spans(row, now, range)) }))
      .sort((a, b) => a.rank - b.rank || b.time - a.time)
      .map(({ row }) => row.id);
  return {
    projects: ranked.map((p) => p.id),
    rows: ranked.flatMap((p) => sorted(p.rows)),
    stale: ranked
      .filter((p) => isStale(p, now) && !hidden(p))
      .slice(0, staleDays.limit)
      .map((p) => p.id),
  };
}

export function inOrder<T extends { id: string }>(items: T[], order: string[]) {
  const index = new Map(order.map((id, i) => [id, i]));
  return [...items].sort((a, b) => (index.get(a.id) ?? index.size) - (index.get(b.id) ?? index.size));
}
