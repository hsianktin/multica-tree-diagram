// @vitest-environment jsdom

// Wiring and named regressions for the compute view. Formatting, the RAM
// split and the issue summary are tested once in compute-model.test.ts.

import type { ReactNode } from "react";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { ComputeSnapshot } from "@multica/core/compute";
import { renderWithI18n } from "../test/i18n";

vi.mock("@multica/core/api", () => ({
  api: {
    listCompute: vi.fn(),
    cancelComputeJob: vi.fn(),
    getIssue: vi.fn(),
  },
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    projectDetail: (id: string) => `/acme/projects/${id}`,
    compute: () => "/acme/compute",
    computeJob: (id: string) => `/acme/compute?job=${id}`,
    issueDetail: (id: string) => `/acme/issues/${id}`,
  }),
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (_ws: string, id: string) => ({
    queryKey: ["issue", id],
    queryFn: async () => ({ id, identifier: "DEMO1-7", title: "Simulate" }),
  }),
}));

const navigation = vi.hoisted(() => ({ searchParams: new URLSearchParams() }));

vi.mock("../navigation", () => ({
  useOptionalNavigation: () => navigation,
  AppLink: ({ children, href, ...rest }: { children: ReactNode; href: string } & Record<string, unknown>) => (
    <a href={href} {...(rest as object)}>
      {children}
    </a>
  ),
}));

import { ProjectComputeActivity } from "./compute-activity";
import { ComputePage } from "./compute-page";
import { ComputePopover } from "./compute-popover";

const GiB = 1024 ** 3;

const SNAPSHOT: ComputeSnapshot = {
  hosts: [
    {
      daemon_id: "d1",
      daemon_ids: ["d1"],
      hostname: "demo1",
      reported_at: new Date().toISOString(),
      online: true,
      compute_only: false,
      accepts_placement: false,
      host: {
        cpus: 12, mem_total_bytes: 62 * GiB, mem_available_bytes: 40 * GiB, load1: 2.5,
        disk_total_bytes: 1000 * GiB, disk_free_bytes: 400 * GiB, jobs_running: 1, jobs_queued: 1,
        jobs_rss_bytes: 6 * GiB, reserved_bytes: 4 * GiB, jobs_cores: 4, compute_only: false,
      },
    },
    {
      daemon_id: "d2",
      daemon_ids: ["d2"],
      hostname: "lab-b",
      reported_at: new Date().toISOString(),
      online: true,
      compute_only: true,
      accepts_placement: true,
      shared_root: "/mnt/storage",
      host: {
        cpus: 32, mem_total_bytes: 60 * GiB, mem_available_bytes: 50 * GiB, load1: 0.2,
        disk_total_bytes: 1000 * GiB, disk_free_bytes: 800 * GiB, jobs_running: 0, jobs_queued: 0,
        jobs_rss_bytes: 0, reserved_bytes: 0, jobs_cores: 0, compute_only: true,
        fingerprint: { cpu_model: "AMD Ryzen 9 7945HX", isa_level: "x86-64-v4", tools: { julia: "1.11.3" } },
      },
    },
  ],
  jobs: [
    {
      id: "job-run-0001", workload: "lineage-sim", class: "production", status: "running",
      owner_issue_id: "issue-1", owner_agent_id: "agent-1", owner_agent_name: "pi-research",
      issue_assignee_agent_id: "agent-2", issue_assignee_agent_name: "codex-demo1",
      created_at: "2026-11-15T10:00:00Z", cancel_pending: false, hostname: "demo1",
      progress: {
        done: 430, total: 1000, unit: "steps", percent: 43, rate_short: 0.5, rate_long: 0.6,
        rate_early: 0.9, rate_slope_per_hour: -0.2, eta_seconds: 1140, trend: "slowing",
        rate_series: [{ t: "a", rate: 0.9 }, { t: "b", rate: 0.7 }, { t: "c", rate: 0.5 }],
      },
      resources: {
        cpu_util: 3.9, rss_bytes: 6 * GiB, read_bytes_per_s: 0, write_bytes_per_s: 2 * 1024 * 1024,
        processes: 5, peak_rss_bytes: 7 * GiB, cpu_seconds: 3600, wall_seconds: 950, write_bytes: 0,
        output_bytes: 0, series: [],
      },
      prediction: { peak_rss_bytes: 10 * GiB, cores: 4, disk_bytes: 0, wall_seconds: 2400 },
      code_revision: "4cf128e8a1b2c3d4", dirty: true,
      fingerprint: { isa_level: "x86-64-v3", tools: { julia: "1.11.3" } },
    },
    {
      id: "job-q-0002", workload: "lineage-sim", class: "production", status: "queued",
      owner_issue_id: "issue-2", owner_agent_id: "agent-1", owner_agent_name: "pi-research",
      created_at: "2026-11-15T11:00:00Z", cancel_pending: false, dirty: false,
      admission: { decision: "waiting", reason: "needs 30 GiB RAM; headroom now 12 GiB" },
    },
    {
      id: "job-done-0003", workload: "kernel-check", class: "test", status: "succeeded",
      owner_issue_id: "issue-1", owner_agent_id: "agent-2", owner_agent_name: "codex-demo1",
      created_at: "2026-11-14T10:00:00Z", cancel_pending: false, dirty: false, hostname: "lab-b",
      placement: {
        pending: false, reason: "requested host lab-b", shared_workdir: "/mnt/storage/proj",
        staging: { files: 12, bytes: 3 * 1024 * 1024, skipped: 0, seconds: 2 },
        copy_back: { files: 3, bytes: 4096, skipped: 9, seconds: 1 },
      },
    },
  ],
};

