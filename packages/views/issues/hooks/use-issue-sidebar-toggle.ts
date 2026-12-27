import { useCallback, useLayoutEffect, useRef, type RefObject, type TransitionEvent } from "react";
import type { Layout, PanelImperativeHandle } from "react-resizable-panels";
import { visibleRow } from "../../common/visible-conversation-row";

// Capture before the description moves between the timeline and the panel.
// The existing conversation scroll hook owns the bottom pin, including replies.
function holdConversation(scroller: HTMLElement, composer: HTMLElement, following: boolean) {
  const column = scroller.firstElementChild as HTMLElement;
  let pinned = following;
  let anchor = pinned ? undefined : visibleRow(scroller);
  let lastTop = scroller.scrollTop;
  const align = () => {
    if (!anchor || !scroller.contains(anchor.row)) return;
    const offset = anchor.row.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    scroller.scrollTop += offset - anchor.offset;
    lastTop = scroller.scrollTop;
  };
  // Follow the reader if they scroll or jump during a toggle.
  const onScroll = () => {
    if (!pinned && scroller.scrollTop !== lastTop) {
      lastTop = scroller.scrollTop;
      anchor = visibleRow(scroller);
    }
  };
  scroller.addEventListener("scroll", onScroll);
  const observer = new ResizeObserver(align);
  observer.observe(column);

  return {
    align,
    setPinned(next: boolean) {
      pinned = next;
      anchor = pinned ? undefined : visibleRow(scroller);
    },
    constrain(width: number) {
      // Both columns retain their CSS cap and responsive border-box padding.
      // Only the log reserves a scrollbar gutter on both edges.
      const gutter = scroller.offsetWidth - scroller.clientWidth;
      column.style.width = `min(100%, ${width - gutter}px)`;
      composer.style.width = `min(100%, ${width}px)`;
    },
    release() {
      observer.disconnect();
      scroller.removeEventListener("scroll", onScroll);
      column.style.removeProperty("width");
      composer.style.removeProperty("width");
      align();
      anchor = undefined;
    },
  };
}

export function useIssueSidebarToggle({
  issueId, scroller, following, panelRef, beginToggle, motionEnabled, open,
}: {
  issueId: string;
  scroller: HTMLElement | null;
  following: boolean;
  panelRef: RefObject<PanelImperativeHandle | null>;
  beginToggle: (open: boolean) => void;
  motionEnabled: boolean;
  open: boolean;
}) {
  const groupRef = useRef<HTMLDivElement>(null);
  const composerRef = useRef<HTMLDivElement>(null);
  const held = useRef<ReturnType<typeof holdConversation> | null>(null);
  const target = useRef<number | null>(null);
  const release = useCallback(() => {
    held.current?.release();
    held.current = null;
  }, []);

  useLayoutEffect(() => release, [issueId, scroller, release]);
  useLayoutEffect(() => held.current?.setPinned(following), [following]);
  useLayoutEffect(() => {
    if (!motionEnabled) release();
    else held.current?.align();
  }, [open, motionEnabled, release]);

  const toggle = useCallback((holdLayout = true) => {
    const panel = panelRef.current;
    if (!panel) return;
    const opening = panel.isCollapsed();
    const group = groupRef.current;
    const composer = composerRef.current;
    if (!holdLayout) release();
    else if (group && composer && scroller && !held.current) {
      held.current = holdConversation(scroller, composer, following);
    }

    // The imperative layout changes synchronously, even on rapid reversals.
    // getSize().inPixels, in contrast, measures the moving panel on screen.
    const before = panel.getSize().asPercentage;
    target.current = null;
    beginToggle(opening);
    if (opening) panel.expand();
    else panel.collapse();
    target.current = panel.getSize().asPercentage;

    if (holdLayout && group && !window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      const narrow = Math.max(before, target.current);
      held.current?.constrain((group.getBoundingClientRect().width * (100 - narrow)) / 100);
    }
  }, [panelRef, scroller, following, beginToggle, release]);

  const onLayoutChange = useCallback((layout: Layout) => {
    // A divider drag or group resize supersedes the programmatic destination.
    if (held.current && target.current !== null && layout.sidebar !== target.current) release();
  }, [release]);

  const onTransitionEnd = useCallback((event: TransitionEvent<HTMLDivElement>) => {
    if (event.propertyName === "flex-grow" && event.target === event.currentTarget) {
      release();
    }
  }, [release]);

  return { groupRef, composerRef, toggle, onLayoutChange, onTransitionEnd, release };
}
