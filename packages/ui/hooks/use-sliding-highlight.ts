import { useCallback, useLayoutEffect, useRef } from "react";

function isFullyVisible(rect: DOMRect, viewport: DOMRect) {
  return (
    rect.width > 0 &&
    rect.height > 0 &&
    rect.top >= Math.max(0, viewport.top) &&
    rect.bottom <= Math.min(window.innerHeight, viewport.bottom) &&
    rect.left >= Math.max(0, viewport.left) &&
    rect.right <= Math.min(window.innerWidth, viewport.right)
  );
}

// The highlight lives inside the selected row, so scrolling, resizing and pin
// changes need no position tracking. Only its transform travels between rows.
export function useSlidingHighlight() {
  const origin = useRef<{ rect: DOMRect; row: HTMLElement } | null>(null);
  // A commit without a selection breaks the handoff, even for synchronous navigation.
  useLayoutEffect(() => {
    origin.current = null;
  });

  return useCallback((node: HTMLSpanElement | null) => {
    if (!node) return;
    const previous = origin.current;
    origin.current = null;
    const viewport = node.closest<HTMLElement>("[data-highlight-viewport]");
    let animation: Animation | undefined;
    // An archived or virtualized-away row is no longer a valid origin.
    if (
      previous && viewport?.contains(previous.row) &&
      typeof node.animate === "function" &&
      !window.matchMedia("(prefers-reduced-motion: reduce)").matches
    ) {
      const from = previous.rect;
      const to = node.getBoundingClientRect();
      const bounds = viewport.getBoundingClientRect();
      if (from.top !== to.top && isFullyVisible(from, bounds) && isFullyVisible(to, bounds)) {
        animation = node.animate(
          [{ transform: `translateY(${from.top - to.top}px)` }, { transform: "translateY(0)" }],
          { duration: 180, easing: "cubic-bezier(0.2, 0, 0, 1)" },
        );
      }
    }

    return () => {
      // Sample before cancellation so a reversal starts at the painted position.
      const row = node.parentElement;
      if (row) {
        const departing = { rect: node.getBoundingClientRect(), row };
        origin.current = departing;
        // Only a replacement in this commit can use the departing position.
        // Virtualizers can unmount a row without rerendering the list owner.
        queueMicrotask(() => {
          if (origin.current === departing) origin.current = null;
        });
      }
      animation?.cancel();
    };
  }, []);
}
