// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Agent, AgentRuntime, AgentTask } from "@multica/core/types";
import {
  RECENT_WINDOW_MS,
  antigravityGroupLabel,
  buildAgentStatusSummary,
  buildAntigravityRows,
  buildQuotaRows,
  quotaConsumption,
  costAllowance,
  formatCompactDuration,
  shortWindowName,
} from "./agent-status-bar-model";

const NOW = Date.parse("2026-11-11T04:00:00Z");
const iso = (minAgo: number) => new Date(NOW - minAgo * 60_000).toISOString();

function agent(id: string, extra: Partial<Agent> = {}): Agent {
  return { id, runtime_id: `rt-${id}`, archived_at: null, max_concurrent_tasks: 2, ...extra } as Agent;
}
function runtime(id: string, online: boolean): AgentRuntime {
  return {
    id,
    status: online ? "online" : "offline",
    last_seen_at: online ? new Date(NOW).toISOString() : iso(60 * 24),
  } as AgentRuntime;
}
function task(id: string, agentId: string, status: AgentTask["status"], extra: Partial<AgentTask> = {}): AgentTask {
  return {
    id,
    agent_id: agentId,
    runtime_id: `rt-${agentId}`,
    issue_id: "",
    status,
    priority: 0,
    dispatched_at: null,
    started_at: null,
    completed_at: null,
    result: null,
    error: null,
    created_at: iso(30),
    ...extra,
  } as AgentTask;
}

describe("buildAgentStatusSummary", () => {
  const agents = [agent("a"), agent("b"), agent("gone", { archived_at: iso(1) } as Partial<Agent>)];
  const runtimes = [runtime("rt-a", true), runtime("rt-b", false), runtime("rt-gone", false)];

  it("buckets active tasks, sorts by elapsed, and ignores archived agents", () => {
    const s = buildAgentStatusSummary({
      agents,
      runtimes,
      now: NOW,
      snapshot: [
        task("t1", "a", "running", { started_at: iso(5) }),
        task("t2", "a", "running", { started_at: iso(50) }),
        task("t3", "b", "queued", { created_at: iso(2) }),
        task("t4", "b", "deferred", { created_at: iso(90) }),
        task("t5", "b", "waiting_local_directory", { created_at: iso(1) }),
        task("t6", "gone", "running", { started_at: iso(1) }),
      ],
    });
    expect(s.running.map((r) => r.task.id)).toEqual(["t2", "t1"]);
    expect(s.running[0]!.elapsedMs).toBe(50 * 60_000);
    expect(s.pending.map((r) => [r.task.id, r.phase])).toEqual([
      ["t3", "queued"],
      ["t5", "waiting"],
      ["t4", "deferred"],
    ]);
    expect(s.workingAgentIds).toEqual(["a"]);
  });

  it("keeps terminal tasks from the last 24h, newest first, and counts failures", () => {
    const s = buildAgentStatusSummary({
      agents,
      runtimes,
      now: NOW,
      snapshot: [
        task("ok", "a", "completed", { completed_at: iso(10) }),
        task("bad", "b", "failed", { completed_at: iso(3) }),
        task("old", "b", "failed", { completed_at: new Date(NOW - RECENT_WINDOW_MS - 1).toISOString() }),
      ],
    });
    expect(s.recent.map((r) => r.task.id)).toEqual(["bad", "ok"]);
    expect(s.recentFailures.map((r) => r.task.id)).toEqual(["bad"]);
    expect(s.running).toEqual([]);
  });

  it("reports live agents whose runtime is unreachable", () => {
    const s = buildAgentStatusSummary({ agents, runtimes, now: NOW, snapshot: [] });
    expect(s.offlineAgentIds).toEqual(["b"]);
  });
});

describe("formatCompactDuration", () => {
  it.each([
    [42_000, "42s"],
    [12 * 60_000, "12m"],
    [3 * 3600_000 + 5 * 60_000, "3h 5m"],
    [2 * 3600_000, "2h"],
    [50 * 3600_000, "2d"],
  ])("%d ms → %s", (v, out) => {
    expect(formatCompactDuration(v)).toBe(out);
  });
});

