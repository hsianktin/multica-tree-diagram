// @vitest-environment node
import { describe, expect, it } from "vitest";
import { isResourceWait, issueWaitingEvents, operationalState } from "./operational-state";
import type { AgentWaitingEvent } from "../../api/schemas";

const wait = (kind: string, retry_reason?: string): AgentWaitingEvent =>
  ({ id: kind, agent_id: "agent", issue_id: "issue", title: "", condition: { kind }, retry_reason });

describe("operational state", () => {
  it("only classifies actual resource contention as resource waiting", () => {
    for (const kind of ["quota.available", "runtime.online", "compute.finished", "compute.capacity", "directory"]) {
      expect(isResourceWait(wait(kind))).toBe(true);
    }
    expect(isResourceWait(wait("retry", "agent_error.provider_quota_limit"))).toBe(true);
    expect(isResourceWait(wait("retry", "agent_error.provider_network"))).toBe(false);
    expect(isResourceWait(wait("external.hook"))).toBe(false);
  });
  it("uses confirmed execution first, then resource waiting, queueing and completeness", () => {
    const all = { running: true, waiting: true, queued: true, complete: true };
    expect(operationalState(all)).toBe("running");
    expect(operationalState({ ...all, running: false })).toBe("resource_waiting");
    expect(operationalState({ ...all, running: false, waiting: false })).toBe("queued");
    expect(operationalState({ ...all, running: false, waiting: false, queued: false })).toBe("idle");
    expect(operationalState({ running: false, waiting: false, queued: false, complete: false })).toBe("unknown");
  });
  it("keeps conversation and terminal records out of current issue waits", () => {
    const row = wait("quota.available");
    const data = { rows: [row, { ...row, chat_session_id: "chat" }, { ...row, issue_id: "other" }, { ...row, until: "ended" }], partial: true };
    expect(issueWaitingEvents(data, "issue")).toEqual({ rows: [row], partial: true });
  });
});
