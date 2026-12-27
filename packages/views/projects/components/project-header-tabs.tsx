"use client";

import { startTransition, useLayoutEffect, useOptimistic, useRef } from "react";
import { Tabs as TabsPrimitive } from "@base-ui/react/tabs";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { useT } from "../../i18n";

export type ProjectDetailTab = "tree" | "chat" | "home" | "issues" | "swimlanes" | "consensus" | "reports" | "files" | "coordination";

// The indicator owns the active surface. Keep the label and focus ring immediate.
const triggerClass = [
  "flex-none scroll-mx-1 px-2 text-label transition-none focus-visible:ring-2",
  "data-active:bg-transparent dark:data-active:bg-transparent dark:data-active:border-transparent",
  "group-data-[variant=default]/tabs-list:data-active:shadow-none",
].join(" ");

// Scroll only the strip, leaving room for the focus ring at the clipped edges.
function revealTab(viewport: HTMLDivElement, tab: Element | null) {
  if (!tab || viewport.scrollWidth <= viewport.clientWidth) return;
  const bounds = viewport.getBoundingClientRect();
  const target = tab.getBoundingClientRect();
  const margin = 3;
  if (target.left < bounds.left + margin) viewport.scrollLeft += target.left - bounds.left - margin;
  else if (target.right > bounds.right - margin) viewport.scrollLeft += target.right - bounds.right + margin;
}

export function ProjectHeaderTabs({ value, isResearch, onSelect }: {
  value: ProjectDetailTab;
  isResearch: boolean;
  onSelect: (view: ProjectDetailTab) => void;
}) {
  const { t } = useT("projects");
  const [selected, select] = useOptimistic(value);
  const viewportRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    if (viewport) revealTab(viewport, viewport.querySelector('[aria-selected="true"]'));
  }, [selected]);

  // A narrower header or a change in label width can hide the keyboard cursor.
  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    const list = listRef.current;
    if (!viewport || !list) return;
    const resize = new ResizeObserver(() => {
      revealTab(viewport, list.querySelector('[role="tab"]:focus') ?? list.querySelector('[aria-selected="true"]'));
    });
    resize.observe(viewport);
    resize.observe(list);
    return () => resize.disconnect();
  }, []);

  return (
    <Tabs
      ref={viewportRef}
      value={selected}
      onValueChange={(next) => {
        // Keep selection responsive while the route and panel catch up.
        const view = next as ProjectDetailTab;
        startTransition(() => {
          select(view);
          onSelect(view);
        });
      }}
      className="ml-2 min-w-0 overflow-x-auto [scrollbar-width:none]"
    >
      <TabsList ref={listRef} className="relative w-max p-0.5 group-data-horizontal/tabs:h-7">
        <TabsPrimitive.Indicator
          className="pointer-events-none absolute left-0 top-(--active-tab-top) h-(--active-tab-height)
            w-(--active-tab-width) translate-x-(--active-tab-left) rounded-md border border-transparent
            bg-background shadow-sm dark:border-input dark:bg-input/30
            motion-safe:transition-[translate,width] motion-safe:duration-150 motion-safe:ease-out motion-reduce:transition-none"
        />
        {isResearch && (
          <>
            <TabsTrigger value="tree" className={triggerClass}>{t(($) => $.tree.tab)}</TabsTrigger>
            <TabsTrigger value="chat" className={triggerClass}>{t(($) => $.tree.inspector.chat_tab)}</TabsTrigger>
          </>
        )}
        <TabsTrigger value="coordination" className={triggerClass}>{t(($) => $.coordination.menu)}</TabsTrigger>
        {isResearch && (
          <>
            <TabsTrigger value="swimlanes" className={triggerClass}>
              <span className="hidden sm:inline">{t(($) => $.telemetry.tab)}</span>
              <span className="sm:hidden">{t(($) => $.telemetry.short_tab)}</span>
            </TabsTrigger>
            <TabsTrigger value="reports" className={triggerClass}>{t(($) => $.reports.tab)}</TabsTrigger>
            <TabsTrigger value="consensus" className={triggerClass}>{t(($) => $.consensus.tab)}</TabsTrigger>
          </>
        )}
        <TabsTrigger value="files" className={triggerClass}>{t(($) => $.files.tab)}</TabsTrigger>
        <TabsTrigger value="home" className={triggerClass}>{t(($) => $.home.tab_home)}</TabsTrigger>
        {(!isResearch || value === "issues") && (
          <TabsTrigger value="issues" className={triggerClass}>{t(($) => $.home.tab_issues)}</TabsTrigger>
        )}
      </TabsList>
    </Tabs>
  );
}