describe("buildQuotaRows", () => {
  it("returns nothing when bridge is not configured", () => {
    expect(buildQuotaRows(undefined, NOW)).toEqual([]);
    expect(buildQuotaRows({ configured: false, fetched_at: null, accounts: [] }, NOW)).toEqual([]);
  });

  it("picks the tightest metered window and grades it", () => {
    const rows = buildQuotaRows(
      {
        configured: true,
        fetched_at: iso(1),
        accounts: [
          {
            provider: "claude",
            name: "Claude Code",
            kind: "subscription",
            plan: "pro",
            read_at: iso(1),
            resets: { count: 3, until: iso(5), each: [{ until: iso(-200) }, { until: iso(-90) }] },
            windows: [
              {
                name: "5 hours", used: 66, remaining: 34, resets_at: iso(-82),
                holds: {
                  tokens: 12, cost: 0.002, priced: true, used: 1,
                  routed: { calls: 1, tokens: 10, cache_read: 3, cache_write: 0, cost: 0.001 },
                },
              },
              { name: "7 days", used: 91, remaining: 9, resets_at: iso(-60 * 24) },
              { name: "Image generation", used: 99, remaining: 1, resets_at: null, lane: "images", text: true },
              { name: "Unreported", used: 98, remaining: 2, resets_at: null, display: "Unknown" },
              { name: "Other", used: 97, remaining: 3, resets_at: null, text: false },
            ],
          },
          {
            provider: "copilot",
            name: "Copilot",
            kind: "subscription",
            read_at: null,
            windows: [
              { name: "Chat requests", used: 0, remaining: 100, resets_at: null, unlimited: true },
              { name: "Premium requests", used: 100, remaining: 0, resets_at: null },
            ],
          },
          { provider: "opencode-go", name: "OpenCode Go", kind: "plan", read_at: null, error: "no subscription", windows: [] },
        ],
      },
      NOW,
    );
    expect(rows[0]!.tightest).toMatchObject({ name: "7 days", remaining: 9, level: "low" });
    expect(rows[0]!.resets).toEqual({ count: 3, nextExpiry: Date.parse(iso(-90)) });
    expect(rows[0]!.windows[0]).toMatchObject({
      level: "ok",
      resetsInMs: 82 * 60_000,
      routed: { calls: 1, tokens: 10, cost: 0.001 },
    });
    expect(rows[0]!.windows[3]).toMatchObject({ name: "Unreported", unknown: true });
    expect(rows[1]!.tightest).toMatchObject({ name: "Premium requests", level: "out" });
    expect(rows[2]).toMatchObject({ tightest: null, error: "no subscription" });
  });

  // DEMO1-2864: a null bridge remaining arrives as remaining_missing with a
  // placeholder 0; it is unknown, never the exhausted tightest window, while a
  // genuine 0 still is.
  it("keeps a missing remaining unknown and a real zero exhausted", () => {
    const rows = buildQuotaRows(
      {
        configured: true,
        fetched_at: iso(1),
        accounts: [
          {
            provider: "claude", name: "Claude", kind: "subscription", read_at: iso(1),
            windows: [{ name: "5 hours", used: 0, remaining: 0, resets_at: null, display: "unknown", remaining_missing: true }],
          },
          {
            provider: "codex", name: "ChatGPT", kind: "subscription", read_at: iso(1),
            windows: [{ name: "5 hours", used: 100, remaining: 0, resets_at: null }],
          },
        ],
      },
      NOW,
    );
    expect(rows[0]!.windows[0]).toMatchObject({ unknown: true });
    expect(rows[0]!.tightest).toBeNull();
    expect(rows[1]!.tightest).toMatchObject({ remaining: 0, level: "out" });
  });

  // Shape bridge serves (DEMO1-1736): aside windows, last, base_cost,
  // windowless accounts and a kind:"plan" provider.
  it("reads the bridge shape", () => {
    const rows = buildQuotaRows(
      {
        configured: true,
        fetched_at: iso(1),
        accounts: [
          {
            provider: "codex", name: "ChatGPT", kind: "subscription", plan: "prolite", read_at: iso(1), last: true,
            windows: [
              {
                name: "7 days", used: 56, remaining: 44, resets_at: iso(-60 * 24),
                holds: {
                  tokens: 58, cost: 295.2, base_cost: 178.2, priced: true, used: 56,
                  routed: { calls: 2752, tokens: 32, cache_read: 3, cache_write: 0, cost: 165.3, base_cost: 99.8 },
                },
              },
              { name: "Image generation", used: 0, remaining: 100, resets_at: null, display: "Unknown", text: true, lane: "images", aside: true },
            ],
          },
          {
            provider: "copilot", name: "Copilot", kind: "subscription", read_at: null,
            windows: [
              { name: "Premium requests", used: 40, remaining: 60, resets_at: null, display: "600 / 1500" },
              { name: "On-demand", used: 100, remaining: 0, resets_at: null, aside: true },
              { name: "Chat requests", used: 0, remaining: 100, resets_at: null, display: "Unlimited", unlimited: true, aside: true },
            ],
          },
          { provider: "gemini", name: "Gemini CLI", kind: "subscription", read_at: null, error: "signed out", windows: [] },
          { provider: "opencode-zen-free", name: "OpenCode Zen Free", kind: "subscription", read_at: null, windows: [] },
          {
            provider: "opencode-go", name: "OpenCode Go", kind: "plan", read_at: null,
            windows: [
              { name: "5 hours", used: 0, remaining: 100, resets_at: null },
              { name: "Month", used: 36, remaining: 64, resets_at: iso(-60 * 24 * 16) },
            ],
          },
        ],
      },
      NOW,
    );
    expect(rows.map((r) => [r.provider, r.kind, r.last, r.tightest?.name ?? null])).toEqual([
      ["codex", "subscription", true, "7 days"],
      // A used-up aside window does not limit the account.
      ["copilot", "subscription", false, "Premium requests"],
      ["gemini", "subscription", false, null],
      ["opencode-zen-free", "subscription", false, null],
      ["opencode-go", "plan", false, "Month"],
    ]);
    expect(rows[0]!.windows[0]!.routed).toMatchObject({ cost: 165.3, base_cost: 99.8 });
    expect(rows[1]!.windows[1]).toMatchObject({ aside: true, level: "out" });
    expect(rows[3]).toMatchObject({ windows: [], error: undefined });
  });
});

