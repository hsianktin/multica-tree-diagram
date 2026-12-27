// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { WSClient } from "../api/ws-client";
import type { NodeMessage } from "../api/schemas";
import { useRealtimeSync, type RealtimeSyncStores } from "../realtime/use-realtime-sync";
import type { TimelineEntry } from "../types";
import { useResearchHistory, type ResearchHistoryScope } from "./research-history";

const mocks = vi.hoisted(() => ({ messages: vi.fn(), timeline: vi.fn(), scope: vi.fn() }));
vi.mock("../api", async (original) => ({
  ...(await original<typeof import("../api")>()),
  api: { listProjectMessagesPage: mocks.messages, listTimelinePage: mocks.timeline },
}));
vi.mock("../realtime/hooks", () => ({ useWSScope: mocks.scope }));

const scope: ResearchHistoryScope = { workspaceId: "workspace", projectId: "project", nodeId: "node", issueId: "issue" };
vi.mock("../platform/workspace-storage", async (original) => ({
  ...(await original<typeof import("../platform/workspace-storage")>()),
  getCurrentWsId: () => "workspace",
}));

vi.mock("../paths", () => ({
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

const pageSize = 60;
function id(i: number) {
  return String(i).padStart(4, "0");
}

function timestamp(i: number) {
  // Groups share the exact timestamp; adjacent groups differ by a microsecond.
  return `2026-01-01T00:00:00.${String(Math.floor(i / 4)).padStart(6, "0")}Z`;
}

function message(i: number, target: ResearchHistoryScope = scope): NodeMessage {
  return {
    id: id(i), created_at: timestamp(i), workspace_id: target.workspaceId, project_id: target.projectId,
    node_id: target.nodeId, source_node_id: "provenance", role: "user", tag: "", synced_to_main: false, content: "Same text",
  };
}

function entry(i: number): TimelineEntry {
  return {
    id: id(i), created_at: timestamp(i), type: "comment", actor_type: "member", actor_id: "author",
    parent_id: i === 112 ? id(10) : null, content: "Same text",
  };
}

type Row = { id: string; created_at: string };
type Bounds = { before?: string; from?: string };
function serve<T extends Row>(rows: T[], { before, from }: Bounds) {
  const range = rows.filter(row => (!before || row.id < before) && (!from || row.id >= from));
  const entries = range.slice(-pageSize).reverse();
  const oldest = entries.at(-1);
  const nextCursor = range.length > pageSize ? oldest!.id : from ?? null;
  const boundary = range.length > pageSize ? oldest : rows.find(row => row.id === from);
  return { entries, nextCursor, historyFloor: nextCursor ? { id: nextCursor, createdAt: boundary!.created_at } : null };
}

function deferred() {
  let release!: () => void;
  const promise = new Promise<void>(resolve => { release = resolve; });
  return { promise, release };
}

let messages: NodeMessage[];
let comments: TimelineEntry[];
let qc: QueryClient;

function open(pending = [{ message: message(125), status: "sending" as const }]) {
  const events = new Map<string, (payload: unknown) => void>();
  let reconnect = () => {};
  const ws = {
    on: (type: string, listener: (payload: unknown) => void) => {
      events.set(type, listener);
      return () => events.delete(type);
    },
    onAny: () => () => {},
    onReconnect: (callback: () => void) => { reconnect = callback; return () => {}; },
  } as unknown as WSClient;
  const stores = { authStore: { getState: () => ({ user: { id: "user" } }) } } as unknown as RealtimeSyncStores;
  function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  }
  const hook = renderHook((target: ResearchHistoryScope) => {
    useRealtimeSync(ws, stores);
    return useResearchHistory(target, pending);
  }, { initialProps: scope, wrapper: Wrapper });
  return { ...hook, emit: (type: string, payload: unknown) => events.get(type)!(payload), reconnect: () => reconnect() };
}

describe("shared Research Chat history", () => {
  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    messages = Array.from({ length: 126 }, (_, i) => message(i));
    comments = Array.from({ length: 126 }, (_, i) => entry(i));
    vi.resetAllMocks();
    mocks.messages.mockImplementation(async (ws, project, node, bounds) =>
      serve(messages.filter(row => row.workspace_id === ws && row.project_id === project && row.node_id === node), bounds));
    mocks.timeline.mockImplementation(async (issue, bounds) => serve(issue === scope.issueId ? comments : [], bounds));
  });

  it.each([[126, 126], [4, 126], [126, 4]])("merges %i research and %i issue rows without gaps", async (researchCount, issueCount) => {
    messages = messages.slice(0, researchCount);
    comments = comments.slice(0, issueCount);
    const { result } = open([]);
    const expected = [...messages.map(m => `research:${m.id}`), ...comments.map(c => `issue:comment:${c.id}`)]
      .sort((a, b) => a.slice(-4).localeCompare(b.slice(-4)) || a.localeCompare(b));
    const keys = () => result.current.rows.map(row => row.key);
    await waitFor(() => expect(result.current.issue.history.isSuccess && result.current.research.history.isSuccess).toBe(true));
    expect(mocks.messages).toHaveBeenCalledTimes(1);
    expect(mocks.timeline).toHaveBeenCalledTimes(1);
    expect(result.current.research.history.data?.rows).toHaveLength(Math.min(pageSize, researchCount));
    expect(result.current.issue.history.data?.rows).toHaveLength(Math.min(pageSize, issueCount));
    if (researchCount !== issueCount) expect(result.current.bufferedCount).toBe(4);
    for (let n = 0; result.current.hasPrevious && n < 6; n++) {
      expect(keys()).toEqual(expected.slice(-keys().length));
      await act(async () => { await result.current.loadPrevious(); });
      await waitFor(() => expect(result.current.research.previousStatus).toBe("idle"));
    }
    expect(keys()).toEqual(expected);
    expect(result.current.hasPrevious).toBe(false);
    expect(result.current.bufferedCount).toBe(0);
    const reply = result.current.rows.find(row => row.key === "issue:comment:0112");
    if (reply?.source === "issue") expect(reply.entry.parent_id).toBe("0010");
    const researchRow = result.current.rows.find(row => row.key === "research:0000");
    expect(researchRow).toMatchObject({ message: { source_node_id: "provenance" } });
  });

  it("retries only the source whose older request failed", async () => {
    const { result } = open([]);
    await waitFor(() => expect(result.current.rows).toHaveLength(120));
    mocks.timeline.mockRejectedValueOnce(new Error("offline"));
    await act(async () => { await result.current.loadPrevious(); });
    await waitFor(() => expect(result.current.issue.previousStatus).toBe("error"));
    expect(result.current.issue.history.data?.nextCursor).toBe(id(66));
    expect(result.current.research.history.data?.nextCursor).toBe(id(6));
    await act(async () => { await result.current.loadPrevious(); });
    await waitFor(() => expect(result.current.issue.previousStatus).toBe("idle"));
    expect(mocks.messages).toHaveBeenCalledTimes(2);
    expect(mocks.timeline.mock.calls.slice(1).map(([, bounds]) => bounds.before)).toEqual([id(66), id(66)]);
    expect(result.current.rows).toHaveLength(240);
  });

  it("preserves the loaded window during concurrent paging, deletion, live delivery and multi-page reconnect", async () => {
    const { result, emit, reconnect } = open();
    await waitFor(() => expect(result.current.rows).toHaveLength(120));
    expect(result.current.rows.filter(row => row.key === "research:0125")).toHaveLength(1);
    const paused = deferred();
    const stale = serve(comments, { before: id(66) });
    mocks.timeline.mockImplementationOnce(async () => {
      await paused.promise;
      return stale;
    });
    let previous: ReturnType<typeof result.current.loadPrevious>;
    act(() => { previous = result.current.loadPrevious(); });
    await waitFor(() => expect(result.current.issue.previousStatus).toBe("loading"));
    comments = comments.filter(row => row.id !== id(60) && row.id !== id(95));
    messages.push(message(126));
    await act(async () => {
      emit("comment:deleted", { issue_id: scope.issueId, comment_id: id(95) });
      emit("node.message.created", { project_id: scope.projectId, node_id: scope.nodeId });
    });
    await waitFor(() => {
      expect(result.current.rows.some(row => row.key === "issue:comment:0095")).toBe(false);
      expect(result.current.rows.some(row => row.key === "research:0126")).toBe(true);
    });
    await act(async () => { paused.release(); await previous!; });
    await waitFor(() => expect(result.current.issue.history.data?.rows).toHaveLength(119));
    expect(result.current.rows.some(row => row.key === "issue:comment:0060")).toBe(false);

    messages.push(...Array.from({ length: 130 }, (_, i) => message(127 + i)));
    comments.push(...Array.from({ length: 130 }, (_, i) => entry(127 + i)));
    await act(async () => reconnect());
    await waitFor(() => {
      expect(result.current.rows.some(row => row.key === "research:0256")).toBe(true);
      expect(result.current.rows.some(row => row.key === "issue:comment:0256")).toBe(true);
    });
    expect(result.current.rows.some(row => row.key === "research:0006")).toBe(true);
    expect(result.current.rows.some(row => row.key === "issue:comment:0005")).toBe(false);
    expect(new Set(result.current.rows.map(row => row.key)).size).toBe(result.current.rows.length);
  });

  it("keeps pending sends and delayed reads in the original scope", async () => {
    const pause = deferred();
    mocks.messages.mockImplementationOnce(async () => {
      const old = serve(messages, {});
      await pause.promise;
      return old;
    });
    const pending = { message: message(140), status: "sending" as const };
    const { result, rerender } = open([pending]);
    expect(result.current.rows.map(row => row.key)).toEqual(["research:0140"]);
    const sibling = { ...scope, nodeId: "sibling", issueId: null };
    messages.push(message(126, sibling));
    rerender(sibling);
    await waitFor(() => expect(result.current.rows.map(row => row.key)).toEqual(["research:0126"]));
    await act(async () => pause.release());
    expect(result.current.rows.map(row => row.key)).toEqual(["research:0126"]);
    const foreign = { ...sibling, workspaceId: "other" };
    rerender(foreign);
    await waitFor(() => expect(result.current.research.history.isSuccess).toBe(true));
    expect(result.current.rows).toEqual([]);
  });
});
