"use client";

import { useCallback, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { TimelineEntry } from "../types";
import { issueKeys, issueTimelinePagingOptions, type TimelinePaging } from "./queries";
import { sortTimelineEntriesAsc } from "./timeline-sort";

/**
 * Add a page to the loaded entries. An entry already in the cache wins: realtime
 * events keep it at least as fresh as the page.
 */
export function mergeTimelinePage(
  loaded: readonly TimelineEntry[],
  page: readonly TimelineEntry[],
): TimelineEntry[] {
  const seen = new Set(loaded.map((entry) => entry.id));
  const merged = [...loaded];
  for (const entry of page) {
    if (seen.has(entry.id)) continue;
    seen.add(entry.id);
    merged.push(entry);
  }
  return sortTimelineEntriesAsc(merged);
}

export type TimelineHistoryStatus = "idle" | "loading" | "error";

/** On-demand loading of the entries older than the loaded part of a timeline. */
export function useTimelineHistory(issueId: string) {
  const qc = useQueryClient();
  const { data: paging } = useQuery(issueTimelinePagingOptions(issueId));
  // Tagged with the issue so a reused instance does not show another's state.
  const [request, setRequest] = useState<{ issueId: string; status: TimelineHistoryStatus }>();
  const inFlight = useRef<string | null>(null);

  /** Resolves to the number of entries added; 0 when nothing was loaded. */
  const loadPrevious = useCallback(async (): Promise<number> => {
    const timelineKey = issueKeys.timeline(issueId);
    const pagingKey = issueKeys.timelinePaging(issueId);
    const cursor = qc.getQueryData<TimelinePaging>(pagingKey)?.nextCursor;
    if (!cursor || inFlight.current === issueId) return 0;
    inFlight.current = issueId;
    setRequest({ issueId, status: "loading" });
    let status: TimelineHistoryStatus = "idle";
    try {
      const page = await api.listTimelinePage(issueId, { before: cursor });
      // Another reader of this issue already moved the cursor past this page.
      if (qc.getQueryData<TimelinePaging>(pagingKey)?.nextCursor !== cursor) return 0;
      // Merge into the cache as it is now, not as it was when the request
      // left: realtime entries may have arrived in between.
      const loaded = qc.getQueryData<TimelineEntry[]>(timelineKey) ?? [];
      const merged = mergeTimelinePage(loaded, page.entries);
      qc.setQueryData(timelineKey, merged);
      qc.setQueryData<TimelinePaging>(pagingKey, {
        nextCursor: page.nextCursor,
        firstCommentId: page.firstCommentId,
      });
      return merged.length - loaded.length;
    } catch {
      // The cursor is untouched, so calling again retries the same page.
      status = "error";
      return 0;
    } finally {
      if (inFlight.current === issueId) inFlight.current = null;
      setRequest((current) => (current?.issueId === issueId ? { issueId, status } : current));
    }
  }, [qc, issueId]);

  return {
    hasPrevious: !!paging?.nextCursor,
    firstCommentId: paging?.firstCommentId ?? null,
    previousStatus: request?.issueId === issueId ? request.status : "idle",
    loadPrevious,
  };
}
