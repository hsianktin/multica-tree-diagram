/**
 * @vitest-environment jsdom
 */
import { QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";
import { projectKeys } from "../projects/queries";
import { useProjectTreeScope } from "./hooks";

const scope = vi.hoisted(() => ({
  onActive: undefined as (() => void) | undefined,
  release: vi.fn(),
  subscribeScope: vi.fn(),
}));

vi.mock("./provider", () => ({
  useWS: () => ({ subscribeScope: scope.subscribeScope }),
}));

describe("useProjectTreeScope", () => {
  it("joins the project scope and refetches the cached tree each time the server confirms it", () => {
    scope.subscribeScope.mockImplementation((_scope: string, _id: string, onActive?: () => void) => {
      scope.onActive = onActive;
      return scope.release;
    });
    const qc = new QueryClient();
    const treeKey = projectKeys.tree("ws-1", "project-1");
    qc.setQueryData(treeKey, { nodes: [], front_node_ids: ["expired"] });
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { unmount } = renderHook(() => useProjectTreeScope("ws-1", "project-1"), { wrapper });
    expect(scope.subscribeScope).toHaveBeenCalledWith("project", "project-1", expect.any(Function));
    // A remount reuses the cached tree until the scope is confirmed.
    expect(invalidate).not.toHaveBeenCalled();

    scope.onActive?.();
    expect(invalidate).toHaveBeenCalledWith({ queryKey: treeKey, exact: true, refetchType: "all" });
    expect(qc.getQueryState(treeKey)?.isInvalidated).toBe(true);
    // Again after a reconnect re-joins the room.
    scope.onActive?.();
    expect(invalidate).toHaveBeenCalledTimes(2);

    unmount();
    expect(scope.release).toHaveBeenCalledTimes(1);
  });

  it("reconciles a first tree request that started before the scope was active", async () => {
    scope.subscribeScope.mockImplementation((_scope: string, _id: string, onActive?: () => void) => {
      scope.onActive = onActive;
      return scope.release;
    });
    const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
    const treeKey = projectKeys.tree("ws-1", "project-1");
    const preSubscribeResponse = Promise.withResolvers<{ front_node_ids: string[] }>();
    const current = { front_node_ids: [] };
    const fetchTree = vi.fn().mockImplementationOnce(() => preSubscribeResponse.promise).mockResolvedValue(current);
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const { result } = renderHook(() => {
      const tree = useQuery({ queryKey: treeKey, queryFn: fetchTree });
      useProjectTreeScope("ws-1", "project-1");
      return tree;
    }, { wrapper });
    expect(fetchTree).toHaveBeenCalledTimes(1);
    expect(qc.getQueryData(treeKey)).toBeUndefined();

    // The Front expired before this client was subscribed, so it has no event
    // to invalidate the old first request. Its response arrives after the ack.
    await act(async () => {
      scope.onActive?.();
      preSubscribeResponse.resolve({ front_node_ids: ["expired-before-ack"] });
    });

    await waitFor(() => expect(result.current.data).toEqual(current));
    expect(fetchTree).toHaveBeenCalledTimes(2);
  });
});