describe("shortWindowName", () => {
  it.each([
    ["5 hours", "5h"],
    ["7 days", "7d"],
    ["7 days · Fable", "7d Fable"],
    ["Premium requests", "Premium requests"],
  ])("%s → %s", (input, out) => {
    expect(shortWindowName(input)).toBe(out);
  });
});

describe("buildAntigravityRows", () => {
  it("keeps groups and windows apart and missing values missing", () => {
    const rows = buildAntigravityRows({
      configured: true,
      fetched_at: null,
      groups: [
        {
          name: "Gemini Models",
          windows: [
            { id: "gemini-weekly", name: "Weekly Limit Remaining", window: "weekly", remaining: 15, resets_at: "2026-12-20T07:08:58Z" },
            { id: "gemini-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 100, resets_at: null },
          ],
        },
        {
          name: "Claude and GPT models",
          windows: [{ id: "3p-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: null, resets_at: null }],
        },
      ],
    });
    expect(rows.map((g) => [g.label, g.level, g.windows.map((w) => [w.label, w.remaining, w.level, w.resetsAt])])).toEqual([
      ["Gemini", "low", [["7d", 15, "low", Date.parse("2026-12-20T07:08:58Z")], ["5h", 100, "ok", null]]],
      ["Claude and GPT", null, [["5h", null, null, null]]],
    ]);
  });

  it("keeps a real zero, marks a missing window unknown and a carried group stale", () => {
    const rows = buildAntigravityRows({
      configured: true,
      fetched_at: "2026-12-15T01:02:00Z",
      incomplete: true,
      stale: true,
      groups: [
        {
          name: "Gemini Models",
          windows: [
            { id: "gemini-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 0, resets_at: null },
            { id: "", name: "Weekly Limit Remaining", window: "weekly", remaining: null, resets_at: null, missing: true },
          ],
        },
        {
          name: "Claude and GPT models",
          stale: true,
          read_at: "2026-12-15T01:00:00Z",
          windows: [{ id: "3p-5h", name: "Five Hour Limit Remaining", window: "5h", remaining: 90, resets_at: null }],
        },
      ],
    });
    expect(rows.map((g) => [g.label, g.stale, g.readAt, g.windows.map((w) => [w.label, w.remaining, w.level, w.missing])])).toEqual([
      ["Gemini", false, null, [["5h", 0, "out", false], ["7d", null, null, true]]],
      ["Claude and GPT", true, Date.parse("2026-12-15T01:00:00Z"), [["5h", 90, "ok", false]]],
    ]);
  });

  it("is empty without a provider or groups", () => {
    expect(buildAntigravityRows(undefined)).toEqual([]);
    expect(buildAntigravityRows({ configured: false, fetched_at: null })).toEqual([]);
  });

  it("shortens group names only by a trailing models", () => {
    expect(antigravityGroupLabel("Gemini Models")).toBe("Gemini");
    expect(antigravityGroupLabel("Models")).toBe("Models");
  });
});

describe("quota consumption", () => {
  it.each([
    [0, 100, "out"], [0.04, ">99", "low"], [19, 81, "low"], [20, 80, "ok"],
    [99.9, "<1", "ok"], [100, 0, "ok"], [-12, 100, "out"], [150, 0, "ok"],
  ])("keeps endpoints distinct when %s remains", (remaining, percent, level) => {
    const reading = quotaConsumption(remaining as number);
    expect(reading).toMatchObject({ percent, level });
    expect(reading.used).toBeGreaterThanOrEqual(0);
    expect(reading.used).toBeLessThanOrEqual(100);
  });

  it("converts cost limits to percentages only for finite allowances", () => {
    const base = { total: 200, unlimited: false, period_key: "total", cost_currency: "USD" };
    expect(costAllowance({ ...base, used: 150 })).toEqual({ total: 200, used: 150, remaining: 25 });
    expect(costAllowance({ ...base, remaining: 50 })).toEqual({ total: 200, used: 150, remaining: 25 });
    expect(costAllowance(base)).toBeNull();
    expect(costAllowance({ ...base, total: 0, used: 1 })).toBeNull();
    expect(costAllowance({ ...base, unlimited: true, remaining: 0 })).toBeNull();
  });
});
