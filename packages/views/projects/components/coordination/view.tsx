"use client";

import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import { useAuthStore } from "@multica/core/auth";
import {
  COORDINATION_WINDOWS,
  coordinationOverview,
  drawnCoordination,
  isOpenExchange,
  type CoordinationSelection,
  type CoordinationWindow,
} from "@multica/core/projects/coordination";
import { projectCoordinationOptions } from "@multica/core/projects/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { Details, Overview } from "./details";
import { clampDomain, HOUR, LIMITS, presetDomain, ticks, tickStep, type Domain } from "./layout";
import { reducedMotion, sinceOf, useCoordinationText } from "./parts";
import { COMPACT_AT, nameWidth, Stage } from "./stage";
import { TreeTopology } from "./tree-topology";

export interface CoordinationState {
  view: "timeline" | "topology";
  selection: CoordinationSelection;
}

const RANGES = Object.keys(COORDINATION_WINDOWS) as CoordinationWindow[];
/** Survives a visit to a conversation, so Back returns to the same picture. */
const kept = new Map<string, { domain: Domain; every: boolean; scroll: number }>();

const group = "flex rounded-lg bg-muted p-0.5";
const option =
  "min-h-8 whitespace-nowrap rounded-md px-2.5 text-label text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-background aria-pressed:font-medium aria-pressed:text-foreground aria-pressed:shadow-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring pointer-coarse:min-h-10";

/** The smallest window the server offers that covers the visible period. */
const windowFor = ([from]: Domain) => RANGES.find((r) => -from <= COORDINATION_WINDOWS[r] * HOUR + 1000) ?? "7d";

