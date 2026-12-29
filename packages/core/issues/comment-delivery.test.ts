// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { AgentTask } from "../types/agent";
import { commentDeliveries, isNoteCommentContent } from "./comment-delivery";

const C = "comment-1";

function run(overrides: Partial<AgentTask>): AgentTask {
  return {
    id: "task-1",
    agent_id: "agent-1",
    runtime_id: "",
    issue_id: "issue-1",
    status: "queued",
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: "2026-12-28T00:00:00Z",
    ...overrides,
  };
}

const outcome = (status: string, extra = {}) => ({
  target_type: "agent", target_id: "agent-1", status, reason_code: status, ...extra,
});

const states = (outcomes: unknown, tasks: AgentTask[]) =>
  commentDeliveries(C, outcomes, tasks).map((d) => `${d.targetId}:${d.state}`);

describe("commentDeliveries", () => {
  it("reports nothing when neither record mentions the comment", () => {
    expect(states(undefined, [])).toEqual([]);
    expect(states([], [run({ trigger_comment_id: "another" })])).toEqual([]);
    expect(states("garbage", [])).toEqual([]);
  });

  it.each(["queued", "coalesced", "deferred"])("keeps a %s outcome", (status) => {
    expect(states([outcome(status)], [])).toEqual([`agent-1:${status}`]);
  });

  it.each(["blocked", "", "some_future_status"])("never reads %j as success", (status) => {
    expect(states([outcome(status)], [])).toEqual(["agent-1:not_triggered"]);
  });

  it.each([
    ["queued", "queued"],
    ["dispatched", "queued"],
    ["waiting_local_directory", "queued"],
    ["deferred", "deferred"],
    ["running", "running"],
    ["completed", "completed"],
    ["failed", "failed"],
    ["cancelled", "cancelled"],
    ["some_future_status", "unknown"],
  ])("after a reload, reads a %s run as %s", (status, state) => {
    const task = run({ trigger_comment_id: C, status: status as AgentTask["status"] });
    expect(states(undefined, [task])).toEqual([`agent-1:${state}`]);
  });

  it("recognizes a comment merged into another comment's run", () => {
    const task = run({ trigger_comment_id: "newer", coalesced_comment_ids: [C] });
    expect(states(undefined, [task])).toEqual(["agent-1:coalesced"]);
  });

  it("trusts the delivery receipt over the plan once the run is claimed", () => {
    const task = run({ trigger_comment_id: C, status: "running", delivered_comment_ids: [] });
    expect(states(undefined, [task])).toEqual([]);
    expect(states(undefined, [{ ...task, delivered_comment_ids: [C] }])).toEqual(["agent-1:running"]);
  });

  it("replaces a queued outcome with the run's current state", () => {
    const task = run({ trigger_comment_id: C, status: "running" });
    expect(states([outcome("queued")], [task])).toEqual(["agent-1:running"]);
  });

  it("uses the newest attempt of a retried run", () => {
    const first = run({ trigger_comment_id: C, status: "failed" });
    const retry = run({ id: "task-2", trigger_comment_id: C, created_at: "2026-12-28T00:05:00Z" });
    expect(states(undefined, [retry, first])).toEqual(["agent-1:queued"]);
  });

  it("keeps a refusal next to another Agent's run, and over an older run of its own", () => {
    const other = run({ agent_id: "agent-2", trigger_comment_id: C });
    const own = run({ trigger_comment_id: C, status: "completed" });
    expect(states([outcome("blocked")], [other, own])).toEqual([
      "agent-2:queued",
      "agent-1:not_triggered",
    ]);
  });

  it("does not list a squad beside its own leader's run", () => {
    const squad = outcome("queued", { target_type: "squad", target_id: "squad-1" });
    expect(states([squad], [])).toEqual(["squad-1:queued"]);
    expect(states([squad], [run({ agent_id: "leader", trigger_comment_id: C })])).toEqual(["leader:queued"]);
  });
});

it("recognizes note comments only by their first token", () => {
  expect(isNoteCommentContent("\n /NOTE keep this")).toBe(true);
  expect(isNoteCommentContent("/notebook")).toBe(false);
  expect(isNoteCommentContent("see /note")).toBe(false);
});
