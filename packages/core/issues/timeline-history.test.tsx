/**
 * @vitest-environment jsdom
 */
import { QueryClientProvider, useQuery, type QueryClient } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { createQueryClient } from "../query-client";
import type { TimelineEntry, TimelinePage } from "../types";
import { issueKeys, issueTimelineOptions } from "./queries";
import { useTimelineHistory } from "./timeline-history";

const listTimelinePage = vi.hoisted(() => vi.fn());
vi.mock("../api", async (original) => ({
  ...(await original<typeof import("../api")>()),
  api: { listTimelinePage },
}));

const ISSUE = "issue-1";
const PAGE = 60;

function entry(i: number): TimelineEntry {
  return {
    type: "comment",
    id: `c-${String(i).padStart(4, "0")}`,
    actor_type: "member",
    actor_id: "u-1",
    content: `Comment ${i}`,
    created_at: new Date(Date.UTC(2026, 0, 1, 0, 0, i)).toISOString(),
  };
}

/** Keyset paging over `history`, newest first, as the server answers it. */
let history: TimelineEntry[];
function serve(
  options: { limit?: number; before?: string; from?: string } = {},
): TimelinePage {
  const older = history.filter((e) => !options.before || e.id < options.before);
  const inWindow = older.filter((e) => !options.from || e.id >= options.from);
  const entries = inWindow.slice(-(options.limit ?? PAGE));
  const first = entries[0]?.id;
  const more = first !== undefined && history.some((e) => e.id < first);
  return { entries: [...entries].reverse(), nextCursor: more ? first : null };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

let qc: QueryClient;
async function open() {
  const view = renderHook(
    () => ({ query: useQuery(issueTimelineOptions(ISSUE)), history: useTimelineHistory(ISSUE) }),
    {
      wrapper: ({ children }: { children: ReactNode }) => (
        <QueryClientProvider client={qc}>{children}</QueryClientProvider>
      ),
    },
  );
  await waitFor(() => expect(view.result.current.query.isSuccess).toBe(true));
  return view;
}
const ids = () => (qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE)) ?? []).map((e) => e.id);
const allIds = () => history.map((e) => e.id);