function renderWithQuery(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

beforeEach(() => {
  vi.mocked(api.listCompute).mockResolvedValue(SNAPSHOT);
  vi.mocked(api.cancelComputeJob).mockResolvedValue(null);
});

afterEach(() => {
  navigation.searchParams = new URLSearchParams();
  cleanup();
  vi.clearAllMocks();
});

describe("ComputePage", () => {
  it("shows each host and each job with progress, trend, resources and owner", async () => {
    renderWithQuery(<ComputePage />);
    expect(await screen.findByText("demo1", { selector: "span" })).toBeTruthy();
    const jobs = await screen.findAllByTestId("compute-job");
    expect(jobs).toHaveLength(3);
    const running = jobs[0]!;
    expect(running.textContent).toContain("lineage-sim");
    expect(running.textContent).toContain("43%");
    expect(running.textContent).toContain("430 / 1000 steps");
    expect(running.textContent).toContain("ETA 19m 0s");
    expect(running.textContent).toContain("slowing");
    expect(running.textContent).toContain("390%");
    expect(running.textContent).toContain("pi-research");
    expect(running.textContent).toContain("codex-demo1");
    expect(running.textContent).toContain("predicted 10.0 GiB");
    await waitFor(() => expect(running.textContent).toContain("DEMO1-7"));
    expect(running.querySelector('a[href="/acme/issues/issue-1"]')).toBeTruthy();
    // A job placed from another host shows where its inputs came from and
    // how staging and copy-back went; a local job has no such line.
    const placed = jobs[2]!.querySelector('[data-testid="compute-job-placement"]');
    expect(placed?.textContent).toBe(
      "staged from /mnt/storage/proj · staged 12 files (3.0 MiB) in 2s · copied back 3 files (4.0 KiB)",
    );
    expect(placed?.getAttribute("title")).toBe("requested host lab-b");
    expect(running.querySelector('[data-testid="compute-job-placement"]')).toBeNull();
    // The job shows the revision and environment it runs under.
    expect(running.querySelector('[data-testid="compute-job-env"]')?.textContent).toBe(
      "4cf128e8a1b2 (dirty) · x86-64-v3 · julia 1.11.3",
    );
    // A waiting production run explains why it has not started.
    expect(jobs[1]!.textContent).toContain("needs 30 GiB RAM");
    // Finished jobs have no cancel action.
    expect(jobs[2]!.querySelector("button")).toBeNull();
    expect(api.listCompute).toHaveBeenCalledWith({});
  });

  it("marks a compute-only host and shows its environment (DEMO1-1184)", async () => {
    renderWithQuery(<ComputePage />);
    const hosts = await screen.findAllByTestId("compute-host");
    expect(hosts).toHaveLength(2);
    const [demo1, msA2] = hosts as [HTMLElement, HTMLElement];
    expect(demo1.querySelector('[data-testid="compute-host-only"]')).toBeNull();
    expect(msA2.querySelector('[data-testid="compute-host-only"]')?.textContent).toBe("Compute only");
    expect(msA2.querySelector('[data-testid="compute-host-env"]')?.textContent).toBe(
      "AMD Ryzen 9 7945HX · x86-64-v4 · julia 1.11.3",
    );
  });

  it("cancels an active job through the API", async () => {
    renderWithQuery(<ComputePage />);
    const jobs = await screen.findAllByTestId("compute-job");
    fireEvent.click(jobs[0]!.querySelector("button")!);
    await waitFor(() => expect(api.cancelComputeJob).toHaveBeenCalledWith("job-run-0001"));
  });

  it("marks the job named by ?job= so the popover's link lands on it", async () => {
    navigation.searchParams = new URLSearchParams("job=job-done-0003");
    renderWithQuery(<ComputePage />);
    const jobs = await screen.findAllByTestId("compute-job");
    expect(jobs.filter((j) => j.getAttribute("data-selected") === "true").map((j) => j.textContent)).toEqual([
      expect.stringContaining("kernel-check"),
    ]);
  });

  it("shows memory, CPU and disk bars per host", async () => {
    renderWithQuery(<ComputePage />);
    const [demo1] = (await screen.findAllByTestId("compute-host")) as [HTMLElement];
    const bar = (id: string) => demo1.querySelector(`[data-testid="${id}"]`);
    expect(bar("compute-host-ram")?.textContent).toContain("22.0 GiB of 62.0 GiB");
    expect(bar("compute-host-cpu")?.textContent).toContain("compute jobs (4 cores)");
    // 4 of 12 cores reserved by compute; load 2.5 is within them, so no other load.
    const cpuSegments = bar("compute-host-cpu")?.querySelectorAll('[role="img"] > div');
    expect(Array.from(cpuSegments ?? []).map((d) => (d as HTMLElement).style.width)).toEqual(["33.33%"]);
    expect(bar("compute-host-disk")?.textContent).toContain("600 GiB / 1000 GiB");
  });

  it("plots CPU, memory and disk I/O per job and reads values on hover", async () => {
    const series = [0, 1, 2].map((i) => ({
      t: `2026-11-17T10:00:0${i}Z`, cpu_util: [0.5, 3.5, 2][i]!, rss_bytes: (i + 1) * GiB,
      read_bytes_per_s: 0, write_bytes_per_s: [0, 1024, 2048][i]!,
    }));
    const running = { ...SNAPSHOT.jobs[0]!, resources: { ...SNAPSHOT.jobs[0]!.resources!, series } };
    vi.mocked(api.listCompute).mockResolvedValue({ hosts: SNAPSHOT.hosts, jobs: [running] });
    renderWithQuery(<ComputePage />);
    const [job] = (await screen.findAllByTestId("compute-job")) as [HTMLElement];
    const chart = (id: string) => job.querySelector(`[data-testid="${id}"]`) as HTMLElement;
    // At rest each chart reads its latest sample and its scale maximum.
    expect(chart("compute-chart-cpu-value").textContent).toBe("200%");
    expect(chart("compute-chart-cpu").textContent).toContain("max 350%");
    expect(chart("compute-chart-ram-value").textContent).toBe("3.0 GiB");
    expect(chart("compute-chart-disk-value").textContent).toBe("write 2.0 KiB/s · read 0 B/s");
    const svg = chart("compute-chart-cpu").querySelector("svg")!;
    svg.getBoundingClientRect = () => ({ left: 0, width: 100, top: 0, height: 40, right: 100, bottom: 40, x: 0, y: 0, toJSON: () => ({}) });
    fireEvent.mouseMove(svg, { clientX: 50 });
    expect(chart("compute-chart-cpu-value").textContent).toContain("350%");
    fireEvent.mouseLeave(svg);
    expect(chart("compute-chart-cpu-value").textContent).toBe("200%");
  });

  it("ties the parts of a multi-host gang together (DEMO1-1186)", async () => {
    const base = { owner_issue_id: "issue-1", owner_agent_id: "agent-1", created_at: "2026-11-17T10:00:00Z", cancel_pending: false, dirty: false, status: "running", workload: "fit" };
    const members = [
      { job_id: "a1b2c3d4-w1", host: "LAB-B", workers: 8 },
      { job_id: "e5f6a7b8-w2", host: "demo1", workers: 4 },
    ];
    vi.mocked(api.listCompute).mockResolvedValue({
      hosts: SNAPSHOT.hosts,
      jobs: [
        { ...base, id: "9f8e7d6c-m", class: "test", hostname: "demo1", gang: { id: "0badc0de-gang", role: "master", master_job_id: "9f8e7d6c-m", master_host: "demo1", members } },
        { ...base, id: "a1b2c3d4-w1", class: "worker", workload: "fit/workers", hostname: "LAB-B", gang: { id: "0badc0de-gang", role: "worker", master_job_id: "9f8e7d6c-m", master_host: "demo1", members, workers: 8 } },
      ],
    });
    renderWithQuery(<ComputePage />);
    const jobs = await screen.findAllByTestId("compute-job");
    expect(jobs[0]!.querySelector('[data-testid="compute-job-gang"]')?.textContent).toBe(
      "gang 0badc0de master · 12 workers: 8 on LAB-B, 4 on demo1",
    );
    expect(jobs[1]!.querySelector('[data-testid="compute-job-gang"]')?.textContent).toBe(
      "gang 0badc0de · 8 julia workers for master 9f8e7d6c on demo1",
    );
    expect(jobs[1]!.textContent).toContain("worker");
  });

  it("shows an empty state when no daemon reported jobs", async () => {
    vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: [] });
    renderWithQuery(<ComputePage />);
    expect(await screen.findByText("No compute jobs")).toBeTruthy();
  });
});

