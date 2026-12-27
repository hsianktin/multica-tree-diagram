// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ComputeJob } from "@multica/core/compute";
import {
  fingerprintSummary,
  formatBytes,
  formatDuration,
  formatRate,
  chartLines,
  hostCpuBar,
  hostDiskBar,
  hostMemoryBar,
  jobPercent,
  sortJobs,
  sparklinePoints,
  summarizeIssueJobs,
  trendTone,
} from "./compute-model";

const GiB = 1024 ** 3;

function job(over: Partial<ComputeJob>): ComputeJob {
  return {
    id: "j",
    workload: "sim",
    class: "test",
    status: "running",
    owner_issue_id: "i",
    owner_agent_id: "a",
    created_at: "2026-11-15T00:00:00Z",
    cancel_pending: false,
    dirty: false,
    ...over,
  };
}

function progress(percent: number | undefined, trend = "steady") {
  return { done: 1, percent, rate_short: 1, rate_long: 1, rate_early: 1, rate_slope_per_hour: 0, trend, rate_series: [] };
}

describe("formatting", () => {
  it("formats bytes, durations and rates", () => {
    expect(formatBytes(0)).toBe("0 B");
    expect(formatBytes(1536)).toBe("1.5 KiB");
    expect(formatBytes(3 * GiB)).toBe("3.0 GiB");
    expect(formatDuration(undefined)).toBe("—");
    expect(formatDuration(42)).toBe("42s");
    expect(formatDuration(3725)).toBe("1h 2m");
    expect(formatDuration(3 * 86400 + 7200)).toBe("3d 2h");
    expect(formatRate(2.5, "steps")).toBe("2.5 steps/s");
    expect(formatRate(0.05, "steps")).toBe("3.0 steps/min");
    expect(formatRate(0.0001, "steps")).toBe("0.36 steps/h");
    expect(formatRate(0)).toBe("0 units/s");
  });
});

describe("hostMemoryBar", () => {
  it("splits RAM into other, jobs, reserved and free", () => {
    const bar = hostMemoryBar({
      cpus: 12, mem_total_bytes: 64 * GiB, mem_available_bytes: 40 * GiB, load1: 0,
      disk_total_bytes: 0, disk_free_bytes: 0, jobs_running: 1, jobs_queued: 0,
      jobs_rss_bytes: 8 * GiB, reserved_bytes: 10 * GiB, jobs_cores: 1,
    });
    expect(bar.other).toBeCloseTo(16 / 64);
    expect(bar.jobs).toBeCloseTo(8 / 64);
    expect(bar.reserved).toBeCloseTo(10 / 64);
    expect(bar.free).toBeCloseTo(30 / 64);
  });

  it("clamps inconsistent reports and handles a missing total", () => {
    const bar = hostMemoryBar({
      cpus: 1, mem_total_bytes: 10, mem_available_bytes: 20, load1: 0, disk_total_bytes: 0,
      disk_free_bytes: 0, jobs_running: 0, jobs_queued: 0, jobs_rss_bytes: 50, reserved_bytes: 50, jobs_cores: 0,
    });
    expect(bar.other + bar.jobs + bar.reserved + bar.free).toBeCloseTo(1);
    expect(
      hostMemoryBar({
        cpus: 1, mem_total_bytes: 0, mem_available_bytes: 0, load1: 0, disk_total_bytes: 0,
        disk_free_bytes: 0, jobs_running: 0, jobs_queued: 0, jobs_rss_bytes: 0, reserved_bytes: 0, jobs_cores: 0,
      }).total,
    ).toBe(0);
  });
});

describe("summarizeIssueJobs", () => {
  it("counts jobs and averages active progress", () => {
    const s = summarizeIssueJobs([
      job({ id: "1", progress: progress(20) }),
      job({ id: "2", progress: progress(66, "slowing") }),
      job({ id: "3", status: "queued" }),
      job({ id: "4", status: "succeeded", progress: progress(100) }),
    ]);
    expect(s).toMatchObject({ running: 2, queued: 1, finished: 1, failed: 0, worstTrend: "slowing" });
    expect(s?.percent).toBeCloseTo(43);
  });

  it("returns null without jobs and reports stalled as the worst trend", () => {
    expect(summarizeIssueJobs([])).toBeNull();
    const s = summarizeIssueJobs([job({ progress: progress(10, "slowing") }), job({ progress: progress(10, "stalled") })]);
    expect(s?.worstTrend).toBe("stalled");
  });
});

