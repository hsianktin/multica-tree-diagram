// @vitest-environment node
import { expect, it } from "vitest";
import { coordinationChain, coordinationGroup, coordinationOverview, drawnCoordination, orderConversations, parseProjectCoordination } from "./coordination";
import { projectCoordinationOptions } from "./queries";

const at = (minutes: number) => new Date(Date.UTC(2026, 11, 27, 12) - minutes * 60_000).toISOString();
const conversation = (id: string, extra: object = {}) => ({ id, kind: "issue", title: id, depends_on: [], ...extra });
const exchange = (id: string, from: string, to: string, state: string, minutes: number, extra: object = {}) => ({
  id, type: "request", kind: "review", from, to, at: at(minutes), actor: { type: "system" }, state, state_since: at(minutes), basis: "recorded", steps: [], ...extra,
});
const response = (extra: object = {}) => ({
  as_of: at(0), since: at(1440), ledger_since: at(9999), mode: "development", truncated: false, restricted: false, total_conversations: 9,
  conversations: [conversation("pm", { kind: "manager" }), conversation("a"), conversation("a1", { parent_id: "a" }), conversation("b"), conversation("me", { kind: "member" })],
  exchanges: [
    exchange("old", "a1", "pm", "undelivered", 5000),
    exchange("n1", "a", "pm", "answered", 100),
    exchange("d1", "pm", "a", "no_run", 90, { cause_id: "n1" }),
    exchange("done", "b", "pm", "answered", 80),
    exchange("busy", "a", "pm", "working", 5),
    exchange("fresh", "a", "pm", "queued", 5),
    exchange("ask", "pm", "me", "waiting_member", 60),
  ],
  runs: [], waits: [{ id: "w", issue_id: "a", kind: "compute", since: at(30) }],
  ...extra,
});

it("keeps readable rows and reports the ones it dropped", () => {
  const good = response();
  const data = parseProjectCoordination({
    ...good,
    exchanges: [...good.exchanges, { id: "broken" }, exchange("lost", "a", "nowhere", "failed", 1), exchange("new", "a", "b", "invented_state", 1)],
    waits: [...good.waits, { id: "x" }],
  });
  expect(data.exchanges).toHaveLength(good.exchanges.length + 1);
  expect(data.exchanges.at(-1)).toMatchObject({ id: "new", state: "unknown" });
  expect(data.waits).toHaveLength(1);
  expect(data.dropped).toBe(3);
  expect(coordinationOverview(data).complete).toBe(false);
});

it("refuses a malformed response instead of reporting a quiet project", () => {
  for (const raw of [null, {}, response({ exchanges: undefined }), response({ waits: null }), response({ as_of: "soon" })]) {
    expect(() => parseProjectCoordination(raw)).toThrow("Invalid project coordination");
  }
  // Missing completeness flags mean the reader cannot rely on absence.
  expect(coordinationOverview(parseProjectCoordination(response({ exchanges: [], truncated: undefined }))).complete).toBe(false);
});

it("separates stopped, waiting and active, oldest first", () => {
  const { stopped, waiting, waits, complete } = coordinationOverview(parseProjectCoordination(response()));
  expect(stopped.map((e) => e.id)).toEqual(["old", "d1"]);
  // A queue that is still moving is not worth a reader's attention.
  expect(waiting.map((e) => e.id)).toEqual(["ask"]);
  expect(waits).toHaveLength(1);
  expect(complete).toBe(true);
  expect((["settling", "note", "unknown", "answered"] as const).map((state) => coordinationGroup({ state }))).toEqual(Array(4).fill("rest"));
});

it("draws open exchanges with their ancestors, and history only on request", () => {
  const data = parseProjectCoordination(response());
  const draw = (options: Partial<Parameters<typeof drawnCoordination>[1]>) => {
    const { rows, exchanges } = drawnCoordination(data, { every: false, from: Date.parse(at(1440)), selection: {}, ...options });
    return [rows.map((r) => `${r.depth}${r.conversation.id}`).join(" "), exchanges.map((e) => e.id).join(" ")];
  };
  expect(draw({})).toEqual(["0pm 0a 1a1 0me", "old d1 busy fresh ask"]);
  expect(draw({ selection: { exchange: "d1" } })[1]).toBe("old n1 d1 busy fresh ask");
  expect(draw({ selection: { conversation: "b" } })).toEqual(["0pm 0a 1a1 0b 0me", "old d1 done busy fresh ask"]);
  expect(draw({ every: true })[1]).toBe("old n1 d1 done busy fresh ask");
  // The period never hides something that is still open.
  expect(draw({ every: true, from: Date.parse(at(1)) })[1]).toBe("old d1 busy fresh ask");
});

it("follows recorded causes only, and survives cycles", () => {
  const data = parseProjectCoordination(response());
  expect(coordinationChain("d1", data.exchanges).map((e) => e.id)).toEqual(["n1", "d1"]);
  expect(coordinationChain("done", data.exchanges).map((e) => e.id)).toEqual(["done"]);
  const loop = parseProjectCoordination(response({
    conversations: [conversation("a", { parent_id: "b" }), conversation("b", { parent_id: "a" })],
    exchanges: [exchange("x", "a", "b", "note", 2, { cause_id: "y" }), exchange("y", "b", "a", "note", 1, { cause_id: "x" })], waits: [],
  }));
  expect(coordinationChain("x", loop.exchanges)).toHaveLength(2);
  expect(orderConversations(loop.conversations)).toHaveLength(2);
});

it("isolates the cache by workspace, viewer, project and window", () => {
  const key = projectCoordinationOptions("w", "p", "m", "24h").queryKey;
  const others: Parameters<typeof projectCoordinationOptions>[] = [["x", "p", "m", "24h"], ["w", "x", "m", "24h"], ["w", "p", "x", "24h"], ["w", "p", "m", "7d"]];
  for (const other of others) {
    expect(projectCoordinationOptions(...other).queryKey).not.toEqual(key);
  }
});