describe("ComputePopover", () => {
  it("summarises the issue's jobs and lists them, each linking to its details", async () => {
    vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: SNAPSHOT.jobs });
    renderWithQuery(<ComputePopover wsId="ws-1" scope={{ issueId: "issue-1" }} />);
    const trigger = await screen.findByTestId("compute-popover-trigger");
    expect(trigger.textContent).toBe("1 running · 1 queued · 43%");
    expect(api.listCompute).toHaveBeenCalledWith({ issueId: "issue-1" });

    fireEvent.click(trigger);
    const rows = await screen.findAllByTestId("compute-popover-job");
    // Active first, then finished; each row opens that job on the compute view.
    expect(rows.map((r) => r.getAttribute("href"))).toEqual([
      "/acme/compute?job=job-run-0001",
      "/acme/compute?job=job-q-0002",
      "/acme/compute?job=job-done-0003",
    ]);
    expect(rows[0]!.textContent).toContain("lineage-sim");
    expect(rows[0]!.textContent).toContain("43%");
    expect(rows[0]!.textContent).toContain("slowing");
    expect(rows[0]!.textContent).toContain("ETA 19m 0s");
    // A job on the issue itself omits the issue; one on a sub-issue names it.
    expect(rows[0]!.textContent).not.toContain("DEMO1-7");
    await waitFor(() => expect(rows[1]!.textContent).toContain("DEMO1-7"));
    expect(screen.getByText("Open compute view").getAttribute("href")).toBe("/acme/compute");
  });

  it("scopes a project's popover to the project", async () => {
    vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: [SNAPSHOT.jobs[0]!] });
    renderWithQuery(<ComputePopover wsId="ws-1" scope={{ projectId: "project-1" }} />);
    const trigger = await screen.findByTestId("compute-popover-trigger");
    expect(trigger.getAttribute("aria-label")).toBe("Compute jobs in this project: 1 running · 43%");
    expect(api.listCompute).toHaveBeenCalledWith({ projectId: "project-1" });
    fireEvent.click(trigger);
    const [row] = await screen.findAllByTestId("compute-popover-job");
    await waitFor(() => expect(row!.textContent).toContain("DEMO1-7"));
  });

  it("renders nothing without jobs", async () => {
    vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: [] });
    const { container } = renderWithQuery(<ComputePopover wsId="ws-1" scope={{ issueId: "issue-9" }} />);
    await waitFor(() => expect(api.listCompute).toHaveBeenCalled());
    expect(container.querySelector("[data-testid=compute-popover-trigger]")).toBeNull();
  });
});

it("shows project compute activity with the owning node and recent results", async () => {
  vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: [
    { ...SNAPSHOT.jobs[0]!, project_id: "project-1", node_id: "n", node_title: "Estimate" },
    { ...SNAPSHOT.jobs[2]!, workload: "recent", completed_at: new Date().toISOString() },
    { ...SNAPSHOT.jobs[2]!, id: "old", workload: "old result", completed_at: "2000-01-01" },
  ] });
  renderWithQuery(<ProjectComputeActivity wsId="ws-1" projectId="project-1" />);
  expect(await screen.findByRole("link", { name: "Estimate" })).toHaveAttribute("href", "/acme/projects/project-1?view=tree&node=n");
  expect(api.listCompute).toHaveBeenCalledWith({ projectId: "project-1" });
  expect(screen.getByRole("link", { name: /lineage-sim.*43%/ })).toHaveAttribute("href", "/acme/compute?job=job-run-0001");
  expect(screen.getByText("recent")).toBeVisible();
  expect(screen.queryByText("old result")).toBeNull();
});
