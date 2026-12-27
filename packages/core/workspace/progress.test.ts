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
