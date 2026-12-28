// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ComputeJob } from "@multica/core/compute";
import type { WorkspaceProgress } from "@multica/core/workspace/queries";
import { arrange, busy, density, isStale, openingRange, placement, rankProjects, readFilters, spans, stretches, summarize, waitIntervals } from "./model";

const now = Date.parse("2026-10-08T00:00Z");
const ago = (hours: number) => new Date(now - hours * 3600000).toISOString();
const snapshot: WorkspaceProgress = {
  as_of: ago(0),
  projects: [
    {
      id: "p",
      title: "Project",
      mode: "research",
      completed: 0,
      total: 1,
      rows: [
        {
          kind: "node",
          id: "n",
          title: "Node",
          status: "open",
          visible: false,
          needs_me: false,
          active: false,
          completed: false,
          segments: [],
          issues: [{ id: "i", title: "Linked", status: "todo" }],
        },
      ],
    },
  ],
};
const job: ComputeJob = {
  id: "job",
  workload: "run",
  class: "test",
  owner_issue_id: "i",
  owner_agent_id: "a",
  dirty: false,
  cancel_pending: false,
  status: "running",
  created_at: ago(30),
};

describe("work timeline", () => {
  it("lists each live run on its exact issue, independently of work status and compute", () => {
    const data = structuredClone(snapshot);
    const row = data.projects[0]!.rows[0]!;
    const run = {
      kind: "run" as const,
      id: "first",
      issue_id: "i",
      status: "running",
      start: ago(30),
      label: "Lin",
    };
    row.visible = row.active = true;
    row.segments = [
      { ...run, id: "second", start: ago(1) },
      ...["dispatched", "queued", "waiting_local_directory", "deferred"].map((status) => ({
        ...run,
        id: status,
        status,
      })),
      { ...run, id: "finished", end: ago(1) },
      { ...run, id: "status", kind: "status" },
      run,
    ];
    const { running } = summarize(data, [job], "24h", "");
    expect(running.map((r) => r.id)).toEqual(["first", "second"]);
    expect(running[0]).toMatchObject({ agent: "Lin", project: "Project", issue: row.issues[0] });
    expect(summarize(data, [], "24h", "other").running).toEqual([]);
    row.segments = [];
    expect(summarize(data, [job], "24h", "").running).toEqual([]);
  });

  it("matches only jobs owned by visible project issues, without double counting", () => {
    const data = summarize(
      snapshot,
      [
        job,
        job,
        { ...job, id: "x", project_id: "elsewhere" },
        { ...job, id: "y", owner_issue_id: "unrelated" },
      ],
      "24h",
      "",
    );
    expect(data.counts).toEqual({ all: 1, active: 1, mine: 0, done: 0, computing: 1 });
    expect(data.projects[0]?.rows[0]?.jobs).toEqual([job]);
    expect(data.activeJobs).toEqual([{ ...job, project_title: "Project", issue_title: "Linked" }]);
    expect(summarize(snapshot, [job], "24h", "other").activeJobs).toEqual([]);
    expect(summarize(snapshot, [job], "24h", "other").projects).toEqual([]);
  });

  it("lists active jobs once per ID, running before queued even across linked rows", () => {
    const data = structuredClone(snapshot);
    const rows = data.projects[0]!.rows;
    rows.push({ ...rows[0]!, id: "second" });
    const result = summarize(data, [
      { ...job, id: "queued", status: "queued", created_at: ago(1) },
      { ...job, id: "done", status: "succeeded", completed_at: ago(1) },
      job,
    ], "24h", "p");
    expect(result.activeJobs.map((item) => item.id)).toEqual(["job", "queued"]);
    expect(result.counts.computing).toBe(2);
  });

  it("a finished job does not settle a node, and old jobs leave the window", () => {
    const finished = { ...job, status: "succeeded", completed_at: ago(25) };
    expect(summarize(snapshot, [finished], "24h", "").counts.all).toBe(0);
    expect(summarize(snapshot, [finished], "3d", "").counts).toMatchObject({
      all: 1,
      active: 0,
      done: 0,
    });
  });

  it("clips overlapping intervals and keeps instantaneous markers", () => {
    expect(placement(ago(30), ago(12), now, "24h")).toEqual({ left: "0%", width: "50%" });
    expect(placement(ago(6), undefined, now, "24h")).toEqual({ left: "75%", width: "25%" });
    expect(placement(ago(12), ago(12), now, "24h")).toEqual({ left: "50%", width: "0%" });
    expect(readFilters(new URLSearchParams("state=unknown&window=all"))).toEqual({
      filter: "all",
      range: undefined,
      project: "",
    });
  });
});

