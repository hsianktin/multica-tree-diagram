import { create } from "zustand";

/**
 * Per-issue anchor of the lazily rendered timeline window (DEMO1-1388): the id
 * of the oldest timeline item the reader has revealed with "Show earlier".
 * Absent means the default newest window.
 *
 * Deliberately NOT persisted: a reload opens a long issue on its latest
 * discussion again. It lives in a store rather than component state so the
 * window survives the issue view remounting (tab switches), where scroll
 * restoration expects the same rows above the viewport.
 */
interface TimelineWindowStore {
  anchorByIssue: Record<string, string>;
  setAnchor: (issueId: string, itemId: string) => void;
}

export const useTimelineWindowStore = create<TimelineWindowStore>()((set) => ({
  anchorByIssue: {},
  setAnchor: (issueId, itemId) =>
    set((s) =>
      s.anchorByIssue[issueId] === itemId
        ? s
        : { anchorByIssue: { ...s.anchorByIssue, [issueId]: itemId } },
    ),
}));

/** Selector for one issue's anchor (a string, so the reference is stable). */
export function selectTimelineWindowAnchor(issueId: string) {
  return (s: TimelineWindowStore): string | undefined => s.anchorByIssue[issueId];
}
