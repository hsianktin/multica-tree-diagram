// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ProjectSwimlanes } from "@multica/core/api";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { ComputeJobSchema, ComputeSnapshotSchema, type ComputeJob } from "@multica/core/compute";
import { buildSwimlaneRows, swimlaneIntervals, wallClockByState } from "./project-swimlane-model";

const origin = Date.UTC(2026, 11, 12);
const hour = 3_600_000;
const at = (hours: number) => new Date(origin + hours * hour).toISOString();
const data: ProjectSwimlanes = {
  since: at(0), project_id: "p", task_statuses: { task: "completed" }, truncated: false, spans: [],
};
const job = (fields: Partial<ComputeJob> = {}) => ComputeJobSchema.parse({
  id: "job", project_id: "p", node_id: "n", status: "running", created_at: at(1), started_at: at(3), ...fields,
});
const run = (start: number, end: number, state_kind = "thinking") => ({
  id: state_kind, task_id: "task", node_id: "n", state_kind, tool_name: "", parallelism: false,
  started_at: at(start), ended_at: at(end),
});
const tree = PropositionTreeSchema.parse({ nodes: [{
  id: "n", project_id: "p", workspace_id: "ws", title: "Estimate", status: "pending",
  relation_type: "ROOT", created_at: at(0), updated_at: at(0),
}] });

describe("Research compute intervals", () => {
  it("clips phases to the server window and only extends active jobs to its end", () => {
    const jobs = [
      job({ created_at: at(-4), status: "succeeded", completed_at: at(7) }),
      job({ id: "running", created_at: at(-3), started_at: at(-1) }),
      job({ id: "waiting", status: "queued", created_at: at(20), started_at: undefined }),
      job({ id: "cancelled", status: "cancelled", started_at: undefined, completed_at: at(2) }),
    ];
    const { intervals } = swimlaneIntervals(data, { jobs, hosts: [] });
    expect(intervals.map((i) => [i.state_kind, (i.start - origin) / hour, (i.end - origin) / hour])).toEqual([
      ["compute_queued", 0, 3], ["compute_running", 3, 7], ["compute_running", 0, 24],
      ["compute_queued", 20, 24], ["compute_queued", 1, 2],
    ]);
  });

  it("ignores malformed, expired, future and other-project jobs without inventing runtime", () => {
    const jobs = [
      job({ started_at: "bad" }), job({ created_at: at(4) }), job({ status: "failed" }),
      job({ created_at: at(25), started_at: at(26) }), job({ project_id: "other" }),
      job({ status: "succeeded", completed_at: at(2) }),
      job({ status: "failed", created_at: at(-4), started_at: at(-3), completed_at: at(-1) }),
    ];
    expect(swimlaneIntervals(data, { hosts: [], jobs }).intervals).toEqual([]);
  });

  it("stops an offline host at its last report and marks the snapshot partial", () => {
    const snapshot = ComputeSnapshotSchema.parse({
      hosts: [{ daemon_id: "d", daemon_ids: ["d", "another"], reported_at: at(6), online: false }],
      jobs: [job({ daemon_id: "another" })],
    });
    const window = swimlaneIntervals(data, snapshot);
    expect(window.intervals.at(-1)?.end).toBe(Date.parse(at(6)));
    expect(window.computePartial).toBe(true);
  });

  it("counts concurrent work once, giving agent work then compute precedence over waits", () => {
    const spans = [run(0, 2), run(3, 20, "wait_bg"), { ...run(6, 23, "tool"), parallelism: true }];
    const jobs = [
      job({ status: "succeeded", completed_at: at(10) }),
      job({ id: "second", created_at: at(4), started_at: at(5), status: "failed", completed_at: at(13) }),
    ];
    const { intervals } = swimlaneIntervals({ ...data, spans }, { jobs, hosts: [] });
    const totals = wallClockByState(intervals);
    expect(totals.get("thinking")).toBe(2 * hour);
    expect(totals.get("compute_queued")).toBe(hour);
    expect(totals.get("compute_running")).toBe(10 * hour);
    expect(totals.get("wait_bg")).toBe(7 * hour);
    expect([...totals.values()].reduce((a, b) => a + b)).toBe(20 * hour);
    expect(wallClockByState(intervals.toReversed())).toEqual(totals);
  });

  it("keeps each job together below the agent and filters jobs independently of the agent", () => {
    const jobs = [
      job({ id: "old", created_at: at(0), started_at: at(1), status: "failed", completed_at: at(2) }),
      job(), job({ id: "unbound", node_id: "missing" }),
    ];
    const { intervals } = swimlaneIntervals({ ...data, spans: [run(0, 1)] }, { jobs, hosts: [] });
    const rows = (hideFinished: boolean) => buildSwimlaneRows(tree, intervals, data.task_statuses, {
      hideFinished, frontOnly: false,
    }, null);
    const all = rows(false);
    expect(all[0]?.node).toBeNull();
    expect(all[1]?.tracks.map(track => track.map(i => i.job?.id ?? "agent"))).toEqual([
      ["agent"], ["old", "old"], ["job", "job"],
    ]);
    expect(rows(true)[1]?.tracks.map(track => track.map(i => i.job?.id))).toEqual([["job", "job"]]);
  });
});