describe("reading order", () => {
  const base = snapshot.projects[0]!;
  type Row = (typeof base.rows)[number];
  const row = (id: string, segments: Row["segments"], extra: Partial<Row> = {}): Row => ({
    ...base.rows[0]!,
    id: "row-" + id,
    issues: [{ id, title: id, status: "todo" }],
    visible: true,
    segments,
    ...extra,
  });
  const run = (start: number, end?: number, status = end === undefined ? "running" : "completed") => ({
    id: "s" + start,
    kind: "run" as const,
    status,
    start: ago(start),
    end: end === undefined ? undefined : ago(end),
  });
  const build = (projects: [string, Row[], object?][], jobs: ComputeJob[] = []) =>
    summarize(
      { ...snapshot, projects: projects.map(([id, rows, extra]) => ({ ...base, id, title: id, rows, ...extra })) },
      jobs,
      "24h",
      "",
    ).projects;
  const ids = (projects: { id: string }[]) => projects.map((p) => p.id).join();

  it("puts running tasks and jobs first; manual status and queued runs do not count", () => {
    const projects = build(
      [
        ["manual", [row("a", [run(3, 2)], { active: true, status: "in_progress" })]],
        ["queued", [row("b", [run(0, undefined, "queued")], { active: true })]],
        ["compute", [row("i", [run(9, 8)])]],
        ["task", [row("d", [run(1)])]],
        ["recent", [row("e", [run(2, 1)])]],
      ],
      [{ ...job, started_at: ago(5) }],
    );
    expect(ids(rankProjects(projects))).toBe("task,compute,recent,manual,queued");
    expect(projects[1]!.pulse).toMatchObject({ live: false, queued: true, last: -Infinity });
    expect(arrange(projects, now, "24h", () => false).projects).toEqual(["task", "compute", "recent", "manual", "queued"]);
  });

  it("excludes later compute starts from a slightly older progress snapshot", () => {
    const [project] = build([["p", [row("i", [])]]], [{ ...job, started_at: ago(-1) }]);
    expect(spans(project!.rows[0]!, now, "24h")).toEqual([]);
  });

  it("measures only execution inside the range, and joins runs minutes apart", () => {
    const work = build([["p", [row("i", [run(13, 11), run(10, 9.95), run(9.9, 9), run(5, 4, "failed"), run(1), run(0.5, undefined, "queued")])]]], [
      { ...job, started_at: ago(2), completed_at: ago(1.5), status: "succeeded" },
    ])[0]!.rows[0]!;
    const list = spans(work, now, "12h");
    expect(busy(list) / 3600000).toBeCloseTo(1 + 0.05 + 0.9 + 1 + 1 + 0.5);
    const runs = stretches(list.filter((s) => !s.job), "12h");
    expect(runs.map((s) => [s.runs, s.failed, s.live])).toEqual([
      [1, false, false],
      [2, false, false],
      [1, true, false],
      [1, false, true],
    ]);
    const slices = density(list, now, "12h");
    expect(slices.slice(0, 6)).toEqual([1, 1, 1, 1, 1, 1]);
    expect(slices[8]).toBe(0);
    expect(slices[12]).toBeGreaterThan(0);
  });

  it("opens on 12 hours only when most of the day's work is there", () => {
    const day = (segments: Row["segments"]) => openingRange({ ...snapshot, projects: [{ ...base, rows: [row("a", segments)] }] });
    expect(day([run(20, 19), run(5, 2)])).toBe("12h");
    expect(day([run(20, 18), run(5, 2)])).toBe("24h");
    expect(day([run(2, undefined, "queued")])).toBe("24h");
    const trimmed = summarize({ ...snapshot, projects: [{ ...base, rows: [row("a", [run(20, 19)], { completed: true })] }] }, [], "12h", "");
    expect(trimmed.projects[0]!.rows).toEqual([]);
  });

  it("a queued job is waiting, and ties within a minute keep the response order", () => {
    const waiting = build([["p", [row("i", [])]]], [{ ...job, status: "queued" }]);
    expect(spans(waiting[0]!.rows[0]!, now, "24h")).toEqual([]);
    expect(waiting[0]!.pulse).toMatchObject({ live: false, queued: true });
    const tied = build([
      ["b", [row("a", [run(3, 2)])]],
      ["a", [row("b", [run(4, 2)])]],
    ]);
    expect(ids(rankProjects(tied))).toBe("b,a");
  });

  it("uses recorded progress outside the window, and calls nothing stale without it", () => {
    const quiet = (days: number, extra: object = {}) => ({
      status: "in_progress",
      open: 2,
      last_progress: { at: ago(days * 24), kind: "issue", id: "x", title: "x", status: "completed" },
      ...extra,
    });
    const projects = build([
      ["unknown", []],
      ["d13", [], quiet(13)],
      ["d14", [], quiet(14)],
      ["d90", [], quiet(90)],
      ["d91", [], quiet(91)],
      ["paused", [], quiet(20, { status: "paused" })],
      ["finished", [], quiet(20, { open: 0 })],
      ["moving", [row("a", [run(3, 2)])], quiet(20)],
      ["d15", [], quiet(15)],
      ["d16", [], quiet(16)],
    ]);
    expect(ids(projects.filter((p) => isStale(p, now)))).toBe("d14,d90,d15,d16");
    expect(arrange(projects, now, "24h", () => false).stale).toEqual(["d14", "d15", "d16"]);
    expect(arrange(projects, now, "24h", (p) => p.id === "d14").stale).toEqual(["d15", "d16", "d90"]);
    expect(ids(rankProjects(projects)).endsWith("d91,unknown")).toBe(true);
  });
});

