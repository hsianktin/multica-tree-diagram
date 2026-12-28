"use client";

import { useCallback, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { agentWaitingEventsKey } from "@multica/core/agents";
import { ArrowUpRight, ChevronDown, RefreshCw } from "lucide-react";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { computeListOptions, type ComputeSnapshot } from "@multica/core/compute";
import {
  workspaceProgressOptions,
  type WorkspaceProgress,
} from "@multica/core/workspace/queries";
import { isReminderHidden, useProgressReminders } from "@multica/core/workspace/progress-reminders";
import { useProgressView } from "@multica/core/workspace/progress-view";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";
import { PageHeader } from "../layout/page-header";
import { AppLink, currentPath, useNavigation } from "../navigation";
import { useRestoredScrollRef } from "../platform/scroll-restoration";
import {
  arrange,
  busy,
  filters,
  inOrder,
  isRecorded,
  isStale,
  openingRange,
  readFilters,
  requestWindow,
  spans,
  staleDays,
  summarize,
  windows,
  type ProjectWork,
  type Range,
} from "./model";
import { Fold, useReorder, useSteadyScroll } from "./motion";
import { QuietProjects, StaleProjects } from "./quiet-projects";
import { LiveActivity, HomeResourceWaits, MentionList } from "./running-tasks";
import { useProgressSync } from "./use-progress-sync";
import { Band, columns, Scale, stripes, waitStripes, useDuration, WorkLine } from "./timeline";

// Live events normally arrive first. Also catch missed events while Home is
// visible and fetch immediately when returning to a background tab.
const liveRefresh = {
  refetchInterval: 15_000,
  refetchOnWindowFocus: "always",
  refetchOnReconnect: "always",
} as const;

export function HomePage() {
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  useProgressSync(wsId);
  const memberId = useAuthStore((s) => s.user?.id) ?? "";
  const floatingChat = useChatStore((s) => s.floatingChatEnabled);
  const nav = useNavigation();
  const { range: chosen } = readFilters(nav.searchParams);
  const progress = useQuery({
    ...workspaceProgressOptions(wsId, memberId, requestWindow(chosen ?? "24h")),
    ...liveRefresh,
  });
  const compute = useQuery({ ...computeListOptions(wsId), ...liveRefresh, enabled: !!wsId && !!memberId });
  const { t } = useT("workspace");
  const locale = useLocale();
  const refresh = () => {
    void progress.refetch();
    void compute.refetch();
    void queryClient.invalidateQueries({ queryKey: agentWaitingEventsKey(wsId) });
  };
  const scope = JSON.stringify([wsId, memberId, currentPath(nav)]);
  const snapshot = progress.data;
  return (
    // Reserve the launcher outside the scroller so row actions stay clickable at any scroll position.
    <div
      className={cn("@container flex min-h-0 min-w-0 flex-1 flex-col", floatingChat && "pb-chat-launcher")}
      data-testid="workspace-home"
    >
      <PageHeader>
        <h1 className="flex-1 truncate text-body font-medium">{t(($) => $.home.title)}</h1>
        {snapshot && (
          <time dateTime={snapshot.as_of} className="text-caption text-muted-foreground">
            {t(($) => $.home.updated, {
              time: new Date(snapshot.as_of).toLocaleTimeString(locale, {
                hour: "2-digit",
                minute: "2-digit",
              }),
            })}
          </time>
        )}
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={t(($) => $.home.refresh)}
          disabled={progress.isFetching || !memberId}
          onClick={refresh}
        >
          <RefreshCw className={cn("size-4", progress.isFetching && "motion-safe:animate-spin")} />
        </Button>
      </PageHeader>
      {progress.isError && (
        <div role="alert" className="flex items-center justify-center gap-2 p-4 text-body">
          {t(($) => $.home.error)}
          <Button variant="outline" size="sm" onClick={refresh}>
            {t(($) => $.home.refresh)}
          </Button>
        </div>
      )}
      {progress.isPending && (
        <div aria-busy className="space-y-5 p-6">
          <Skeleton className="h-8 w-2/3" />
          {[0, 1, 2].map((i) => (
            <Skeleton className="h-16 w-full" key={i} />
          ))}
        </div>
      )}
      {snapshot && (
        <Progress
          key={scope}
          scope={scope}
          chosen={chosen}
          snapshot={snapshot}
          snapshotError={progress.isError || progress.fetchStatus === "paused"}
          compute={compute.data}
          incomplete={compute.isError || compute.fetchStatus === "paused" || !!compute.data?.hosts.some((host) => !host.online)}
        />
      )}
    </div>
  );
}

const pageSize = 5;

function Progress({
  scope,
  chosen,
  snapshot,
  snapshotError,
  compute,
  incomplete,
}: {
  scope: string;
  chosen?: Range;
  snapshot: WorkspaceProgress;
  snapshotError: boolean;
  compute?: ComputeSnapshot;
  incomplete: boolean;
}) {
  const nav = useNavigation();
  const { filter, project } = readFilters(nav.searchParams);
  const [point] = useState(() => {
    const saved = useProgressView.getState().point;
    return saved?.scope === scope ? saved : undefined;
  });
  // Decided once per reading session, so a refresh never changes the scale.
  const [opening] = useState(() => (point?.range as Range | undefined) ?? openingRange(snapshot));
  const range = chosen ?? opening;
  const paths = useWorkspacePaths();
  const locale = useLocale();
  const { t } = useT("workspace");
  const { t: chatT } = useT("chat");
  const { projects, counts, now, running, mentions, activeJobs } = useMemo(
    () => summarize(snapshot, compute?.jobs ?? [], range, project, !!compute && !incomplete && !snapshotError),
    [snapshot, compute, range, project, incomplete, snapshotError],
  );
  const axis = useMemo(
    () => ({
      range,
      now,
      time: new Intl.DateTimeFormat(
        locale,
        windows[range] <= 1 ? { hour: "2-digit", minute: "2-digit" } : { month: "numeric", day: "numeric" },
      ),
    }),
    [locale, now, range],
  );
  const stamp = useMemo(
    () =>
      new Intl.DateTimeFormat(locale, {
        month: "numeric",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
      }),
    [locale],
  );
  const rangeLabels = {
    "12h": t(($) => $.home.half),
    "24h": t(($) => $.home.day),
    "3d": t(($) => $.home.three),
    "7d": t(($) => $.home.week),
  };
  function change(key: string, value: string) {
    const query = new URLSearchParams(nav.searchParams);
    if (value) query.set(key, value);
    else query.delete(key);
    nav.replace(nav.pathname + (query.size ? "?" + query : ""));
  }

  const reminders = useProgressReminders();
  const memberId = useAuthStore((s) => s.user?.id) ?? "";
  const hidden = useCallback(
    (p: ProjectWork) => isReminderHidden(reminders.hidden[`${memberId}:${p.id}`], p.last_progress?.at ?? "", now),
    [reminders.hidden, memberId, now],
  );
  const duration = useDuration();
  // Render refreshed content in the previous positions before measuring the move.
  const [order, setOrder] = useState(() => point?.order ?? arrange(projects, now, range, hidden));
  const [toggles, setToggles] = useState(() => new Set(point?.toggles));
  const root = useRef<HTMLDivElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const { hold, release } = useSteadyScroll(root, body);
  const capture = useReorder(root, order);
  // Pass the pressed control when closing, so it stays where it is.
  function toggle(id: string, anchor?: HTMLElement) {
    if (anchor) hold(anchor);
    setToggles((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }
  // Only a new snapshot should reorder the timeline. Hiding a reminder must
  // not immediately fill its place or undo the current reading position.
  const ranked = useRef<typeof projects | null>(null);
  useLayoutEffect(() => {
    if (ranked.current === projects) return;
    ranked.current = projects;
    const next = arrange(projects, now, range, hidden);
    const same = (a: string[], b: string[]) => a.length === b.length && a.every((id, i) => id === b[i]);
    if (same(order.projects, next.projects) && same(order.rows, next.rows)) return;
    capture();
    setOrder(next);
  }, [capture, projects, now, range, hidden, order]);

  const restored = useRef(false);
  const restore = useRestoredScrollRef("home");
  useLayoutEffect(() => {
    const el = root.current;
    if (!el || restored.current) return;
    restored.current = true;
    restore(el);
    if (!point) return;
    el.scrollTop = point.top;
    const row = el.querySelector<HTMLElement>('[data-home-focus="' + CSS.escape(point.focus) + '"]');
    row?.focus({ preventScroll: true });
    useProgressView.setState({ point: undefined });
  }, [point, restore]);

  const arranged = inOrder(projects, order.projects);
  const everything = filter === "all" && !project;
  // The overview is a timeline, so a project needs a record in the window to appear on it.
  const shown = arranged.filter((p) => p.rows.some((row) => row.flags[filter] && (!everything || isRecorded(row))));
  const quiet = everything ? arranged.filter((p) => !p.rows.some(isRecorded)) : [];
  // Without Compute we cannot say that nothing is running.
  const stale = compute && !snapshotError && snapshot.waits_complete === true && !snapshot.truncated && !incomplete
    ? quiet.filter((p) => order.stale.includes(p.id) && isStale(p, now))
    : [];
  const reminding = stale.filter((p) => !hidden(p));
  const relative = useMemo(() => new Intl.RelativeTimeFormat(locale, { numeric: "always" }), [locale]);
  const ago = (time: number) => {
    const minutes = Math.max(1, Math.round((now - time) / 60_000));
    if (minutes < 60) return relative.format(-minutes, "minute");
    if (minutes < 1440) return relative.format(-Math.floor(minutes / 60), "hour");
    return relative.format(-Math.floor(minutes / 1440), "day");
  };

  return (
    <div
      className="min-h-0 flex-1 overflow-y-auto [overflow-anchor:none]"
      ref={root}
      data-tab-scroll-root="home"
      onScroll={release}
      onClickCapture={(event) => {
        if (
          !(event.target instanceof Element) ||
          !event.target.closest("a") ||
          event.ctrlKey ||
          event.metaKey
        )
          return;
        const focus =
          event.target.closest<HTMLElement>("[data-home-focus]")?.dataset.homeFocus ??
          event.target.closest<HTMLElement>("[data-work-id]")?.dataset.workId ??
          "";
        useProgressView.setState({
          point: { scope, top: event.currentTarget.scrollTop, focus, toggles: [...toggles], order, range },
        });
      }}
    >
      <div ref={body} className="mx-auto max-w-[1440px] px-3 pb-6 text-body @min-[690px]:px-6">
        <div className="grid grid-cols-2 items-baseline gap-x-4 gap-y-2 pt-5 pb-4 @min-[580px]:flex @min-[580px]:flex-wrap @min-[580px]:gap-x-7">
          {(["mine", "active", "computing", "done"] as const).map((key) => {
            const content = (
              <>
                <span className="text-title font-semibold tabular-nums @min-[580px]:text-title-lg">
                  {key === "computing" && !compute ? "–" : counts[key]}
                </span>
                <span className="text-muted-foreground">{t(($) => $.home[key])}</span>
              </>
            );
            const cls =
              "inline-flex min-h-8 items-baseline gap-2 rounded-sm hover:underline underline-offset-4";
            return key === "computing" ? (
              <AppLink key={key} href={paths.compute()} className={cls}>
                {content}
                <ArrowUpRight className="size-3" />
              </AppLink>
            ) : (
              <button key={key} className={cls} onClick={() => change("state", key)}>
                {content}
              </button>
            );
          })}
        </div>
        {!snapshotError && (
          <>
            <MentionList mentions={mentions} ago={ago} toggles={toggles} toggle={toggle} />
            <LiveActivity runs={running} jobs={activeJobs} toggles={toggles} toggle={toggle} />
            <HomeResourceWaits project={project} toggles={toggles} toggle={toggle} />
          </>
        )}
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div
            role="group"
            aria-label={t(($) => $.home.state)}
            className="flex w-full flex-wrap rounded-lg bg-muted p-0.5 @min-[690px]:w-auto"
          >
            {filters.map((key) => (
              <Choice
                key={key}
                selected={filter === key}
                label={t(($) => $.home[key])}
                onClick={() => change("state", key === "all" ? "" : key)}
              />
            ))}
          </div>
          <div className="flex items-center gap-2 text-caption text-muted-foreground">
            <span className="h-2 w-6 rounded-full bg-muted-foreground/45" />
            {t(($) => $.home.run)}
            <span className={cn(stripes, "ml-2 h-2 w-6 rounded-full bg-muted-foreground/15")} />
            {t(($) => $.home.job)}
            <span className={cn(waitStripes, "ml-2 h-2 w-6 rounded-full text-state-resource")} />
            {chatT(($) => $.resource_wait.title)}
          </div>
        </div>
        {(snapshot.waits_complete !== true || snapshotError) && <p role="status" className="mt-2 text-caption text-muted-foreground">{chatT(($) => $.resource_wait.unavailable)}</p>}
        {snapshot.truncated && (
          <p role="status" className="mt-2 text-caption">
            {t(($) => $.home.limited)}
          </p>
        )}
        {incomplete && (
          <p role="status" className="mt-2 text-caption">
            {t(($) => $.home.offline)}
          </p>
        )}
        <div className={cn(columns, "sticky top-0 z-20 gap-y-2 border-b bg-background py-2 pl-2")}>
          <div className="col-span-2 flex min-w-0 flex-wrap items-center gap-2 pr-2 @min-[690px]:col-span-1">
            <div
              role="group"
              aria-label={t(($) => $.home.range)}
              className="flex rounded-lg bg-muted p-0.5"
            >
              {(Object.keys(rangeLabels) as Range[]).map((key) => (
                <Choice
                  key={key}
                  selected={range === key}
                  label={rangeLabels[key]}
                  onClick={() => change("window", key)}
                />
              ))}
            </div>
            <select
              className="h-9 min-w-24 max-w-full flex-1 truncate rounded-lg border bg-background px-2 text-caption @min-[690px]:max-w-44"
              value={project}
              aria-label={t(($) => $.home.projects)}
              onChange={(e) => change("project", e.target.value)}
            >
              <option value="">{t(($) => $.home.projects)}</option>
              {snapshot.projects.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.title}
                </option>
              ))}
            </select>
          </div>
          <div className="col-span-2 @min-[690px]:col-span-1">
            <Scale axis={axis} />
          </div>
        </div>
        {!counts[filter] && !reminding.length && (
          <div className="flex flex-col items-center gap-3 py-12 text-muted-foreground">
            <p>{t(($) => $.home.quiet)}</p>
            {filter !== "all" || project || chosen ? (
              <Button variant="outline" onClick={() => nav.replace(nav.pathname)}>
                {t(($) => $.home.reset)}
              </Button>
            ) : (
              <AppLink href={paths.projects()} className="underline">
                {t(($) => $.home.projects)}
              </AppLink>
            )}
          </div>
        )}
        {shown.map((p) => {
          const found = inOrder(p.rows, order.rows).filter((row) => row.flags[filter]);
          // Rows that need the viewer are all listed there. Elsewhere, rows without records share one line.
          const matches = filter === "mine" ? found : found.filter(isRecorded);
          const still = filter === "mine" ? [] : found.filter((row) => !isRecorded(row));
          const waiting = still.filter((row) => row.needs_me).length;
          const extra = matches.slice(pageSize);
          const idle = "still:" + p.id;
          const line = (work: (typeof matches)[number]) => (
            <WorkLine
              key={work.id}
              work={work}
              axis={axis}
              stamp={stamp}
              project={p.id}
              open={toggles.has(work.id)}
              toggle={(anchor) => toggle(work.id, toggles.has(work.id) ? anchor : undefined)}
            />
          );
          const folded = toggles.has(p.id);
          const more = "more:" + p.id;
          const all = toggles.has(more);
          return (
            <section key={p.id} data-home-section={p.id} className="pt-4" aria-label={p.title}>
              <div className={cn(columns, "min-w-0 pb-1 pl-2")}>
                <button
                  className="-ml-2 flex min-h-10 min-w-0 items-center gap-2 rounded text-left hover:bg-muted/50"
                  aria-expanded={!folded}
                  onClick={(e) => toggle(p.id, folded ? undefined : e.currentTarget)}
                >
                  <ChevronDown
                    className={cn(
                      "size-4 shrink-0 text-muted-foreground motion-safe:transition-transform",
                      folded && "-rotate-90",
                    )}
                  />
                  <span className="min-w-0">
                    <span className="block truncate font-semibold" title={p.title}>
                      {p.title}
                    </span>
                    <span className="flex items-center gap-2 text-caption font-normal text-muted-foreground">
                      <span className="hidden h-1 w-16 overflow-hidden rounded-full bg-muted @min-[690px]:block">
                        <span
                          className="block h-full rounded-full bg-muted-foreground"
                          style={{ width: (p.total ? (100 * p.completed) / p.total : 0) + "%" }}
                        />
                      </span>
                      {p.completed}/{p.total}{" "}
                      {p.mode === "research" ? t(($) => $.home.nodes) : t(($) => $.home.tasks)}
                      <span className="@min-[690px]:hidden">
                        <Pulse project={p} ago={ago} />
                      </span>
                    </span>
                  </span>
                </button>
                <div className="col-span-2 row-start-2 @min-[690px]:col-span-1 @min-[690px]:row-start-auto">
                  <Band works={found} axis={axis} />
                </div>
                <div className="hidden justify-end text-caption text-muted-foreground @min-[690px]:flex">
                  <Pulse project={p} ago={ago} />
                </div>
                <AppLink
                  href={paths.projectDetail(p.id)}
                  title={p.title}
                  aria-label={p.title}
                  className="grid size-10 place-items-center rounded text-muted-foreground hover:bg-muted"
                >
                  <ArrowUpRight className="size-4" />
                </AppLink>
              </div>
              <Fold open={!folded}>
                <ul>{matches.slice(0, pageSize).map(line)}</ul>
                {extra.length > 0 && (
                  <>
                    <Fold open={all}>
                      <ul>{extra.map(line)}</ul>
                    </Fold>
                    <div className={cn(columns, "pl-2")}>
                      <Button
                        variant="ghost"
                        size="sm"
                        className="ml-4 justify-self-start"
                        aria-expanded={all}
                        onClick={(e) => toggle(more, all ? e.currentTarget : undefined)}
                      >
                        {all
                          ? t(($) => $.home.less)
                          : t(($) => $.home.showMore, { n: extra.length })}
                      </Button>
                      {/* The rest share a track, so short pieces of work still fill the timeline. */}
                      {!all && (
                        <>
                          <div className="col-span-2 row-start-2 @min-[690px]:col-span-1 @min-[690px]:row-start-auto">
                            <Band works={extra} axis={axis} />
                          </div>
                          <span className="hidden text-right text-caption tabular-nums text-muted-foreground @min-[690px]:block">
                            {duration(busy(extra.flatMap((row) => spans(row, now, range))))}
                          </span>
                        </>
                      )}
                    </div>
                  </>
                )}
                {still.length > 0 && (
                  <>
                    <Button
                      variant="ghost"
                      size="sm"
                      className="ml-6 h-auto min-h-8 max-w-full whitespace-normal text-left font-normal text-muted-foreground"
                      aria-expanded={toggles.has(idle)}
                      onClick={(e) => toggle(idle, toggles.has(idle) ? e.currentTarget : undefined)}
                    >
                      {t(($) => $.home.still, { n: still.length })}
                      {waiting > 0 && " · " + t(($) => $.home.stillMine, { n: waiting })}
                      <ChevronDown
                        className={cn("size-4 motion-safe:transition-transform", toggles.has(idle) && "rotate-180")}
                      />
                    </Button>
                    <Fold open={toggles.has(idle)}>
                      <ul>{still.map(line)}</ul>
                    </Fold>
                  </>
                )}
              </Fold>
            </section>
          );
        })}
        <StaleProjects
          projects={stale}
          hidden={hidden}
          ago={ago}
          hide={(p) => {
            reminders.hide(`${memberId}:${p.id}`, p.last_progress?.at ?? "", now);
            // The row is leaving. Hand focus to the next one, or to the list that now holds it.
            const next = reminding.find((other) => other.id !== p.id);
            requestAnimationFrame(() =>
              root.current
                ?.querySelector<HTMLElement>(
                  next ? `[data-home-focus="stale:${CSS.escape(next.id)}"]` : "[data-home-rest]",
                )
                ?.focus({ preventScroll: true }),
            );
          }}
        />
        <QuietProjects
          projects={quiet.filter((p) => !reminding.includes(p))}
          hidden={hidden}
          ago={ago}
          open={toggles.has("rest")}
          toggle={(anchor) => toggle("rest", toggles.has("rest") ? anchor : undefined)}
          show={(p) => {
            reminders.show(`${memberId}:${p.id}`);
            if (!order.stale.includes(p.id)) {
              const keep = reminding.slice(0, staleDays.limit - 1).map((other) => other.id);
              setOrder({ ...order, stale: [...keep, p.id] });
            }
            requestAnimationFrame(() =>
              root.current
                ?.querySelector<HTMLElement>(`[data-home-focus="stale:${CSS.escape(p.id)}"]`)
                ?.focus({ preventScroll: true }),
            );
          }}
        />
      </div>
    </div>
  );
}

