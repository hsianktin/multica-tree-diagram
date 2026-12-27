import { useCallback, useLayoutEffect, useRef, useState } from "react";

type UseConversationScrollArgs = {
  restoreKey: string;
  scrollContainerEl: HTMLElement | null;
  /** The conversation has rendered, so its height means something. */
  ready: boolean;
  /** A deep link still has to land; it owns the first scroll. */
  disabled?: boolean;
  /**
   * The offset the platform's tab memento captured from the live DOM when the
   * view was left. It wins over this hook's own offset, which only hears
   * scroll events.
   */
  overrideTop?: number;
};

/** Closer to the end than this counts as reading the latest message. */
const FOLLOW_THRESHOLD_PX = 24;
const CACHE_MAX_SIZE = 100;

/** Where a reader left each conversation. "end" follows new messages. */
const positions = new Map<string, number | "end">();

function savePosition(key: string, position: number | "end") {
  positions.delete(key);
  if (positions.size >= CACHE_MAX_SIZE) {
    const oldest = positions.keys().next().value;
    if (oldest !== undefined) positions.delete(oldest);
  }
  positions.set(key, position);
}

/**
 * Scrolling for a conversation that reads newest-last. It opens at the latest
 * message and stays there while messages arrive or images load, until the
 * reader scrolls up. Coming back returns to where the reader was.
 */
export function useConversationScroll({
  restoreKey,
  scrollContainerEl,
  ready,
  disabled = false,
  overrideTop,
}: UseConversationScrollArgs) {
  const following = useRef(true);
  const restoredKey = useRef<string | null>(null);
  const [atEnd, setAtEnd] = useState(true);

  const setFollowing = useCallback((value: boolean) => {
    following.current = value;
    setAtEnd(value);
  }, []);

  useLayoutEffect(() => {
    if (!scrollContainerEl || !ready || restoredKey.current === restoreKey) return;
    restoredKey.current = restoreKey;
    if (disabled) {
      setFollowing(false);
      return;
    }
    const saved = positions.get(restoreKey);
    const top = saved === "end" ? undefined : (overrideTop ?? saved);
    setFollowing(top === undefined);
    if (top === undefined) {
      scrollContainerEl.scrollTop = scrollContainerEl.scrollHeight;
      return;
    }
    return restoreScrollTopWithRetry(scrollContainerEl, top);
  }, [scrollContainerEl, restoreKey, ready, disabled, overrideTop, setFollowing]);

  useLayoutEffect(() => {
    if (!scrollContainerEl || !ready) return;
    const el = scrollContainerEl;
    let lastTop = el.scrollTop;
    const onScroll = () => {
      const top = el.scrollTop;
      if (el.scrollHeight - top - el.clientHeight < FOLLOW_THRESHOLD_PX) setFollowing(true);
      // Content that grew since our own pin also leaves a distance to the end.
      // Only moving up means the reader left it.
      else if (top < lastTop) setFollowing(false);
      lastTop = top;
      savePosition(restoreKey, following.current ? "end" : top);
    };
    const pin = () => {
      if (!following.current) return;
      el.scrollTop = el.scrollHeight;
      // A sidebar reversal can rewrap rows again before the scroll event.
      // Measure the next movement from the browser's clamped position.
      lastTop = el.scrollTop;
    };
    el.addEventListener("scroll", onScroll, { passive: true });
    // The viewport shrinks when the composer grows; the content grows with new
    // messages, streamed runs and late-loading images.
    const observer = new ResizeObserver(pin);
    observer.observe(el);
    if (el.firstElementChild) observer.observe(el.firstElementChild);
    return () => {
      el.removeEventListener("scroll", onScroll);
      observer.disconnect();
    };
  }, [scrollContainerEl, restoreKey, ready, setFollowing]);

  /** Go to the latest message and follow from there. */
  const scrollToEnd = useCallback(() => {
    setFollowing(true);
    if (scrollContainerEl) scrollContainerEl.scrollTop = scrollContainerEl.scrollHeight;
  }, [scrollContainerEl, setFollowing]);

  /** Stop following, for a jump to an older message. */
  const release = useCallback(() => setFollowing(false), [setFollowing]);

  return { atEnd, scrollToEnd, release };
}

function restoreScrollTopWithRetry(el: HTMLElement, target: number) {
  let attempts = 0;
  let stableFrames = 0;
  let frameId = 0;
  el.scrollTop = target;
  // Markdown and images reach their height over several frames, and until then
  // the offset is clamped.
  const tick = () => {
    attempts += 1;
    if (Math.abs(el.scrollTop - target) <= 1) {
      stableFrames += 1;
    } else {
      stableFrames = 0;
      el.scrollTop = target;
    }
    if (stableFrames < 2 && attempts < 30) frameId = requestAnimationFrame(tick);
  };
  frameId = requestAnimationFrame(tick);
  return () => cancelAnimationFrame(frameId);
}
