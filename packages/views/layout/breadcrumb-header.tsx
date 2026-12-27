"use client";

import { Fragment, useLayoutEffect, useRef, type ReactNode } from "react";
import { ChevronRight } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { PageHeader } from "./page-header";
import { AppLink } from "../navigation";

/**
 * One ancestor crumb. Always a clickable link to the segment's container — the
 * breadcrumb expresses a containment chain, so every segment must navigate
 * somewhere. Non-navigable chrome (skeletons, "unknown" states) does NOT belong
 * here; omit the segment instead.
 */
export interface BreadcrumbSegment {
  href: string;
  /** Plain text, or a composed node (e.g. icon + label). */
  label: ReactNode;
  /**
   * Overrides the default `shrink-0`. Pass `flex items-center gap-1 min-w-0
   * max-w-72` for a truncating segment (e.g. a long project title).
   */
  className?: string;
}

interface BreadcrumbHeaderProps {
  /** Ancestor links, rendered left-to-right with chevron separators. */
  segments: BreadcrumbSegment[];
  /** The current page — non-clickable leaf. Caller controls styling/adornments. */
  leaf: ReactNode;
  /** Right-side actions. Individual controls can opt into shrinking. */
  actions?: ReactNode;
  /** Essential controls outside the horizontally scrolling action strip. */
  pinnedActions?: ReactNode;
  /** Far-left slot; replaces the mobile sidebar trigger. See `PageHeader`. */
  leading?: ReactNode;
  className?: string;
}

/**
 * Unified detail-page header: `{ancestor › ancestor › …} leaf  [actions]`.
 *
 * Replaces the per-page hand-rolled breadcrumbs that had drifted into four
 * different styles (workspace-name root, `/` separator, back-arrow, raw div).
 * The mental model is identical everywhere: the leading crumbs are the thing's
 * real containers and clicking one navigates up to it.
 */
export function BreadcrumbHeader({ segments, leaf, actions, pinnedActions, leading, className }: BreadcrumbHeaderProps) {
  const headerRef = useRef<HTMLElement>(null);

  useLayoutEffect(() => {
    const header = headerRef.current;
    if (!header) return;

    // The demo1 Electron wrapper publishes the widths of its overlaid window
    // controls and menu on the root. Its title-bar probe can miss a header
    // that grows into that area during a sidebar transition.
    const root = document.documentElement;
    const applyInset = () => {
      const controls = root.style.getPropertyValue("--mc-controls");
      if (!controls) return;

      const menu = root.style.getPropertyValue("--mc-button");
      const frameWidth = (parseFloat(controls) || 0) + (parseFloat(menu) || 0);
      const { right, top } = header.getBoundingClientRect();
      const inset = top < 48 && frameWidth > 0 && !root.classList.contains("mc-fullscreen")
        ? Math.max(0, Math.ceil(right - (window.innerWidth - frameWidth - 8)))
        : 0;
      // Override the wrapper's probe-based padding, which is also important.
      header.style.setProperty("padding-right", `max(calc(var(--spacing) * 4), ${inset}px)`, "important");
    };

    const resize = new ResizeObserver(applyInset);
    const frame = new MutationObserver(applyInset);
    resize.observe(header, { box: "border-box" });
    frame.observe(root, { attributes: true, attributeFilter: ["class", "style"] });
    window.addEventListener("resize", applyInset);
    applyInset();
    return () => {
      resize.disconnect();
      frame.disconnect();
      window.removeEventListener("resize", applyInset);
      header.style.removeProperty("padding-right");
    };
  }, []);

  return (
    <PageHeader ref={headerRef} leading={leading} className={cn("bg-background text-body", className)}>
      <div className="flex min-w-0 flex-auto items-center gap-1.5 overflow-x-auto [scrollbar-width:none]">
        {segments.map((segment) => (
          <Fragment key={segment.href}>
            <AppLink
              href={segment.href}
              newTabTitle={
                typeof segment.label === "string" ? segment.label : undefined
              }
              className={cn(
                "text-muted-foreground hover:text-foreground transition-colors",
                segment.className ?? "shrink-0",
              )}
            >
              {segment.label}
            </AppLink>
            <ChevronRight className="h-3 w-3 text-faint-foreground shrink-0" />
          </Fragment>
        ))}
        {leaf}
      </div>
      {actions ? (
        <div className="flex min-w-0 items-center gap-1 overflow-x-auto py-1 [scrollbar-width:none]">
          {actions}
        </div>
      ) : null}
      {pinnedActions && <div className="flex shrink-0 items-center gap-1">{pinnedActions}</div>}
    </PageHeader>
  );
}