describe("useTimelineHistory", () => {
  beforeEach(() => {
    qc = createQueryClient();
    qc.setDefaultOptions({ queries: { ...qc.getDefaultOptions().queries, retry: false } });
    listTimelinePage.mockReset();
    listTimelinePage.mockImplementation(async (_id: string, options) => serve(options));
  });

  it.each([
    [0, 1],
    [1, 1],
    [60, 1],
    [61, 2],
    [150, 3],
  ])("reads %i entries in %i requests, oldest first, without repeats", async (count, requests) => {
    history = Array.from({ length: count }, (_, i) => entry(i));
    const { result } = await open();
    expect(ids()).toEqual(allIds().slice(-PAGE));

    const cursors: (string | undefined)[] = [undefined];
    while (result.current.history.hasPrevious) {
      cursors.push(ids()[0]);
      await act(() => result.current.history.loadPrevious());
    }
    expect(ids()).toEqual(allIds());

    // Exhausted: further calls send nothing.
    await act(() => result.current.history.loadPrevious());
    expect(listTimelinePage).toHaveBeenCalledTimes(requests);
    expect(listTimelinePage.mock.calls.map(([, options]) => options?.before)).toEqual(cursors);
  });

  it("sends one request when the same cursor is asked for twice", async () => {
    history = Array.from({ length: 100 }, (_, i) => entry(i));
    const { result } = await open();
    await act(async () => {
      await Promise.all([
        result.current.history.loadPrevious(),
        result.current.history.loadPrevious(),
      ]);
    });
    expect(listTimelinePage).toHaveBeenCalledTimes(2);
    expect(ids()).toEqual(allIds());
  });

  it("drops entries a page repeats and keeps the loaded copy", async () => {
    history = Array.from({ length: 100 }, (_, i) => entry(i));
    const { result } = await open();
    listTimelinePage.mockImplementationOnce(async (_id: string, options) => {
      const page = serve(options);
      return { ...page, entries: [{ ...entry(99), content: "stale" }, ...page.entries] };
    });
    await act(() => result.current.history.loadPrevious());
    expect(ids()).toEqual(allIds());
    const cached = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE))!;
    expect(cached.at(-1)?.content).toBe("Comment 99");
  });

  it("keeps the cursor after a failure and retries the same page", async () => {
    history = Array.from({ length: 100 }, (_, i) => entry(i));
    const { result } = await open();
    listTimelinePage.mockRejectedValueOnce(new Error("Offline"));
    await act(() => result.current.history.loadPrevious());
    expect(result.current.history).toMatchObject({ hasPrevious: true, previousStatus: "error" });
    expect(ids()).toHaveLength(PAGE);

    await act(() => result.current.history.loadPrevious());
    const [, failed, retried] = listTimelinePage.mock.calls.map(([, options]) => options?.before);
    expect(retried).toBe(failed);
    expect(result.current.history).toMatchObject({ hasPrevious: false, previousStatus: "idle" });
    expect(ids()).toEqual(allIds());
  });

  it("keeps an entry that arrives while a page is in flight", async () => {
    history = Array.from({ length: 100 }, (_, i) => entry(i));
    const { result } = await open();
    const page = deferred<TimelinePage>();
    listTimelinePage.mockReturnValueOnce(page.promise);
    const cursor = ids()[0];
    let loading!: Promise<number>;
    act(() => {
      loading = result.current.history.loadPrevious();
    });
    qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(ISSUE), (old) => [...old!, entry(100)]);
    await act(async () => {
      page.resolve(serve({ before: cursor }));
      await loading;
    });
    history.push(entry(100));
    expect(ids()).toEqual(allIds());
  });

  it("re-reads the loaded part on a refetch, with no gap and no lost history", async () => {
    history = Array.from({ length: 200 }, (_, i) => entry(i));
    const { result } = await open();
    await act(() => result.current.history.loadPrevious());
    expect(ids()).toEqual(allIds().slice(80));

    // More than a page arrived while disconnected.
    for (let i = 200; i < 280; i++) history.push(entry(i));
    await act(() => qc.invalidateQueries({ queryKey: issueKeys.timeline(ISSUE) }));
    expect(ids()).toEqual(allIds().slice(80));

    while (result.current.history.hasPrevious) {
      await act(() => result.current.history.loadPrevious());
    }
    expect(ids()).toEqual(allIds());
  });

  it("does not lose a page that lands during a refetch", async () => {
    history = Array.from({ length: 200 }, (_, i) => entry(i));
    const { result } = await open();
    const refetch = deferred<TimelinePage>();
    const stale = serve({ limit: 2000, from: ids()[0] });
    listTimelinePage.mockReturnValueOnce(refetch.promise);
    let refetching!: Promise<void>;
    act(() => {
      refetching = qc.invalidateQueries({ queryKey: issueKeys.timeline(ISSUE) });
    });
    await act(() => result.current.history.loadPrevious());
    await act(async () => {
      refetch.resolve(stale);
      await refetching;
    });
    expect(ids()).toEqual(allIds().slice(80));
    expect(result.current.history.hasPrevious).toBe(true);
  });

  it("keeps realtime changes that arrive while a refetch is in flight", async () => {
    history = Array.from({ length: 5 }, (_, i) => entry(i));
    await open();
    const key = issueKeys.timeline(ISSUE);
    const refetch = deferred<TimelinePage>();
    const stale = serve({ limit: 2000 });
    listTimelinePage.mockReturnValueOnce(refetch.promise);
    let refetching!: Promise<void>;
    act(() => {
      refetching = qc.invalidateQueries({ queryKey: key });
    });
    // The server read its rows before these three events were published.
    const edited = { ...entry(1), content: "edited", revision: 2 };
    act(() => {
      qc.setQueryData<TimelineEntry[]>(key, (old) => [
        ...old!.filter((e) => e.id !== entry(0).id).map((e) => (e.id === edited.id ? edited : e)),
        entry(5),
      ]);
    });
    await act(async () => {
      refetch.resolve(stale);
      await refetching;
    });
    expect(ids()).toEqual([1, 2, 3, 4, 5].map((i) => entry(i).id));
    expect(qc.getQueryData<TimelineEntry[]>(key)?.[0]?.content).toBe("edited");
  });

  it("drops entries the server no longer has on a refetch", async () => {
    history = Array.from({ length: 5 }, (_, i) => entry(i));
    await open();
    history.splice(2, 1);
    await act(() => qc.invalidateQueries({ queryKey: issueKeys.timeline(ISSUE) }));
    expect(ids()).toEqual(allIds());
  });
});