describe("misc", () => {
  it("derives percent from done/total when percent is absent", () => {
    expect(jobPercent(job({ progress: { ...progress(undefined), done: 3, total: 4 } }))).toBe(75);
    expect(jobPercent(job({}))).toBeUndefined();
  });

  it("maps trends to tones with a default", () => {
    expect(trendTone("steady")).toBe("success");
    expect(trendTone("slowing")).toBe("warning");
    expect(trendTone("stalled")).toBe("destructive");
    expect(trendTone("something-new")).toBe("muted");
  });

  it("builds sparkline points and needs two values", () => {
    expect(sparklinePoints([1], 10, 10)).toBe("");
    expect(sparklinePoints([0, 2], 10, 10)).toBe("0.0,10.0 10.0,0.0");
  });

  it("sorts running, then queued, then newest finished", () => {
    const ids = sortJobs([
      job({ id: "old-done", status: "succeeded", created_at: "2026-01-01" }),
      job({ id: "queued", status: "queued" }),
      job({ id: "new-done", status: "failed", created_at: "2026-02-01" }),
      job({ id: "running" }),
    ]).map((j) => j.id);
    expect(ids).toEqual(["running", "queued", "new-done", "old-done"]);
  });
});

describe("fingerprintSummary", () => {
  const fp = {
    cpu_model: "AMD Ryzen 9 7945HX",
    isa_level: "x86-64-v4",
    glibc: "2.39",
    tools: { node: "22.11.0", julia: "1.11.3", python3: "3.12.3", ruby: "3.3" },
  };
  it("lists CPU for hosts, then ISA level, known tools in a fixed order and glibc", () => {
    expect(fingerprintSummary(fp, true)).toBe(
      "AMD Ryzen 9 7945HX · x86-64-v4 · julia 1.11.3 · python3 3.12.3 · node 22.11.0 · glibc 2.39",
    );
    expect(fingerprintSummary(fp, false)).toBe("x86-64-v4 · julia 1.11.3 · python3 3.12.3 · node 22.11.0 · glibc 2.39");
  });
  it("is empty when nothing is known", () => {
    expect(fingerprintSummary({ tools: {} }, true)).toBe("");
  });
});

describe("host CPU and disk bars", () => {
  const base = {
    cpus: 12, mem_total_bytes: 0, mem_available_bytes: 0, load1: 7.5, disk_total_bytes: 100, disk_free_bytes: 25,
    jobs_running: 2, jobs_queued: 0, jobs_rss_bytes: 0, reserved_bytes: 0, jobs_cores: 3,
  };

  it("splits cores into compute reservations, other load and free", () => {
    const bar = hostCpuBar(base);
    expect(bar.total).toBe(12);
    expect(bar.jobs).toBeCloseTo(3 / 12);
    expect(bar.other).toBeCloseTo(4.5 / 12);
    expect(bar.free).toBeCloseTo(4.5 / 12);
  });

  it("clamps an overloaded or reservation-only host", () => {
    expect(hostCpuBar({ ...base, load1: 40 })).toMatchObject({ jobs: 0.25, other: 0.75, free: 0 });
    expect(hostCpuBar({ ...base, load1: 1 })).toMatchObject({ jobs: 0.25, other: 0, free: 0.75 });
    expect(hostCpuBar({ ...base, cpus: 0 }).total).toBe(0);
  });

  it("splits the artifact disk into used and free", () => {
    expect(hostDiskBar(base)).toMatchObject({ total: 100, other: 0.75, free: 0.25 });
    expect(hostDiskBar({ ...base, disk_free_bytes: 500 })).toMatchObject({ other: 0, free: 1 });
    expect(hostDiskBar({ ...base, disk_total_bytes: 0 }).total).toBe(0);
  });
});

describe("chartLines", () => {
  it("draws every series on one scale from zero", () => {
    const { max, lines } = chartLines([[0, 5, 10], [10, 0, 0]], 100, 20);
    expect(max).toBe(10);
    expect(lines).toEqual(["0.0,20.0 50.0,10.0 100.0,0.0", "0.0,0.0 50.0,20.0 100.0,20.0"]);
  });

  it("skips a series that cannot be drawn and survives all zeros", () => {
    const { max, lines } = chartLines([[1], [0, 0], [1, Number.NaN]], 10, 10);
    expect(max).toBe(1);
    expect(lines).toEqual(["", "0.0,10.0 10.0,10.0", ""]);
  });
});
