"use client";

import { useCallback, useMemo } from "react";
import { queryOptions, useQuery, useQueryClient, type QueryKey } from "@tanstack/react-query";
import { api } from "../api";
import type { NodeMessage } from "../api/schemas";
import { useWSScope } from "../realtime/hooks";
import {
  emptyResearchHistory,
  mergeResearchRows,
  projectResearchWindow,
  refreshResearchHistory,
  researchHistoryKeys,
  researchIssueRow,
  researchMessageRow,
  type ResearchHistoryRow,
  restartResearchHistory,
  type ReadResearchHistory,
  type ResearchHistoryPage,
} from "./research-history-model";

function useHistorySource(queryKey: QueryKey, read: ReadResearchHistory, enabled = true) {
  const head = queryOptions({
    queryKey,
    enabled,
    queryFn: async ({ client, signal }): Promise<ResearchHistoryPage> => {
      for (;;) {
        const loaded = client.getQueryData<ResearchHistoryPage>(queryKey);
        const page = await refreshResearchHistory(read, loaded?.nextCursor ?? undefined, !!loaded, signal);
        // A prepend that finished during refresh extended the range to reconcile.
        if (client.getQueryData(queryKey) === loaded) return page;
      }
    },
  });
  const history = useQuery(head);
  const previous = useQuery({
    queryKey: [...queryKey, "older"],
    enabled: false,
    gcTime: 0,
    retry: false,
    queryFn: async ({ client, signal }) => {
      const cursor = client.getQueryData<ResearchHistoryPage>(queryKey)?.nextCursor;
      if (!cursor) return 0;
      const filter = { queryKey, exact: true };
      for (;;) {
        signal.throwIfAborted();
        const revision = client.getQueryState(queryKey)?.dataUpdateCount;
        const page = await read({ before: cursor, signal });
        if (client.isFetching(filter)) await client.fetchQuery({ ...head, staleTime: 0 });
        signal.throwIfAborted();
        const loaded = client.getQueryData<ResearchHistoryPage>(queryKey);
        if (loaded?.nextCursor !== cursor) return 0;
        // A realtime refresh settled after this older request started. Re-read
        // the page so its stale copy cannot restore a deleted or edited row.
        if (client.getQueryState(queryKey)?.dataUpdateCount !== revision) continue;
        if (page.nextCursor === cursor) throw new Error("Research history cursor did not advance");
        const rows = mergeResearchRows(loaded.rows, page.rows);
        client.setQueryData<ResearchHistoryPage>(queryKey, { ...page, rows });
        return rows.length - loaded.rows.length;
      }
    },
  });
  return {
    history,
    loadPrevious: previous.refetch,
    previousStatus: previous.isFetching ? "loading" : previous.isError ? "error" : "idle",
  } as const;
}

export type { ResearchHistoryRow } from "./research-history-model";

export interface ResearchHistoryScope {
  workspaceId: string;
  projectId: string;
  nodeId: string | null;
  /** The validated, directly linked node issue or current Manager issue. */
  issueId: string | null;
}

export interface PendingResearchMessage {
  message: NodeMessage;
  status: "sending" | "failed";
}

export function useResearchHistory(scope: ResearchHistoryScope | null, pending?: readonly PendingResearchMessage[]) {
  const { workspaceId, projectId, nodeId, issueId } = scope ?? { workspaceId: "", projectId: "", nodeId: null, issueId: null };
  const client = useQueryClient();
  const research = useHistorySource(researchHistoryKeys.research(workspaceId, projectId, nodeId), async (options) => {
    const page = await api.listProjectMessagesPage(workspaceId, projectId, nodeId, options);
    return { rows: page.entries.map(researchMessageRow), nextCursor: page.nextCursor, floor: page.historyFloor ?? null };
  }, !!scope);
  const issue = useHistorySource(researchHistoryKeys.issue(workspaceId, issueId, projectId, nodeId), async (options) => {
    if (!issueId) return emptyResearchHistory;
    const page = await api.listTimelinePage(issueId, { ...options, workspaceId });
    if (page.nextCursor && !page.historyFloor) throw new Error("Issue history is missing its page boundary");
    return { rows: page.entries.map(researchIssueRow), nextCursor: page.nextCursor, floor: page.historyFloor ?? null };
  }, !!issueId);
  const reconcileResearch = useCallback(() => {
    void restartResearchHistory(client, researchHistoryKeys.research(workspaceId, projectId, nodeId));
  }, [client, workspaceId, projectId, nodeId]);
  useWSScope("project", scope?.projectId, reconcileResearch);

  const researchPage = research.history.data;
  const issuePage = issueId ? issue.history.data : emptyResearchHistory;
  const window = useMemo(() => {
    const scopedPending = (pending ?? []).flatMap(({ message, status }): ResearchHistoryRow[] =>
      message.workspace_id === workspaceId && message.project_id === projectId && message.node_id === nodeId
        ? [{ ...researchMessageRow(message), pending: status }]
        : []);
    return projectResearchWindow(researchPage, issuePage, scopedPending);
  }, [researchPage, issuePage, pending, workspaceId, projectId, nodeId]);
  const { loadResearch, loadIssue } = window;
  const loadResearchPrevious = research.loadPrevious;
  const loadIssuePrevious = issue.loadPrevious;
  const loadPrevious = useCallback(async () => {
    const results = await Promise.all([
      loadResearch && loadResearchPrevious({ cancelRefetch: false }),
      loadIssue && loadIssuePrevious({ cancelRefetch: false }),
    ]);
    return results.reduce((count, result) => count + (result ? result.data ?? 0 : 0), 0);
  }, [loadResearch, loadIssue, loadResearchPrevious, loadIssuePrevious]);
  return {
    ...window,
    hasPrevious: window.loadResearch || window.loadIssue,
    loadPrevious,
    research,
    issue,
  };
}
