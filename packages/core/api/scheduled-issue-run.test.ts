// @vitest-environment node
import { describe, expect, it } from "vitest";
import { CommentTriggerPreviewSchema, IssueTriggerPreviewSchema, ScheduledIssueRunSchema } from "./schemas";

describe("ScheduledIssueRunSchema", () => {
  const scheduled = {
    id: "task",
    agent_id: "agent",
    issue_id: "issue",
    status: "deferred",
    run_at: "2026-11-01T09:00:00-08:00",
  };
  it("accepts a durable scheduled run", () => {
    expect(ScheduledIssueRunSchema.parse(scheduled)).toEqual(scheduled);
  });
  it.each([
    {},
    { ...scheduled, id: "" },
    { ...scheduled, run_at: "tomorrow" },
    { ...scheduled, run_at: "2026-11-01T09:00:00" },
    { ...scheduled, status: "queued" },
    { ...scheduled, agent_id: null },
  ])("rejects malformed scheduling responses: %j", (value) => {
    expect(ScheduledIssueRunSchema.safeParse(value).success).toBe(false);
  });
});


it("keeps schedule metadata compatible with missing and malformed fields", () => {
  const valid = CommentTriggerPreviewSchema.parse({ agents: [{ id: "a", run_at: "2026-11-01T17:00:00Z" }] });
  expect(valid.agents[0]?.run_at).toBe("2026-11-01T17:00:00Z");
  const malformed = CommentTriggerPreviewSchema.parse({ agents: [{ id: "a", run_at: 42 }], schedule_error: 42 });
  expect(malformed.agents[0]?.run_at).toBeUndefined();
  expect(malformed.schedule_error).toBeUndefined();
  expect(CommentTriggerPreviewSchema.parse({ agents: [{ id: "a" }] }).agents[0]?.run_at).toBeUndefined();
  expect(IssueTriggerPreviewSchema.parse({ triggers: [], schedule_error: "Bad schedule" }).schedule_error).toBe("Bad schedule");
});
