import type { ComputeFingerprint, ComputeHost, ComputeJob, ComputeRatePoint } from "@multica/core/compute";

// Pure presentation helpers for the compute view. Canonical tests live in
// compute-model.test.ts; the component suite only checks wiring.

export function isActiveJob(job: Pick<ComputeJob, "status">): boolean {
  return job.status === "running" || job.status === "queued";
}

export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let value = n;
  let i = 0;
  while (value >= 1024 && i < units.length - 1) {
    value /= 1024;
    i++;
  }
  return `${value >= 100 || i === 0 ? Math.round(value) : value.toFixed(1)} ${units[i]}`;
}

export function formatDuration(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return "—";
  const s = Math.round(seconds);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h ${m % 60}m`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

/** A rate in units/s, shown per minute or hour when it is slow. */
export function formatRate(rate: number, unit = "units"): string {
  if (!Number.isFinite(rate) || rate <= 0) return `0 ${unit}/s`;
  const fmt = (v: number) => (v >= 100 ? Math.round(v).toString() : v >= 10 ? v.toFixed(1) : v.toPrecision(2));
  if (rate >= 1) return `${fmt(rate)} ${unit}/s`;
  if (rate * 60 >= 1) return `${fmt(rate * 60)} ${unit}/min`;
  return `${fmt(rate * 3600)} ${unit}/h`;
}

export function jobPercent(job: { progress?: { done: number; total?: number; percent?: number } }): number | undefined {
  const p = job.progress;
  if (!p) return undefined;
  if (typeof p.percent === "number") return Math.max(0, Math.min(100, p.percent));
  if (p.total && p.total > 0) return Math.max(0, Math.min(100, (100 * p.done) / p.total));
  return undefined;
}

export type Tone = "success" | "warning" | "destructive" | "muted";

export function trendTone(trend: string | undefined): Tone {
  switch (trend) {
    case "steady":
      return "success";
    case "slowing":
      return "warning";
    case "stalled":
      return "destructive";
    default:
      return "muted";
  }
}

export function statusTone(job: Pick<ComputeJob, "status" | "cancel_pending">): Tone {
  if (job.cancel_pending) return "warning";
  switch (job.status) {
    case "running":
    case "succeeded":
      return "success";
    case "queued":
      return "warning";
    case "failed":
      return "destructive";
    default:
      return "muted";
  }
}

export interface HostBar {
  total: number;
  /** Fractions of total, summing to ≤ 1. */
  other: number;
  jobs: number;
  reserved: number;
  free: number;
}

/**
 * Splits RAM into what other processes use, what compute jobs use now, what
 * running jobs are still predicted to grow into (reserved), and what is free.
 */
export function hostMemoryBar(host: ComputeHost["host"]): HostBar {
  const total = host.mem_total_bytes;
  if (!(total > 0)) return { total: 0, other: 0, jobs: 0, reserved: 0, free: 0 };
  const available = Math.max(0, Math.min(total, host.mem_available_bytes));
  const used = total - available;
  const jobs = Math.max(0, Math.min(used, host.jobs_rss_bytes));
  const other = used - jobs;
  const reserved = Math.max(0, Math.min(available, host.reserved_bytes));
  const free = available - reserved;
  return { total, other: other / total, jobs: jobs / total, reserved: reserved / total, free: free / total };
}

/**
 * CPU as fractions of the host's cores: cores reserved by running compute
 * jobs, load from everything else (1-min load average beyond those
 * reservations), and the rest free. `total` is the core count.
 */
export function hostCpuBar(host: ComputeHost["host"]): HostBar {
  const total = host.cpus;
  if (!(total > 0)) return { total: 0, other: 0, jobs: 0, reserved: 0, free: 0 };
  const jobs = Math.max(0, Math.min(total, host.jobs_cores));
  const other = Math.max(0, Math.min(total - jobs, host.load1 - jobs));
  return { total, other: other / total, jobs: jobs / total, reserved: 0, free: (total - jobs - other) / total };
}

/** The artifact filesystem as used and free fractions; `total` is its size. */
export function hostDiskBar(host: ComputeHost["host"]): HostBar {
  const total = host.disk_total_bytes;
  if (!(total > 0)) return { total: 0, other: 0, jobs: 0, reserved: 0, free: 0 };
  const free = Math.max(0, Math.min(total, host.disk_free_bytes));
  return { total, other: (total - free) / total, jobs: 0, reserved: 0, free: free / total };
}

/**
 * Polyline points for several series drawn on one shared scale from 0 to
 * the largest value, so two lines of the same unit stay comparable.
 * Returns the scale maximum with one points string per series ("" when a
 * series has fewer than two finite values).
 */
export function chartLines(series: number[][], width: number, height: number): { max: number; lines: string[] } {
  const all = series.flat().filter((v) => Number.isFinite(v));
  const max = Math.max(0, ...all) || 1;
  const lines = series.map((values) => {
    if (values.length < 2 || values.some((v) => !Number.isFinite(v))) return "";
    const step = width / (values.length - 1);
    return values
      .map((v, i) => `${(i * step).toFixed(1)},${(height - (Math.max(0, v) / max) * height).toFixed(1)}`)
      .join(" ");
  });
  return { max, lines };
}

export interface IssueComputeSummary {
  running: number;
  queued: number;
  finished: number;
  failed: number;
  /** Mean progress of active jobs that report one. */
  percent?: number;
  worstTrend?: "slowing" | "stalled";
}

export function summarizeIssueJobs(jobs: ComputeJob[]): IssueComputeSummary | null {
  if (jobs.length === 0) return null;
  const s: IssueComputeSummary = { running: 0, queued: 0, finished: 0, failed: 0 };
  const percents: number[] = [];
  for (const job of jobs) {
    if (job.status === "running") s.running++;
    else if (job.status === "queued") s.queued++;
    else if (job.status === "failed") s.failed++;
    else s.finished++;
    if (isActiveJob(job)) {
      const p = jobPercent(job);
      if (p !== undefined) percents.push(p);
      const trend = job.progress?.trend;
      if (trend === "stalled") s.worstTrend = "stalled";
      else if (trend === "slowing" && s.worstTrend !== "stalled") s.worstTrend = "slowing";
    }
  }
  if (percents.length > 0) s.percent = percents.reduce((a, b) => a + b, 0) / percents.length;
  return s;
}

/** SVG polyline points for a series, scaled into width × height. */
export function sparklinePoints(values: number[], width: number, height: number): string {
  const finite = values.filter((v) => Number.isFinite(v));
  if (finite.length < 2) return "";
  const max = Math.max(...finite);
  const min = Math.min(0, ...finite);
  const span = max - min || 1;
  const step = width / (finite.length - 1);
  return finite
    .map((v, i) => `${(i * step).toFixed(1)},${(height - ((v - min) / span) * height).toFixed(1)}`)
    .join(" ");
}

export function rateValues(series: ComputeRatePoint[] | undefined): number[] {
  return (series ?? []).map((p) => p.rate);
}

/** Active first (running before queued), then newest. */
export function sortJobs(jobs: ComputeJob[]): ComputeJob[] {
  const rank = (j: ComputeJob) => (j.status === "running" ? 0 : j.status === "queued" ? 1 : 2);
  return [...jobs].sort((a, b) => rank(a) - rank(b) || b.created_at.localeCompare(a.created_at));
}

const FINGERPRINT_TOOLS = ["julia", "python3", "pypy3", "node"];

/** One-line environment: CPU (hosts only), ISA level, toolchain, glibc. */
export function fingerprintSummary(fp: ComputeFingerprint, withCPU: boolean): string {
  const parts: string[] = [];
  if (withCPU && fp.cpu_model) parts.push(fp.cpu_model);
  if (fp.isa_level) parts.push(fp.isa_level);
  const tools = fp.tools ?? {};
  for (const name of FINGERPRINT_TOOLS) {
    if (tools[name]) parts.push(`${name} ${tools[name]}`);
  }
  if (fp.glibc) parts.push(`glibc ${fp.glibc}`);
  return parts.join(" · ");
}
