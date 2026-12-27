import { useLayoutEffect, useRef } from "react";
import type { TimelineEntry } from "@multica/core/types";

function reducedMotion() {
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

// Match sortTimelineEntriesAsc without retaining any comment content.
function position(entry: TimelineEntry) {
  return `${entry.created_at} ${entry.id}`;
}

/** One cursor per mounted conversation. Look only at the new end of the
 * full timeline, so widening the window or unfolding a thread is silent. */
export function CommentArrivals({ timeline, findRow }: {
  timeline: readonly TimelineEntry[];
  findRow: (id: string) => Element | null | undefined;
}) {
  const latest = useRef<string | null>(null);
  useLayoutEffect(() => {
    const previous = latest.current;
    const last = timeline.at(-1);
    const end = last ? position(last) : "";
    // Never rewind on deletion, including a delete followed by rollback.
    if (previous !== null && end <= previous) return;
    latest.current = end;
    if (previous === null || reducedMotion()) return;

    for (let i = timeline.length - 1; i >= 0; i--) {
      const entry = timeline[i]!;
      if (position(entry) <= previous) break;
      if (entry.type !== "comment") continue;
      findRow(entry.id)?.querySelector(":scope > [data-message-role]")?.animate?.(
        [{ opacity: 0 }, { opacity: 1 }],
        { duration: 140, easing: "ease-out" },
      );
    }
  }, [timeline, findRow]);
  return null;
}

// The mutation removes the row immediately. Fade only on explicit confirmation,
// never retaining a snapshot past a cache removal, fold or access change.
export async function fadeBeforeDelete(body: HTMLElement | null, remove: () => void) {
  if (!body?.animate || reducedMotion()) return remove();
  if (body.inert) return;
  body.inert = true;
  const fade = body.animate([{ opacity: 1 }, { opacity: 0 }], {
    duration: 100, easing: "ease-in", fill: "forwards",
  });
  // A suspended animation clock must not lose a confirmed action.
  let timeout: number | undefined;
  try {
    await Promise.race([
      fade.finished.catch(() => {}),
      new Promise<void>((resolve) => { timeout = window.setTimeout(resolve, 200); }),
    ]);
    window.clearTimeout(timeout);
    await remove();
  } finally {
    // Restore the original if the mutation failed and the row survived.
    fade.cancel();
    body.inert = false;
  }
}
