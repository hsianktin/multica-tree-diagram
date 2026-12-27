"use client";

import { ProjectComputeActivity } from "../../compute/compute-activity";
import { useLayoutEffect, useRef, useState } from "react";
import {
  ArrowLeft,
  BookOpen,
  ChevronDown,
  ClipboardCopy,
  Download,
  ExternalLink,
  Pencil,
  Link2,
  MoreHorizontal,
  Plus,
  Settings2,
  SquareTerminal,
} from "lucide-react";
import { toast } from "sonner";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import type { Issue, IssueStatusCategory, Project } from "@multica/core/types";
import type { CoordinationSelection } from "@multica/core/projects/coordination";
import type { ProjectHomeAction, ProjectHomeLink, ProjectHomeSection } from "@multica/core/projects/home-template";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { useModalStore } from "@multica/core/modals";
import { PROJECT_STATUS_CONFIG } from "@multica/core/projects/config";
import { useUpdateProject } from "@multica/core/projects/mutations";
import { useProjectGalleryStore, useProjectViewStore } from "@multica/core/projects";
import { useT, useTimeAgo } from "../../i18n";
import { AppLink, useNavigation } from "../../navigation";
import { ActorAvatar } from "../../common/actor-avatar";
import { ContentEditor, ReadonlyContent } from "../../editor";
import { StatusIcon } from "../../issues/components/status-icon";
import { InlineMathText } from "../../issues/components/inline-math-text";
import { useStatusLabel } from "../../issues/utils/status-label";
import { ProjectResourcesSection } from "./project-resources-section";
import { useProjectStatusLabels } from "./labels";
import {
  RHYTHM_DAYS,
  categoryOf,
  formatDuration,
  hasOwnIcon,
  lede,
  plainTitle,
  visibleMarkdown,
  useProjectHomeData,
  useProjectHomeTemplate,
  type ProjectHomeData,
} from "./project-home-data";
import { flyToCapsule } from "./project-flight";
import { CoordinationSection } from "./coordination/section";

// Where a section lands is part of its meaning: work in the main column,
// context in the side column. Template order holds within each column.
const SIDE_TYPES = new Set(["links", "rhythm", "crew", "resources"]);

// What needs a person first: stuck, then moving, then waiting, then next.
const WORK_GROUPS: { category: IssueStatusCategory; limit: number }[] = [
  { category: "blocked", limit: 8 },
  { category: "in_progress", limit: 8 },
  { category: "in_review", limit: 8 },
  { category: "todo", limit: 5 },
];

// Ring segments, clockwise from 12 o'clock: closed work first.
const RING: { categories: IssueStatusCategory[]; className: string }[] = [
  { categories: ["done", "cancelled"], className: "stroke-foreground/85" },
  { categories: ["in_review"], className: "stroke-success" },
  { categories: ["in_progress"], className: "stroke-warning" },
  { categories: ["blocked"], className: "stroke-destructive" },
];

const BRIEF_COLLAPSED_PX = 260;

export const LINK_ICONS: Record<string, typeof Download> = {
  download: Download,
  link: Link2,
  book: BookOpen,
  docs: BookOpen,
  terminal: SquareTerminal,
};

export function linkIcon(link: ProjectHomeLink) {
  return LINK_ICONS[link.icon ?? ""] ?? (/\.(exe|msi|dmg|deb|rpm|appimage|zip|tar\.gz|pkg)$/i.test(link.url) ? Download : ExternalLink);
}

function SectionTitle({ children, aside }: { children: React.ReactNode; aside?: React.ReactNode }) {
  return (
    <div className="mb-3 flex items-baseline justify-between gap-3">
      <h2 className="text-label font-medium text-muted-foreground">{children}</h2>
      {aside && <span className="text-caption text-muted-foreground tabular-nums">{aside}</span>}
    </div>
  );
}