it("keeps resource waits visible and separate from execution, including settled history", () => {
  const data = structuredClone(snapshot);
  data.waits_complete = true;
  const row = data.projects[0]!.rows[0]!;
  const wait = { id: "quota", agent_id: "a", issue_id: "i", project_id: "p", title: "Wait", condition: { kind: "quota.available" }, since: ago(30) };
  row.waits = [
    wait,
    { ...wait, id: "terminal", since: ago(7), until: ago(5) },
    { ...wait, id: "lock", since: undefined, condition: { kind: "directory" } },
    { ...wait, id: "external", condition: { kind: "webhook" } },
    { ...wait, id: "private", chat_session_id: "chat" },
    { ...wait, id: "other", project_id: "other" },
  ];
  const read = (complete = true) => summarize(data, [], "24h", "", complete).projects[0]!.rows[0]!;
  expect(read().operation).toBe("resource_waiting");
  expect(read().flags.active).toBe(true);
  expect(read().waits.map((item) => item.id)).toEqual(["quota", "terminal", "lock"]);
  expect(waitIntervals(read(), now, "24h").map(({ start, end }) => [start, end])).toEqual([
    [Date.parse(ago(24)), now], [Date.parse(ago(7)), Date.parse(ago(5))],
  ]);
  expect(spans(read(), now, "24h")).toEqual([]);
  row.segments = [{ id: "run", kind: "run", status: "running", start: ago(1) }];
  expect(read().operation).toBe("running");
  expect(read().waits).toHaveLength(3);
  row.segments = [{ id: "run", kind: "run", status: "deferred", start: ago(1) }];
  expect(read().operation).toBe("resource_waiting");
  row.waits = [{ ...wait, until: ago(2) }];
  expect(read().operation).toBe("queued");
  row.segments = [];
  expect(read().operation).toBe("idle");
  expect(read(false).operation).toBe("unknown");
});

it("keeps root workflow and research verdict independent of related attention, including old snapshots", () => {
  const data = structuredClone(snapshot);
  data.waits_complete = true;
  const row = data.projects[0]!.rows[0]!;
  row.kind = "issue";
  row.id = "root";
  row.status = "in_progress";
  row.visible = true;
  row.active = true;
  row.needs_me = true;
  row.attention = "blocked"; // Older servers aggregated the child status here.
  row.issues = [{ id: "root", title: "Root", status: "in_progress" }, { id: "child", title: "Child", status: "blocked" }];
  const read = () => summarize(data, [], "24h", "").projects[0]!.rows[0]!;
  expect(read()).toMatchObject({ status: "in_progress", related_attention: "blocked", operation: "idle", needs_me: true });
  row.status = "blocked";
  row.issues[0]!.status = "blocked";
  expect(read()).toMatchObject({ status: "blocked", related_attention: "blocked" });
  row.status = row.issues[0]!.status = "in_progress";
  row.issues[1]!.status = "in_review";
  row.attention = undefined; // New snapshots carry only the root's attention.
  row.related_attention = "in_review";
  expect(read()).toMatchObject({ status: "in_progress", related_attention: "in_review", needs_me: true });
  row.kind = "node";
  row.id = "node";
  row.status = "refuted";
  row.completed = true;
  expect(read()).toMatchObject({ status: "refuted", related_attention: "in_review", completed: true });
});

it("counts explicit mentions, including conversations without a row", () => {
  const data = structuredClone(snapshot);
  const mention = { id: "m", title: "Manager", status: "in_progress", at: ago(1), project_id: "p" };
  data.mentions = [mention, { ...mention, id: "loose", project_id: undefined }];
  expect(summarize(data, [], "24h", "")).toMatchObject({ counts: { mine: 2 }, mentions: [{ id: "m", project: "Project" }, { id: "loose" }] });
  expect(summarize(data, [], "24h", "p").counts.mine).toBe(1);
  // An older server sends flags only.
  delete data.mentions;
  Object.assign(data.projects[0]!.rows[0]!, { needs_me: true, visible: true, active: true });
  expect(summarize(data, [], "24h", "").counts.mine).toBe(1);
});
