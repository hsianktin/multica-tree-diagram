"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronLeft, ChevronRight } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import type { Project } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { useProjectGalleryStore } from "@multica/core/projects";
import { PROJECT_STATUS_CONFIG } from "@multica/core/projects/config";
import type { ProjectHomeOverride } from "@multica/core/projects/home-template";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { useProjectStatusLabels } from "./labels";
import { pickNext, type NavDirection } from "./gallery-nav";
import { hasOwnIcon, lede, useProjectHomeTemplate } from "./project-home-data";

// The Projects gallery: the project under the pointer (or keyboard focus)
// takes the spotlight; below it, shelves of covers — what is active, then
// what is finished. Click or Enter opens a project, and its cover flies onto
// the project's Home.

const CLOSED = new Set(["completed", "cancelled"]);
const ARROWS: Record<string, NavDirection> = { ArrowUp: "up", ArrowDown: "down", ArrowLeft: "left", ArrowRight: "right" };

function Capsule({
  project,
  override,
  selected,
  onSpotlight,
  onOpen,
  onCoverError,
}: {
  project: Project;
  override?: ProjectHomeOverride;
  selected: boolean;
  onSpotlight: () => void;
  onOpen: () => void;
  onCoverError: () => void;
}) {
  const done = project.issue_count > 0 ? project.done_count / project.issue_count : 0;
  return (
    <div className="w-[17rem] shrink-0">
      <button
        type="button"
        data-project-capsule={project.id}
        aria-label={project.title}
        onMouseEnter={onSpotlight}
        onFocus={onSpotlight}
        onClick={onOpen}
        className={cn(
          "group/capsule relative block aspect-[16/9] w-full overflow-hidden rounded-[14px] bg-muted outline-none",
          "transition-[transform,box-shadow,opacity] duration-200 ease-out hover:-translate-y-1 hover:shadow-[var(--floating-shadow)]",
          "focus-visible:-translate-y-1 focus-visible:shadow-[0_0_0_2px_var(--color-page-canvas),0_0_0_4px_var(--color-foreground)]",
          !selected && "opacity-85",
        )}
      >
        {override?.cover ? (
          <img src={override.cover} alt="" draggable={false} loading="lazy" decoding="async" onError={onCoverError} className="size-full object-cover" />
        ) : (
          <span className="flex size-full flex-col justify-end p-4 text-left">
            {hasOwnIcon(project.icon) && <span className="mb-1.5 text-display leading-none">{project.icon}</span>}
            <span className="line-clamp-2 text-title font-semibold leading-tight tracking-tight">{project.title}</span>
          </span>
        )}
        {done > 0 && !CLOSED.has(project.status) && (
          <span className="absolute inset-x-0 bottom-0 h-1 bg-black/25">
            <span className="block h-full bg-white" style={{ width: `${Math.round(done * 100)}%` }} />
          </span>
        )}
      </button>
      <div className={cn("mt-2.5 truncate text-body transition-colors", selected ? "font-medium text-foreground" : "text-muted-foreground")}>
        {project.title}
      </div>
    </div>
  );
}

function Shelf({ title, count, children }: { title: string; count: number; children: React.ReactNode }) {
  const { t } = useT("projects");
  const rowRef = useRef<HTMLDivElement | null>(null);
  const [edges, setEdges] = useState({ start: true, end: true });

  const measure = useCallback(() => {
    const el = rowRef.current;
    if (!el) return;
    setEdges({ start: el.scrollLeft <= 2, end: el.scrollLeft + el.clientWidth >= el.scrollWidth - 2 });
  }, []);
  useEffect(() => {
    measure();
    const el = rowRef.current;
    if (!el) return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [measure, count]);

  const page = (dir: 1 | -1) => {
    const el = rowRef.current;
    if (el) el.scrollBy({ left: dir * el.clientWidth * 0.8, behavior: "smooth" });
  };

  return (
    <section className="group/shelf">
      <div className="mb-3 flex items-center justify-between gap-3 px-5 sm:px-10">
        <h2 className="text-label font-medium text-muted-foreground">
          {title} <span className="text-faint-foreground tabular-nums">{count}</span>
        </h2>
        <div className={cn("flex gap-1 transition-opacity", edges.start && edges.end && "invisible")}>
          <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.gallery.scroll_back)} disabled={edges.start} onClick={() => page(-1)}>
            <ChevronLeft />
          </Button>
          <Button variant="ghost" size="icon-sm" aria-label={t(($) => $.gallery.scroll_forward)} disabled={edges.end} onClick={() => page(1)}>
            <ChevronRight />
          </Button>
        </div>
      </div>
      <div
        ref={rowRef}
        onScroll={measure}
        className="flex gap-5 overflow-x-auto scroll-px-10 px-5 pb-3 pt-1 [scrollbar-width:none] sm:px-10 [&::-webkit-scrollbar]:hidden"
      >
        {children}
      </div>
    </section>
  );
}