export function CoordinationView({ wsId, projectId, state, onState, onBack }: {
  wsId: string;
  projectId: string;
  state: CoordinationState;
  onState: (next: CoordinationState) => void;
  onBack: () => void;
}) {
  const text = useCoordinationText();
  const { t } = text;
  const { view, selection } = state;
  const key = `${wsId}:${projectId}`;
  const [saved] = useState(() => kept.get(key));
  const [domain, setDomainNow] = useState<Domain>(saved?.domain ?? presetDomain(24));
  // Off: only what is still open. On: everything recorded in the period.
  const [every, setEvery] = useState(saved?.every ?? (view === "topology" && !selection.exchange && !selection.conversation));
  // A shared link can point at something older than the visible period.
  const [older, setOlder] = useState<string | null>(null);
  const memberId = useAuthStore((s) => s.user?.id) ?? "";
  const window = older && older === selection.exchange ? "7d" : windowFor(domain);
  const { data, isError, isPlaceholderData, refetch } = useQuery({
    ...projectCoordinationOptions(wsId, projectId, memberId, window),
    placeholderData: keepPreviousData,
  });
  const lacking = selection.exchange && data && !isPlaceholderData && window !== "7d" && !data.exchanges.some((e) => e.id === selection.exchange);
  useEffect(() => {
    if (lacking) setOlder(selection.exchange!);
  }, [lacking, selection.exchange]);

  const scroller = useRef<HTMLDivElement>(null);
  const room = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState({ page: 0, stage: 0 });
  const ready = data !== undefined;
  useLayoutEffect(() => {
    if (!ready) return;
    const measure = () => setSize({ page: scroller.current?.clientWidth ?? 0, stage: room.current?.clientWidth ?? 0 });
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(scroller.current!);
    observer.observe(room.current!);
    return () => observer.disconnect();
  }, [ready]);
  const wide = size.page >= 980;
  const compact = size.stage < COMPACT_AT;
  const measured = size.stage > 0;
  useLayoutEffect(() => {
    if (measured && saved && scroller.current) scroller.current.scrollTop = saved.scroll;
  }, [measured, saved]);
  const latest = useRef({ domain, every });
  latest.current = { domain, every };
  const keepScroll = useRef(saved?.scroll ?? 0);
  useEffect(() => () => void kept.set(key, { ...latest.current, scroll: keepScroll.current }), [key]);

  // Presets glide from wherever the period is now. Direct manipulation is immediate.
  const frame = useRef(0);
  const setDomain = useCallback((next: Domain) => {
    // At most one redraw per frame, however fast the pointer reports.
    latest.current.domain = next;
    cancelAnimationFrame(frame.current);
    frame.current = requestAnimationFrame(() => setDomainNow(next));
  }, []);
  const glide = (to: Domain) => {
    cancelAnimationFrame(frame.current);
    if (reducedMotion()) return setDomainNow(to);
    const from = latest.current.domain;
    const start = performance.now();
    const step = (time: number) => {
      const p = Math.min(1, Math.max(0, (time - start) / 320));
      const k = 1 - (1 - p) ** 4;
      setDomainNow([from[0] + (to[0] - from[0]) * k, from[1] + (to[1] - from[1]) * k]);
      if (p < 1) frame.current = requestAnimationFrame(step);
    };
    frame.current = requestAnimationFrame(step);
  };
  useEffect(() => () => cancelAnimationFrame(frame.current), []);

  const overview = useMemo(() => data && coordinationOverview(data), [data]);
  const conversations = useMemo(() => new Map(data?.conversations.map((c) => [c.id, c])), [data]);
  // All of the loaded window, so the rows hold still while the period moves.
  const from = data?.since ?? 0;
  const { exchange, conversation } = selection;
  const drawn = useMemo(() => data && drawnCoordination(data, { every, from, selection: { exchange, conversation } }), [data, every, from, exchange, conversation]);
  const chain = useMemo(() => new Set(drawn?.chain.map((e) => e.id)), [drawn]);
  const select = useCallback((next: CoordinationSelection) => onState({ view, selection: next }), [onState, view]);

  // Keep the chosen conversation above the sheet.
  const target = data?.exchanges.find((e) => e.id === exchange)?.to;
  useEffect(() => {
    if (!target || !measured) return;
    const timer = setTimeout(() => scroller.current?.querySelector(`[data-conversation="${CSS.escape(target)}"]`)
      ?.scrollIntoView?.({ block: "nearest", behavior: reducedMotion() ? "auto" : "smooth" }), 60);
    return () => clearTimeout(timer);
  }, [target, measured, exchange, view]);

  // Something settled is only drawn inside the period, so the period goes to it when it is chosen.
  const chosenAt = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!data || chosenAt.current === exchange) return;
    const e = data.exchanges.find((x) => x.id === exchange);
    if (exchange && !e) return;
    chosenAt.current = exchange;
    if (!e || isOpenExchange(e)) return;
    const [a, b] = latest.current.domain;
    const at = e.at - data.as_of;
    if (at < a || at > b) setDomain(clampDomain([at - (b - a) / 2, at + (b - a) / 2]));
  }, [data, exchange, setDomain]);

  const back = (
    <Button variant="ghost" size="sm" className="-ml-2 text-muted-foreground pointer-coarse:h-10" onClick={onBack}>
      <ArrowLeft />{t(($) => $.coordination.back)}
    </Button>
  );
  if (!data || !overview || !drawn) {
    return (
      <div className="flex-1 overflow-y-auto bg-page-canvas px-4 pt-3 sm:px-6">
        {back}
        {isError ? (
          <div role="alert" className="flex flex-col items-center gap-3 py-16 text-body text-muted-foreground">
            {t(($) => $.coordination.unreadable)}
            <Button variant="outline" onClick={() => void refetch()}>{t(($) => $.tree.retry)}</Button>
          </div>
        ) : <div className="space-y-2 pt-6">{[0, 1, 2, 3].map((i) => <Skeleton key={i} className="h-12 w-full" />)}</div>}
      </div>
    );
  }

  const now = data.as_of;
  const { stopped, complete } = overview;
  const picked = Boolean(exchange || conversation);
  const left = nameWidth(compact);
  const period = Math.round(domain[1] - domain[0]);
  const scale = (size.stage - left - 6) / period;
  const onTree = view === "topology" && data.mode === "research" && !compact;
  const overviewPane = <Overview data={data} overview={overview} conversations={conversations} onSelect={select} />;
  const details = picked && <Details projectId={projectId} data={data} conversations={conversations} chain={drawn.chain} selection={selection} onSelect={select} />;
  const hidden = Math.max(0, data.total_conversations - drawn.rows.length);

  return (
    <div ref={scroller} data-coordination onScroll={(e) => { keepScroll.current = e.currentTarget.scrollTop; }}
      className="relative flex-1 overflow-x-hidden overflow-y-auto bg-page-canvas"
      onKeyDown={(event) => {
        if (event.key !== "Escape" || !picked || event.defaultPrevented) return;
        event.preventDefault();
        select({});
      }}>
      <div className={cn("mx-auto grid max-w-[1480px] gap-x-10 px-4 pb-24 sm:px-6", wide && "grid-cols-[minmax(0,1fr)_18rem]")}>
        <div className="min-w-0">
          <header className="flex flex-wrap items-center gap-x-3 py-3">
            {back}
            <h1 className="text-title font-semibold">
              {stopped.length ? t(($) => $.coordination.stopped, { count: stopped.length })
                : complete ? t(($) => $.coordination.stopped_none) : t(($) => $.coordination.menu)}
            </h1>
            {stopped[0] && <span className="text-body text-muted-foreground">{t(($) => $.coordination.longest, { duration: text.duration(now - sinceOf(stopped[0])) })}</span>}
          </header>
          {isError && <p role="status" className="mb-2 text-caption text-muted-foreground">{t(($) => $.coordination.stale)}</p>}
          {!wide && <div className="mb-3">{overviewPane}</div>}

          <div className="sticky top-0 z-30 -mx-1 bg-page-canvas px-1 py-2">
            <div className="flex flex-wrap items-center gap-2">
              <div role="group" aria-label={t(($) => $.coordination.view)} className={group}>
                {(["timeline", "topology"] as const).map((v) => (
                  <button key={v} type="button" className={option} aria-pressed={view === v} onClick={() => onState({ view: v, selection })}>{t(($) => $.coordination[v])}</button>
                ))}
              </div>
              {/* What is still open does not depend on the period, so the plain topology needs none. */}
              {(view === "timeline" || every) && (
                <div role="group" aria-label={t(($) => $.coordination.range)} className={group}>
                  {RANGES.map((r) => {
                    const preset = presetDomain(COORDINATION_WINDOWS[r]);
                    const current = preset.every((v, i) => Math.abs(v - domain[i]!) < 60_000);
                    return <button key={r} type="button" className={cn(option, "max-sm:px-2")} aria-pressed={current} onClick={() => glide(preset)}>{t(($) => $.coordination.ranges[r])}</button>;
                  })}
                </div>
              )}
              <button type="button" aria-pressed={every} onClick={() => setEvery(!every)}
                className="ml-auto min-h-8 rounded-md px-2 text-label text-muted-foreground transition-colors hover:text-foreground aria-pressed:bg-muted aria-pressed:font-medium aria-pressed:text-foreground pointer-coarse:min-h-10">
                {t(($) => $.coordination.all)}
              </button>
            </div>
            {view === "timeline" && measured && (
              <div aria-hidden className="relative mt-1 h-5 text-micro tabular-nums text-muted-foreground">
                <div className="absolute inset-y-0 right-0 overflow-hidden" style={{ left: left - 18 }}>
                  <div className="absolute inset-y-0" style={{ left: 18, transform: `translateX(${(-domain[0] * scale).toFixed(2)}px)` }}>
                    <TickLabels now={now} scale={scale} period={period} page={Math.floor(domain[0] / period)} />
                  </div>
                </div>
                {domain[1] >= 0 && <span className="absolute right-0 bg-page-canvas ps-2 font-medium text-foreground">{t(($) => $.coordination.now)}</span>}
              </div>
            )}
          </div>

          <div ref={room} className="min-w-0">
            {measured && drawn.rows.length > 0 && (onTree ? (
              <TreeTopology {...{ wsId, projectId, data, conversations, every, chain, selection }} exchanges={drawn.exchanges} onSelect={select} />
            ) : (
              <Stage {...{ view, data, domain, chain, selection }} rows={drawn.rows} exchanges={drawn.exchanges} width={size.stage}
                covered={!wide && picked} onSelect={select} onDomain={setDomain} />
            ))}
            {!drawn.rows.length && (
              <p className="py-10 text-center text-body text-muted-foreground">{complete ? t(($) => $.coordination.none) : t(($) => $.coordination.incomplete)}</p>
            )}
          </div>
          <p className="mt-4 text-caption text-muted-foreground">
            {t(($) => $.coordination.legend)}{hidden > 0 && !every && ` ${t(($) => $.coordination.hidden, { count: hidden })}`}
          </p>
          {view === "timeline" && data.ledger_since != null && data.ledger_since > now + domain[0] && (
            <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.coordination.ledger, { time: text.stamp(data.ledger_since, now) })}</p>
          )}
        </div>
        {wide && (
          <aside aria-label={t(($) => $.coordination.details)} className="sticky top-0 max-h-svh self-start overflow-y-auto pt-5 pb-24">
            {details || overviewPane}
          </aside>
        )}
      </div>
      {!wide && picked && (
        <aside aria-label={t(($) => $.coordination.details)} data-sheet
          className="sticky bottom-0 z-40 max-h-[42svh] overflow-y-auto rounded-t-2xl border-t border-surface-border bg-page-canvas px-5 pt-4 pb-[calc(var(--chat-launcher-clearance)+0.5rem)] shadow-2xl motion-safe:animate-in motion-safe:slide-in-from-bottom-4 motion-safe:duration-300">
          {details}
        </aside>
      )}
    </div>
  );
}

/** Labels for the period and the ones beside it. They change only when a drag leaves that range. */
const TickLabels = memo(function TickLabels({ now, scale, period, page }: { now: number; scale: number; period: number; page: number }) {
  const text = useCoordinationText();
  const step = tickStep(scale);
  const range: Domain = [Math.max(LIMITS[0], (page - 1) * period), Math.min(LIMITS[1], (page + 3) * period)];
  return ticks(range, now, step).map((at) => {
    const date = new Date(at);
    const midnight = date.getHours() === 0 && date.getMinutes() === 0;
    return (
      <span key={at} className="absolute -translate-x-1/2 whitespace-nowrap" style={{ left: (at - now) * scale }}>
        {step >= 24 * HOUR || midnight ? text.day(at) : text.clock(at)}
      </span>
    );
  });
});
