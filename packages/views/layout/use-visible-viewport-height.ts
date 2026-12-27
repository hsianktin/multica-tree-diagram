"use client";

import { useEffect } from "react";

export const VISIBLE_HEIGHT_VAR = "--app-visible-height";

/**
 * Publish the height the window really shows as a CSS variable (DEMO1-1105).
 *
 * Some browsers in tablet split-screen / free-form windows (seen on a
 * HarmonyOS tablet browser) report `100svh` taller than the visible area, so
 * an `h-svh` shell is clipped and whatever is pinned to its bottom — the
 * agent status bar, the chat launcher's clearance — falls below the window
 * edge. `innerHeight` and the root element's `clientHeight` track the actual
 * window there; the shell sizes itself to the smaller of those and `100svh`,
 * so browsers that already agree see no change.
 */
export function measureVisibleHeight(win: Pick<Window, "innerHeight"> & { document: { documentElement: { clientHeight: number } } }): number | null {
  const candidates = [win.innerHeight, win.document.documentElement.clientHeight].filter(
    (h) => Number.isFinite(h) && h > 0,
  );
  return candidates.length ? Math.min(...candidates) : null;
}

export function useVisibleViewportHeight(): void {
  useEffect(() => {
    const root = document.documentElement;
    let frame = 0;
    const update = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        const h = measureVisibleHeight(window);
        if (h) root.style.setProperty(VISIBLE_HEIGHT_VAR, `${h}px`);
      });
    };
    update();
    window.addEventListener("resize", update);
    window.addEventListener("orientationchange", update);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", update);
      window.removeEventListener("orientationchange", update);
      root.style.removeProperty(VISIBLE_HEIGHT_VAR);
    };
  }, []);
}