export function ProjectGallery({ projects }: { projects: Project[] }) {
  const { t } = useT("projects");
  const projectStatusLabels = useProjectStatusLabels();
  const paths = useWorkspacePaths();
  const router = useNavigation();
  const { settings } = useProjectHomeTemplate("");
  const rootRef = useRef<HTMLDivElement | null>(null);

  // Arriving back from a project leaves its capsule in the spotlight.
  const [cameFrom] = useState(() => useProjectGalleryStore.getState().returnable);
  useEffect(() => useProjectGalleryStore.getState().forgetReturn(), []);

  const { active, closed } = useMemo(
    () => ({
      active: projects.filter((p) => !CLOSED.has(p.status)),
      closed: projects.filter((p) => CLOSED.has(p.status)),
    }),
    [projects],
  );
  const [spotlightId, setSpotlightId] = useState<string | null>(cameFrom);
  // Covers the browser could not load. They drop out of the spotlight choice
  // and render as if the project had none, instead of a broken-image box.
  const [failed, setFailed] = useState<ReadonlySet<string>>(() => new Set());
  const markFailed = useCallback(
    (id: string) => setFailed((prev) => (prev.has(id) ? prev : new Set(prev).add(id))),
    [],
  );
  const coverOf = (id: string) => (failed.has(id) ? undefined : settings.projects[id]?.cover);
  const overrideOf = (id: string) => {
    const o = settings.projects[id];
    return o && failed.has(id) ? { ...o, cover: undefined } : o;
  };
  // Until the reader points at something, lead with an active project that has a photo.
  const spotlight =
    projects.find((p) => p.id === spotlightId) ??
    active.find((p) => coverOf(p.id)) ??
    active[0] ??
    closed[0];
  const override = spotlight ? overrideOf(spotlight.id) : undefined;

  const open = useCallback(
    (project: Project) => {
      useProjectGalleryStore.getState().setReturnable(project.id);
      router.push(paths.projectDetail(project.id));
    },
    [paths, router],
  );

  // Arrows move between capsules the way they look laid out: along a shelf,
  // or to the nearest capsule on the shelf above or below.
  const onKeyDown = (e: React.KeyboardEvent) => {
    const dir = ARROWS[e.key];
    const root = rootRef.current;
    if (!dir || !root || !(e.target instanceof HTMLElement) || !e.target.hasAttribute("data-project-capsule")) return;
    const items = Array.from(root.querySelectorAll<HTMLElement>("[data-project-capsule]"));
    const next = pickNext(e.target.getBoundingClientRect(), items.map((el) => el.getBoundingClientRect()), dir);
    const target = next >= 0 ? items[next] : null;
    if (!target) return;
    e.preventDefault();
    target.focus({ preventScroll: true });
    target.scrollIntoView({ block: "nearest", inline: "nearest", behavior: "smooth" });
  };

  if (!spotlight) return null;
  const pct = spotlight.issue_count > 0 ? Math.round((spotlight.done_count / spotlight.issue_count) * 100) : 0;
  const open_ = spotlight.issue_count - spotlight.done_count;
  const intro = lede(spotlight.description);

  const shelf = (list: Project[]) =>
    list.map((p) => (
      <Capsule
        key={p.id}
        project={p}
        override={overrideOf(p.id)}
        selected={p.id === spotlight.id}
        onSpotlight={() => setSpotlightId(p.id)}
        onOpen={() => open(p)}
        onCoverError={() => markFailed(p.id)}
      />
    ));

  return (
    <div ref={rootRef} onKeyDown={onKeyDown} className="@container min-h-0 flex-1 overflow-y-auto bg-page-canvas pb-16">
      {/* Spotlight: the photo sits to the right, faded only where the text meets it. */}
      <section className={cn("relative isolate flex items-end overflow-hidden", override?.cover && "min-h-[clamp(260px,44vh,440px)]")}>
        {override?.cover && (
          <img
            key={spotlight.id}
            src={override.cover}
            alt=""
            draggable={false}
            decoding="async"
            onError={() => markFailed(spotlight.id)}
            className="absolute inset-y-0 right-0 -z-10 h-full w-[68%] object-cover animate-in fade-in duration-500 [mask-composite:intersect] [mask-image:linear-gradient(to_right,transparent,black_42%),linear-gradient(to_top,transparent,black_35%)]"
          />
        )}
        <div className="w-full max-w-[60ch] px-5 pb-8 pt-12 sm:px-10">
          <div className="flex items-center gap-2 text-label text-muted-foreground">
            <span className={cn("size-1.5 rounded-full", PROJECT_STATUS_CONFIG[spotlight.status].dotColor)} />
            {projectStatusLabels[spotlight.status]}
            {spotlight.issue_count > 0 && (
              <span className="tabular-nums">{`· ${pct}% · ${t(($) => $.home.open, { count: open_ })}`}</span>
            )}
          </div>
          <h2
            key={spotlight.id}
            data-gallery-spotlight=""
            className="mt-2 text-[clamp(36px,5cqw,64px)] font-bold leading-[0.98] tracking-[-0.035em] text-balance animate-in fade-in slide-in-from-bottom-1 duration-300"
          >
            {spotlight.title}
          </h2>
          {intro && <p className="mt-3 text-body-lg text-muted-foreground line-clamp-2 text-pretty">{intro}</p>}
          <Button
            className="mt-5"
            onClick={() => open(spotlight)}
          >
            {t(($) => $.gallery.open_project)}
          </Button>
        </div>
      </section>

      <div className="space-y-8 pt-2">
        {active.length > 0 && (
          <Shelf title={t(($) => $.gallery.active)} count={active.length}>
            {shelf(active)}
          </Shelf>
        )}
        {closed.length > 0 && (
          <Shelf title={t(($) => $.gallery.completed)} count={closed.length}>
            {shelf(closed)}
          </Shelf>
        )}
      </div>
    </div>
  );
}