/** Progress as one glyph: the arc is closed work, colored arcs are work in flight. */
function ProgressRing({ model, label }: { model: ProjectHomeData["model"]; label: (c: IssueStatusCategory) => string }) {
  const size = 120;
  const stroke = 6;
  const r = (size - stroke) / 2;
  const circumference = 2 * Math.PI * r;
  const gap = model.total > 1 ? 3 : 0;
  let offset = 0;
  return (
    <div className="relative size-[120px] shrink-0">
      <svg viewBox={`0 0 ${size} ${size}`} className="size-full -rotate-90">
        <circle cx={size / 2} cy={size / 2} r={r} fill="none" strokeWidth={stroke} className="stroke-muted" />
        {model.total > 0 &&
          RING.map(({ categories, className }) => {
            const n = categories.reduce((sum, c) => sum + model.count(c), 0);
            if (n === 0) return null;
            const length = (n / model.total) * circumference;
            const dash = Math.max(0, length - gap);
            const el = (
              <circle
                key={categories[0]}
                cx={size / 2}
                cy={size / 2}
                r={r}
                fill="none"
                strokeWidth={stroke}
                strokeLinecap="butt"
                strokeDasharray={`${dash} ${circumference - dash}`}
                strokeDashoffset={-offset}
                className={cn(className, "transition-[stroke-dasharray] duration-700 ease-out")}
              >
                <title>{`${categories.map(label).join(" + ")} · ${n}`}</title>
              </circle>
            );
            offset += length;
            return el;
          })}
      </svg>
      <div className="absolute inset-0 flex flex-col items-center justify-center">
        <span className="text-display font-semibold leading-none tracking-[-0.03em] tabular-nums">
          {model.pct}
          <span className="text-body text-muted-foreground">%</span>
        </span>
        <span className="mt-1 text-caption text-muted-foreground tabular-nums">
          {model.done}/{model.total}
        </span>
      </div>
    </div>
  );
}

function IssueRow({ issue, trailing }: { issue: Issue; trailing?: React.ReactNode }) {
  const paths = useWorkspacePaths();
  return (
    <AppLink
      href={paths.issueDetail(issue.id)}
      className="group/row -mx-3 flex h-10 items-center gap-3 rounded-lg px-3 text-body transition-colors hover:bg-surface-hover"
    >
      <StatusIcon status={issue.status} category={categoryOf(issue)} className="size-4" />
      <span className="min-w-0 flex-1 truncate">
        <InlineMathText>{plainTitle(issue.title)}</InlineMathText>
      </span>
      <span className="hidden shrink-0 font-mono text-micro text-faint-foreground tabular-nums transition-colors group-hover/row:text-muted-foreground @xl:inline">
        {issue.identifier}
      </span>
      {trailing ??
        (issue.assignee_type && issue.assignee_id ? (
          <ActorAvatar actorType={issue.assignee_type} actorId={issue.assignee_id} size="sm" />
        ) : (
          <span className="size-5 shrink-0" />
        ))}
    </AppLink>
  );
}

/**
 * The brief: read as rendered prose, collapsed to a readable height; edited
 * on request. Editing always works on the full description, sync markers
 * included, so nothing a bridge relies on is lost.
 */
