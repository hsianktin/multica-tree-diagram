// The paging matrix lives in packages/core/issues/timeline-history.test.tsx.
// This file covers how realtime events meet a partly loaded timeline.
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import type { TimelineEntry } from "@multica/core/types";

const listTimelinePage = vi.hoisted(() => vi.fn());
const events = vi.hoisted(() => new Map<string, (payload: unknown) => void>());
vi.mock("@multica/core/api", async (original) => ({
  ...(await original<typeof import("@multica/core/api")>()),
  api: { listTimelinePage },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (name: string, fn: (payload: unknown) => void) => events.set(name, fn),
  useWSReconnect: vi.fn(),
}));

import { useIssueTimeline } from "./use-issue-timeline";

const at = (i: number) => new Date(Date.UTC(2026, 0, 1, 0, 0, i)).toISOString();
const entry = (id: string, i: number, parent_id: string | null = null): TimelineEntry => ({
  type: "comment", id, actor_type: "member", actor_id: "u", content: id, parent_id, created_at: at(i),
});
const created = (id: string, i: number, parent_id: string | null = null) =>
  events.get("comment:created")!({
    comment: {
      id, issue_id: "issue", author_type: "member", author_id: "u", content: id,
      type: "comment", parent_id, created_at: at(i), updated_at: at(i),
    },
  });

async function open() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const view = renderHook(() => useIssueTimeline("issue", "u"), {
    wrapper: ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    ),
  });
  await waitFor(() => expect(view.result.current.timeline).toHaveLength(2));
  const ids = () => view.result.current.timeline.map((e) => e.id);
  return { ...view, ids };
}

beforeEach(() => {
  listTimelinePage.mockReset();
  listTimelinePage.mockResolvedValueOnce({ entries: [entry("d", 40), entry("c", 30)], nextCursor: "cur" });
});

it("merges a previous page with a comment that arrived over the socket meanwhile", async () => {
  const { result, ids } = await open();
  expect(ids()).toEqual(["c", "d"]);
  let respond!: (page: unknown) => void;
  listTimelinePage.mockReturnValueOnce(new Promise((resolve) => { respond = resolve; }));
  let loading!: Promise<number>;
  act(() => { loading = result.current.loadPrevious(); });
  act(() => created("e", 50));
  await act(async () => {
    respond({ entries: [entry("b", 20), entry("a", 10)], nextCursor: null });
    await loading;
  });
  await waitFor(() => expect(ids()).toEqual(["a", "b", "c", "d", "e"]));
  act(() => created("e", 50));
  expect(ids()).toEqual(["a", "b", "c", "d", "e"]);
  expect(result.current.hasPrevious).toBe(false);
});

it("fetches the thread when a reply arrives for one that is not loaded", async () => {
  const { ids } = await open();
  listTimelinePage.mockResolvedValueOnce({
    entries: [entry("reply", 50, "a"), entry("d", 40), entry("c", 30), entry("a", 10)],
    nextCursor: "cur",
  });
  act(() => created("reply", 50, "a"));
  await waitFor(() => expect(ids()).toEqual(["a", "c", "d", "reply"]));
  expect(listTimelinePage).toHaveBeenLastCalledWith("issue", { limit: 2000, from: "cur" });
});

it("does not refetch for a reply to a loaded thread", async () => {
  const { ids } = await open();
  act(() => created("reply", 50, "c"));
  await waitFor(() => expect(ids()).toEqual(["c", "d", "reply"]));
  expect(listTimelinePage).toHaveBeenCalledTimes(1);
});