// Why the project sits where it does: what runs now, or how long ago it last moved.
function Pulse({ project, ago }: { project: ProjectWork; ago: (time: number) => string }) {
  const { t } = useT("workspace");
  const { t: chatT } = useT("chat");
  const { runs, jobs, queued, waits, last } = project.pulse;
  const text = [
    runs && t(($) => $.home.runsLive, { n: runs }),
    jobs && t(($) => $.home.jobsLive, { n: jobs }),
    waits && `${chatT(($) => $.resource_wait.title)} · ${waits}`,
  ].filter(Boolean);
  if (text.length)
    return (
      <span className={cn("flex items-center gap-1.5 whitespace-nowrap", runs || jobs ? "text-info" : "text-state-resource")}>
        <span className={cn("size-2 rounded-full", runs || jobs ? "bg-info motion-safe:animate-pulse" : "bg-state-resource")} />
        {text.join(" · ")}
      </span>
    );
  if (queued) return <span>{t(($) => $.home.queued)}</span>;
  return Number.isFinite(last) ? <span>{ago(last)}</span> : null;
}

function Choice({
  selected,
  label,
  onClick,
}: {
  selected: boolean;
  label: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={selected}
      onClick={onClick}
      className={cn(
        "min-h-9 flex-1 whitespace-nowrap rounded-md px-2 text-caption text-muted-foreground transition-colors hover:text-foreground",
        selected && "bg-background font-medium text-foreground shadow-sm",
      )}
    >
      {label}
    </button>
  );
}