function Brief({ project, title }: { project: Project; title: string }) {
  const { t } = useT("projects");
  const updateProject = useUpdateProject();
  const bodyRef = useRef<HTMLDivElement | null>(null);
  const [expanded, setExpanded] = useState(false);
  const [editing, setEditing] = useState(false);
  const [overflows, setOverflows] = useState(false);
  const visible = visibleMarkdown(project.description);

  useLayoutEffect(() => {
    const el = bodyRef.current;
    if (!el) return;
    const measure = () => setOverflows(el.scrollHeight > BRIEF_COLLAPSED_PX + 24);
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [editing]);

  const collapsed = overflows && !expanded && !editing;
  return (
    <section>
      <SectionTitle
        aside={
          <button
            type="button"
            onClick={() => setEditing((v) => !v)}
            className="inline-flex items-center gap-1 text-label text-muted-foreground transition-colors hover:text-foreground"
          >
            {!editing && <Pencil className="size-3" />}
            {editing ? t(($) => $.home.done_editing) : t(($) => $.home.edit)}
          </button>
        }
      >
        {title}
      </SectionTitle>
      <div className={cn("relative", collapsed && "overflow-hidden")} style={collapsed ? { maxHeight: BRIEF_COLLAPSED_PX } : undefined}>
        <div ref={bodyRef}>
          {editing ? (
            <ContentEditor
              key={project.id}
              value={project.description || ""}
              placeholder={t(($) => $.detail.description_placeholder)}
              onUpdate={(md) => updateProject.mutate({ id: project.id, description: md || null })}
              debounceMs={1500}
            />
          ) : visible ? (
            <ReadonlyContent content={visible} />
          ) : (
            <button type="button" onClick={() => setEditing(true)} className="text-body text-faint-foreground hover:text-muted-foreground">
              {t(($) => $.detail.description_placeholder)}
            </button>
          )}
        </div>
        {collapsed && (
          <div className="pointer-events-none absolute inset-x-0 bottom-0 h-24 bg-gradient-to-t from-page-canvas to-transparent" />
        )}
      </div>
      {overflows && !editing && (
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="mt-2 inline-flex items-center gap-1 text-label text-muted-foreground transition-colors hover:text-foreground"
        >
          {expanded ? t(($) => $.home.show_less) : t(($) => $.home.show_more)}
          <ChevronDown className={cn("size-3.5 transition-transform", expanded && "rotate-180")} />
        </button>
      )}
    </section>
  );
}

// ---------------------------------------------------------------------------
// ProjectHome — the project at a glance, laid out by the workspace's shared
// Home template plus this project's override (see core/projects/home-template).
// ---------------------------------------------------------------------------

export function ProjectHome({
  project,
  onOpenIssues,
  onOpenCoordination,
  onCustomize,
}: {
  project: Project;
  onOpenIssues: () => void;
  onOpenCoordination?: (selection?: CoordinationSelection) => void;
  onCustomize?: () => void;
}) {
  const { t } = useT("projects");
  const wsId = useWorkspaceId();
  const statusLabel = useStatusLabel(wsId);
  const projectStatusLabels = useProjectStatusLabels();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const data = useProjectHomeData(project, wsId);
  const { isLoading, model, rhythm, leadName } = data;
  const { resolved: template } = useProjectHomeTemplate(project.id);
  // A cover the browser could not load is dropped, so the Home falls back to
  // its flat layout instead of a banner with a broken image. Keyed by URL: a
  // replaced cover gets a fresh try.
  const [coverFailed, setCoverFailed] = useState<string | null>(null);
  const resolved =
    template.cover && template.cover === coverFailed
      ? { ...template, cover: null, coverCredit: null, coverSource: null }
      : template;
  // Opened from the Projects gallery: the banner carries the way back, which
  // flies the cover into its capsule again (the gallery forgets it on arrival).
  const paths = useWorkspacePaths();
  const router = useNavigation();
  const fromGallery = useProjectGalleryStore((s) => s.returnable === project.id);
  const bannerRef = useRef<HTMLDivElement | null>(null);
  const backToGallery = () => {
    const banner = bannerRef.current;
    const toGallery = useProjectViewStore.getState().viewMode === "gallery";
    if (banner && toGallery) flyToCapsule(project.id, banner, resolved.cover);
    router.push(paths.projects());
  };

  const intro = lede(project.description);
  const statusCfg = PROJECT_STATUS_CONFIG[project.status];
  const newIssue = () => useModalStore.getState().open("create-issue", { project_id: project.id });

  const copyMarkdown = () => {
    const md = data.buildMarkdown({
      status: statusLabel,
      shipped: t(($) => $.home.section_shipped),
      brief: t(($) => $.home.section_brief),
    });
    void copyText(md).then((ok) => {
      if (ok) toast.success(t(($) => $.home.toast_copied));
    });
  };

  const actionsSection = resolved.sections.find((s) => s.type === "actions");
  const actions: ProjectHomeAction[] = actionsSection
    ? actionsSection.actions?.length
      ? actionsSection.actions
      : [{ kind: "new_issue" }]
    : [];
  const linkActions = actions.filter((a) => a.kind === "link" && a.url);
  const has = (kind: string) => actions.some((a) => a.kind === kind);

  const renderMain = (section: ProjectHomeSection & { id: string }): React.ReactNode => {
    switch (section.type) {
      case "lanes": {
        if (isLoading) {
          return (
            <div key={section.id} className="space-y-2">
              <Skeleton className="h-4 w-24" />
              {[0, 1, 2, 3].map((i) => (
                <Skeleton key={i} className="h-10 w-full" />
              ))}
            </div>
          );
        }
        if (model.total === 0) {
          return (
            <section key={section.id} className="rounded-2xl border border-dashed border-surface-border px-8 py-14 text-center">
              <p className="text-title-sm font-medium">{t(($) => $.home.no_issues)}</p>
              <p className="mx-auto mt-1 max-w-sm text-body text-muted-foreground">{t(($) => $.home.no_issues_hint)}</p>
              <Button className="mt-5" onClick={newIssue}>
                <Plus />
                {t(($) => $.home.action_new_issue)}
              </Button>
            </section>
          );
        }
        const groups = WORK_GROUPS.map((g) => ({ ...g, issues: model.groups.get(g.category) ?? [] })).filter((g) => g.issues.length > 0);
        const todo = model.lanes.find((l) => l.category === "todo")?.issues ?? [];
        if (groups.length === 0) {
          return (
            <p key={section.id} className="text-body text-muted-foreground">
              {t(($) => $.home.nothing_open)}
            </p>
          );
        }
        return (
          <div key={section.id} className="space-y-9">
            {groups.map(({ category, limit, issues }) => {
              const list = category === "todo" ? todo : issues;
              return (
                <section key={category}>
                  <SectionTitle aside={list.length}>
                    {category === "todo" ? t(($) => $.home.up_next) : statusLabel(category)}
                  </SectionTitle>
                  <div>
                    {list.slice(0, limit).map((issue) => (
                      <IssueRow key={issue.id} issue={issue} />
                    ))}
                  </div>
                  {list.length > limit && (
                    <button
                      type="button"
                      onClick={onOpenIssues}
                      className="mt-1 text-label text-muted-foreground transition-colors hover:text-foreground"
                    >
                      {t(($) => $.home.show_all, { count: list.length })}
                    </button>
                  )}
                </section>
              );
            })}
          </div>
        );
      }

      case "shipped":
        if (model.shipped.length === 0) return null;
        return (
          <section key={section.id}>
            <SectionTitle>{section.title || t(($) => $.home.section_shipped)}</SectionTitle>
            <div className="text-muted-foreground">
              {model.shipped.map((issue) => (
                <IssueRow
                  key={issue.id}
                  issue={issue}
                  trailing={<span className="w-14 shrink-0 text-right text-caption tabular-nums">{timeAgo(issue.updated_at)}</span>}
                />
              ))}
            </div>
          </section>
        );

      case "brief":
        return <Brief key={section.id} project={project} title={section.title || t(($) => $.home.section_brief)} />;

      case "markdown":
        if (!section.body?.trim()) return null;
        return (
          <section key={section.id}>
            {section.title && <SectionTitle>{section.title}</SectionTitle>}
            <ReadonlyContent content={section.body} />
          </section>
        );

      default:
        return null;
    }
  };

  const renderSide = (section: ProjectHomeSection & { id: string }): React.ReactNode => {
    switch (section.type) {
      case "links":
        if (!section.items?.length) return null;
        return (
          <section key={section.id}>
            <SectionTitle>{section.title || t(($) => $.home.section_links)}</SectionTitle>
            <div className="-mx-2">
              {section.items.map((link) => {
                const Icon = linkIcon(link);
                return (
                  <a
                    key={link.url}
                    href={link.url}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="group/link flex items-center gap-3 rounded-lg px-2 py-1.5 transition-colors hover:bg-surface-hover"
                  >
                    <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground transition-colors group-hover/link:text-foreground">
                      <Icon className="size-4" />
                    </span>
                    <span className="min-w-0">
                      <span className="block truncate text-body">{link.label}</span>
                      {link.note && <span className="block truncate text-caption text-muted-foreground">{link.note}</span>}
                    </span>
                  </a>
                );
              })}
            </div>
          </section>
        );

      case "rhythm":
        return (
          <section key={section.id}>
            <SectionTitle>{section.title || t(($) => $.home.section_rhythm, { count: RHYTHM_DAYS })}</SectionTitle>
            <div className="flex items-baseline gap-2">
              <span className="text-title font-semibold tabular-nums">{formatDuration(rhythm.seconds)}</span>
              <span className="text-caption text-muted-foreground tabular-nums">
                {t(($) => $.home.runs, { count: rhythm.runs })}
                {rhythm.failed > 0 && <span className="text-destructive"> · {t(($) => $.home.failed, { count: rhythm.failed })}</span>}
              </span>
            </div>
            <div className="mt-3 flex h-10 items-end gap-[2px]" role="img" aria-label={t(($) => $.home.section_rhythm, { count: RHYTHM_DAYS })}>
              {rhythm.days.map((d) => (
                <div
                  key={d.date}
                  className={cn(
                    "flex-1 rounded-[1.5px]",
                    d.seconds === 0 ? "h-[2px] bg-muted" : "bg-foreground/60",
                  )}
                  style={d.seconds > 0 ? { height: `${Math.max(8, (d.seconds / rhythm.max) * 100)}%` } : undefined}
                  title={`${d.date} · ${formatDuration(d.seconds)} · ${t(($) => $.home.runs, { count: d.runs })}`}
                />
              ))}
            </div>
            <ProjectComputeActivity wsId={wsId} projectId={project.id} />
          </section>
        );

      case "crew":
        if (model.crew.length === 0) return null;
        return (
          <section key={section.id}>
            <SectionTitle>{section.title || t(($) => $.home.section_crew)}</SectionTitle>
            <div className="space-y-1">
              {model.crew.map((p) => (
                <div key={`${p.type}:${p.id}`} className="flex h-8 items-center gap-2.5">
                  <ActorAvatar actorType={p.type} actorId={p.id} size="sm" enableHoverCard showStatusDot />
                  <span className="min-w-0 flex-1 truncate text-body">{getActorName(p.type, p.id)}</span>
                  <span className="shrink-0 text-caption text-muted-foreground tabular-nums">
                    {p.open > 0 ? t(($) => $.home.open, { count: p.open }) : p.seconds > 0 ? formatDuration(p.seconds) : ""}
                  </span>
                </div>
              ))}
            </div>
          </section>
        );

      case "resources":
        return <ProjectResourcesSection key={section.id} projectId={project.id} />;

      default:
        return null;
    }
  };

  const body = resolved.sections.filter((s) => s.type !== "hero" && s.type !== "actions");
  const main = body.filter((s) => !SIDE_TYPES.has(s.type)).map(renderMain).filter(Boolean);
  const side = body.filter((s) => SIDE_TYPES.has(s.type)).map(renderSide).filter(Boolean);
  const heroSection = resolved.sections.find((s) => s.type === "hero");

  return (
    <div className="@container flex-1 overflow-y-auto bg-page-canvas">
      {resolved.cover && (
        <div ref={bannerRef} data-project-cover={project.id} className="relative h-[clamp(160px,26vh,300px)] w-full overflow-hidden bg-muted">
          <img src={resolved.cover} alt="" draggable={false} onError={() => setCoverFailed(resolved.cover)} className="size-full object-cover" />
          {fromGallery && (
            <button
              type="button"
              onClick={backToGallery}
              className="absolute left-4 top-4 inline-flex h-9 items-center gap-1.5 rounded-full bg-black/45 pl-2.5 pr-3.5 text-label font-medium text-white backdrop-blur-md transition-colors hover:bg-black/60 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-white/80"
            >
              <ArrowLeft className="size-4" />
              {t(($) => $.detail.breadcrumb_fallback)}
            </button>
          )}
          {resolved.coverCredit && (
            <a
              href={resolved.coverSource ?? undefined}
              target="_blank"
              rel="noopener noreferrer"
              tabIndex={-1}
              className="absolute bottom-2 right-3 max-w-[60%] truncate rounded bg-black/35 px-1.5 py-0.5 text-micro text-white/80 backdrop-blur-sm"
            >
              {resolved.coverCredit}
            </a>
          )}
        </div>
      )}
      {!resolved.cover && fromGallery && (
        <div className="mx-auto w-full max-w-[1080px] px-5 pt-6 sm:px-10">
          <Button variant="ghost" size="sm" className="-ml-3" onClick={backToGallery}>
            <ArrowLeft />
            {t(($) => $.detail.breadcrumb_fallback)}
          </Button>
        </div>
      )}
      <div className={cn("mx-auto w-full max-w-[1080px] px-5 pb-24 sm:px-10", resolved.cover ? "pt-8 sm:pt-10" : "pt-10 sm:pt-14")}>
        {heroSection && (
          <header className="flex flex-col gap-8 @2xl:flex-row @2xl:items-start @2xl:justify-between">
            <div className="min-w-0 max-w-[62ch]">
              <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 text-label text-muted-foreground">
                {hasOwnIcon(project.icon) && <span className="text-title-sm leading-none">{project.icon}</span>}
                <span className="inline-flex items-center gap-1.5">
                  <span className={cn("size-1.5 rounded-full", statusCfg.dotColor)} />
                  {projectStatusLabels[project.status]}
                </span>
                {project.lead_type && project.lead_id && (
                  <span className="inline-flex items-center gap-1.5">
                    <ActorAvatar actorType={project.lead_type} actorId={project.lead_id} size="xs" enableHoverCard />
                    {leadName}
                  </span>
                )}
                {(project.start_date || project.due_date) && (
                  <span className="tabular-nums">
                    {project.start_date ?? "…"} – {project.due_date ?? "…"}
                  </span>
                )}
                {model.total > 0 && (
                  <span className="tabular-nums text-foreground @2xl:hidden">{`${model.pct}% · ${model.done}/${model.total}`}</span>
                )}
              </div>
              <h1 className="mt-4 text-[clamp(32px,4.2cqw,44px)] font-semibold leading-[1.08] tracking-[-0.03em] text-balance">
                {heroSection.title || project.title}
              </h1>
              {intro && <p className="mt-3 text-body-lg text-muted-foreground line-clamp-2 text-pretty">{intro}</p>}

              {actionsSection && (
                <div className="mt-7 flex flex-wrap items-center gap-2">
                  {has("new_issue") && (
                    <Button onClick={newIssue}>
                      <Plus />
                      {t(($) => $.home.action_new_issue)}
                    </Button>
                  )}
                  {has("issues") && (
                    <Button variant="ghost" onClick={onOpenIssues}>
                      {t(($) => $.home.open_board)}
                    </Button>
                  )}
                  {linkActions.map((a) => (
                    <Button key={a.url} variant="ghost" onClick={() => window.open(a.url, "_blank", "noopener,noreferrer")}>
                      {a.label ?? a.url}
                      <ExternalLink />
                    </Button>
                  ))}
                  <DropdownMenu>
                    <DropdownMenuTrigger
                      render={
                        <Button variant="ghost" size="icon" className="text-muted-foreground" aria-label={t(($) => $.home.more_actions)}>
                          <MoreHorizontal />
                        </Button>
                      }
                    />
                    <DropdownMenuContent align="start" className="w-52">
                      <DropdownMenuItem onClick={copyMarkdown} disabled={isLoading}>
                        <ClipboardCopy className="size-3.5" />
                        {t(($) => $.home.copy_markdown)}
                      </DropdownMenuItem>
                      {onCustomize && (
                        <DropdownMenuItem onClick={onCustomize}>
                          <Settings2 className="size-3.5" />
                          {t(($) => $.home.customize)}
                        </DropdownMenuItem>
                      )}
                    </DropdownMenuContent>
                  </DropdownMenu>
                </div>
              )}
            </div>
            {model.total > 0 && (
              <div className="hidden @2xl:block">
                <ProgressRing model={model} label={statusLabel} />
              </div>
            )}
          </header>
        )}

        <div
          className={cn(
            "mt-14 grid gap-14",
            main.length > 0 && side.length > 0 && "@4xl:grid-cols-[minmax(0,1fr)_17.5rem]",
          )}
        >
          {(main.length > 0 || onOpenCoordination) && (
            <div className="min-w-0 space-y-14">
              {onOpenCoordination && <CoordinationSection wsId={wsId} projectId={project.id} onOpen={onOpenCoordination} />}
              {main}
            </div>
          )}
          {side.length > 0 && <aside className="min-w-0 space-y-10">{side}</aside>}
        </div>
      </div>
    </div>
  );
}
