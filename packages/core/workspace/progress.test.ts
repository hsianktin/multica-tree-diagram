import { expect, it } from "vitest";
import { parseWorkspaceProgress } from "./progress";
import { workspaceProgressOptions } from "./queries";

it("isolates member-specific flags by viewer, workspace and time window", () => {
  const key = workspaceProgressOptions("a", "m", "24h").queryKey;
  expect(workspaceProgressOptions("b", "m", "24h").queryKey).not.toEqual(key);
  expect(workspaceProgressOptions("a", "n", "24h").queryKey).not.toEqual(key);
  expect(workspaceProgressOptions("a", "m", "7d").queryKey).not.toEqual(key);
});

it("distinguishes a genuinely empty workspace from malformed progress", () => {
  const snapshot = { as_of: new Date().toISOString(), projects: [] };
  expect(parseWorkspaceProgress(snapshot)).toEqual(snapshot);
  for (const payload of [
    null,
    {},
    { ...snapshot, as_of: "invalid" },
    { ...snapshot, projects: [{}] },
  ]) {
    expect(() => parseWorkspaceProgress(payload)).toThrow("Invalid workspace progress");
  }
});

it("drops malformed reminder fields without losing the page", () => {
  const project = { id: "p", mode: "development", title: "P", total: 1, completed: 0, rows: [] };
  const last_progress = { at: "2026-10-01T00:00:00Z", kind: "issue", id: "i", title: "T", status: "done" };
  const parse = (extra: object) =>
    parseWorkspaceProgress({ as_of: "2026-10-08T00:00:00Z", projects: [{ ...project, ...extra }] }).projects[0];
  expect(parse({})).toEqual(project);
  expect(parse({ open: 1, status: "paused", last_progress })).toEqual({
    ...project,
    open: 1,
    status: "paused",
    last_progress,
  });
  const bad = parse({ open: -1, status: 4, last_progress: { ...last_progress, at: "soon" } });
  expect(bad).toMatchObject(project);
  expect([bad?.open, bad?.status, bad?.last_progress]).toEqual([undefined, undefined, undefined]);
});

it("preserves the timeline and marks waiting data incomplete when a wait interval is malformed", () => {
  const wait = { id: "w", agent_id: "a", issue_id: "i", title: "Wait", condition: { kind: "runtime.online" }, since: "invalid", until: new Date().toISOString() };
  const valid = { ...wait, id: "valid", since: new Date(Date.now() - 60_000).toISOString() };
  const row = { id: "i", title: "Issue", status: "todo", kind: "issue", needs_me: false, active: false,
    completed: false, visible: true, issues: [], segments: [], waits: [wait, valid] };
  const result = parseWorkspaceProgress({
    as_of: new Date().toISOString(), waits_complete: true,
    projects: [{ id: "p", title: "P", mode: "development", total: 1, completed: 0, rows: [row] }],
  });
  expect(result.waits_complete).toBe(false);
  expect(result.projects[0]?.rows[0]).toMatchObject({ id: "i", waits: [valid] });
});

it("keeps valid mentions and tolerates malformed or missing ones", () => {
  const good = { id: "i", identifier: "A-1", title: "T", status: "todo", at: "2026-10-08T00:00:00Z", comment_id: "c" };
  const parse = (extra: object) => parseWorkspaceProgress({ as_of: "2026-10-08T00:00:00Z", projects: [], ...extra }).mentions;
  expect(parse({ mentions: [good, { ...good, at: "soon" }, null] })).toEqual([good]);
  expect(parse({ mentions: "none" })).toBeUndefined();
  expect(parse({})).toBeUndefined();
});
