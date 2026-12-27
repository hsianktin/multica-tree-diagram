// Lazy rendering for long issue timelines (DEMO1-1388).
//
// A long issue, such as a project manager's coordination issue, runs to hundreds
// of messages. It renders only its newest window; older items sit behind a
// "Show earlier" control that reveals them a step at a time.

/** A timeline at or below this many items renders whole. */
export const TIMELINE_WINDOW_MIN_ITEMS = 60;
/** Items in the initial window, and items each "Show earlier" reveals. */
export const TIMELINE_WINDOW_STEP = 40;

type Identified = { readonly id: string };

/**
 * Index of the first timeline item to render. `anchorId` is the first item the
 * reader has revealed; anchoring by id rather than by count keeps the window
 * from sliding forward under the reader as new comments arrive. A missing or
 * deleted anchor falls back to the newest window.
 */
export function timelineWindowStart(
  items: readonly Identified[],
  anchorId: string | undefined,
): number {
  if (items.length <= TIMELINE_WINDOW_MIN_ITEMS) return 0;
  if (anchorId !== undefined) {
    const i = items.findIndex((it) => it.id === anchorId);
    if (i >= 0) return i;
  }
  return items.length - TIMELINE_WINDOW_STEP;
}

/** Start index after one "Show earlier" step. */
export function earlierWindowStart(start: number): number {
  return Math.max(0, start - TIMELINE_WINDOW_STEP);
}

/**
 * Start index actually rendered. In-page find needs every item in the DOM, and
 * a deep link must render its target, so both widen the window.
 */
export function effectiveWindowStart(
  windowStart: number,
  { findOpen, targetIndex }: { findOpen: boolean; targetIndex: number },
): number {
  if (findOpen) return 0;
  if (targetIndex >= 0) return Math.min(windowStart, targetIndex);
  return windowStart;
}
