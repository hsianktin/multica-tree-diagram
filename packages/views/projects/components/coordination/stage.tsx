"use client";

import { memo, useEffect, useId, useMemo, useRef, type PointerEvent } from "react";
import { cn } from "@multica/ui/lib/utils";
import {
  coordinationGroup,
  type CoordinationConversation,
  type CoordinationExchange,
  type CoordinationSelection,
  type ProjectCoordination,
} from "@multica/core/projects/coordination";
import { rovingKeys } from "../../../common/roving-keys";
import { InlineMathText } from "../../../issues/components/inline-math-text";
import { arc, arrowhead, CARD_H, clampDomain, cut, hub, LIMITS, lines, pathOf, route, ticks, tickStep, type Box, type Domain, type Row } from "./layout";
import { bySeverity, dashOf, EASE, Glyph, isLost, lookOf, sinceOf, useCoordinationText } from "./parts";

export const COMPACT_AT = 640;
export const nameWidth = (compact: boolean) => (compact ? 112 : 236);

interface StageProps {
  view: "timeline" | "topology";
  data: ProjectCoordination;
  rows: Row[];
  exchanges: CoordinationExchange[];
  chain: ReadonlySet<string>;
  selection: CoordinationSelection;
  domain: Domain;
  width: number;
  /** A sheet covers the lower part of the page. */
  covered: boolean;
  onSelect: (s: CoordinationSelection) => void;
  onDomain: (d: Domain) => void;
}

const fade = "motion-safe:animate-in motion-safe:fade-in motion-safe:duration-300 motion-safe:fill-mode-backwards";

export function Stage(props: StageProps) {
  const { view, data, rows, exchanges, chain, selection, width, onSelect } = props;
  const compact = width < COMPACT_AT;
  const graph = view === "topology";
  // A phone has no room for a second dimension: its topology is the same list with arcs beside it.
  const arcs = graph && compact;
  const cards = graph && !compact;
  const rowHeight = compact ? 54 : 52;
  const layout = useMemo(
    () => cards ? hub(rows, width) : lines(rows, {
      width: arcs ? width * 0.62 : nameWidth(compact) - 8, height: rowHeight, indent: arcs ? 16 : compact ? 6 : 14,
    }),
    [cards, arcs, compact, rows, width, rowHeight],
  );
  const conversations = useMemo(() => new Map(rows.map(({ conversation }) => [conversation.id, conversation])), [rows]);
  const trouble = useMemo(() => {
    const out = new Map<string, CoordinationExchange>();
    for (const e of exchanges) {
      const group = coordinationGroup(e);
      if (group !== "stopped" && group !== "waiting") continue;
      const had = out.get(e.to);
      if (!had || bySeverity(e, had) < 0) out.set(e.to, e);
    }
    return out;
  }, [exchanges]);
  const chosen = selection.conversation;
  const { lit, active } = useMemo(() => {
    const lit = (e: CoordinationExchange) => (chain.size ? chain.has(e.id) : !chosen || e.from === chosen || e.to === chosen);
    return { lit, active: chain.size || chosen ? new Set([...exchanges.filter(lit).flatMap((e) => [e.from, e.to]), chosen]) : null };
  }, [exchanges, chain, chosen]);
  const shared = { ...props, conversations, lit };

  return (
    <div data-stage={view} className="relative motion-safe:transition-[height] motion-safe:duration-420"
      style={{ height: layout.height, transitionTimingFunction: EASE }}>
      {graph
        ? <Topology {...shared} boxes={layout.boxes} height={layout.height} arcs={arcs} />
        : <Timeline {...shared} height={layout.height} left={nameWidth(compact)} rowHeight={rowHeight} active={active} />}
      <Conversations rows={rows} boxes={layout.boxes} trouble={trouble} waits={data.waits} now={data.as_of} compact={compact} cards={cards} arcs={arcs}
        covered={props.covered} chosen={selection.conversation} active={active} onSelect={onSelect} />
    </div>
  );
}

/** Kept apart and memoized: moving through time redraws the lines, not the names. */
const Conversations = memo(function Conversations({ rows, boxes, trouble, waits, now, compact, cards, arcs, covered, chosen, active, onSelect }: {
  rows: Row[];
  boxes: ReadonlyMap<string, Box>;
  trouble: ReadonlyMap<string, CoordinationExchange>;
  waits: ProjectCoordination["waits"];
  now: number;
  compact: boolean;
  cards: boolean;
  arcs: boolean;
  covered: boolean;
  chosen: string | undefined;
  active: ReadonlySet<string | undefined> | null;
  onSelect: (s: CoordinationSelection) => void;
}) {
  const text = useCoordinationText();
  const waiting = new Map(waits.map((w) => [w.issue_id, w]));
  return (
    <>
      {rows.map(({ conversation: c }) => {
        const box = boxes.get(c.id)!;
        const open = trouble.get(c.id);
        const wait = waiting.get(c.id);
        const pressed = chosen === c.id;
        const title = text.title(c);
        return (
          <button key={c.id} type="button" data-conversation={c.id} aria-pressed={pressed} title={title}
            onClick={() => onSelect(pressed ? {} : { conversation: c.id })}
            className={cn(
              "absolute left-0 top-0 z-10 flex min-w-0 items-center rounded-lg border text-left outline-none focus-visible:ring-2 focus-visible:ring-ring",
              "motion-safe:transition-[transform,width,opacity,background-color,border-color] motion-safe:duration-420",
              compact ? "gap-1.5 px-1" : "gap-2 px-2",
              cards ? "border-surface-border bg-surface shadow-(--surface-shadow) hover:border-ring" : "border-transparent hover:bg-surface-hover",
              pressed && "border-foreground bg-surface-selected hover:bg-surface-selected",
              active && !active.has(c.id) && "opacity-35",
            )}
            style={{
              transform: `translate(${box.x}px,${box.y}px)`, width: box.w, height: cards ? CARD_H : box.h,
              transitionTimingFunction: EASE, scrollMarginTop: 130, scrollMarginBottom: covered ? "48svh" : 90,
            }}>
            <Glyph conversation={c} className={compact ? "size-3.5" : undefined} />
            <span className="min-w-0 flex-1">
              <span className={cn("font-medium text-foreground", compact || cards ? "line-clamp-2 text-caption leading-tight" : "block truncate text-label")}>
                <InlineMathText>{title}</InlineMathText>
              </span>
              {(open || wait) && (!compact || arcs) && (
                <span className={cn("block truncate text-micro", open ? lookOf(open).text : "text-muted-foreground")}>
                  {open ? `${text.state(open)} ${text.duration(now - sinceOf(open))}` : `${text.wait(wait!.kind)} ${text.duration(now - wait!.since)}`}
                </span>
              )}
            </span>
          </button>
        );
      })}
    </>
  );
});

type Shared = StageProps & {
  conversations: ReadonlyMap<string, CoordinationConversation>;
  height: number;
  lit: (e: CoordinationExchange) => boolean;
};

// Time ----------------------------------------------------------------------

type Mark = { e: CoordinationExchange; ids: string[] };
type Lanes = ReadonlyMap<string, number>;

/** Everything here is placed relative to now, so moving through time does not redraw it. */
const Track = memo(function Track({ data, rows, lane, scale, height, active }: {
  data: ProjectCoordination; rows: Row[]; lane: Lanes; scale: number; height: number; active: ReadonlySet<string | undefined> | null;
}) {
  const text = useCoordinationText();
  const now = data.as_of;
  const at = (time: number) => (Math.max(LIMITS[0], time - now) * scale).toFixed(1);
  const runs = new Map<string, ProjectCoordination["runs"]>();
  for (const r of data.runs) {
    const list = runs.get(r.issue_id);
    if (list) list.push(r);
    else runs.set(r.issue_id, [r]);
  }
  const waits = new Map(data.waits.map((w) => [w.issue_id, w]));
  const step = tickStep(scale);
  return (
    <>
      <path d={ticks(LIMITS, now, step).map((time) => `M${at(time)} 0V${height}`).join("")} className="stroke-border/50" />
      {rows.map(({ conversation: c }) => {
        const y = lane.get(c.id)!;
        const wait = waits.get(c.id);
        return (
          <g key={c.id} fill="none" opacity={active && !active.has(c.id) ? 0.4 : 1}>
            <path d={`M${at(c.opened_at ?? data.since)} ${y}H0`} className="stroke-surface-border" strokeWidth={1.5} />
            {([false, true] as const).map((running) => {
              const d = runs.get(c.id)?.filter((r) => (r.end == null) === running)
                .map((r) => `M${at(r.start)} ${y}H${((r.end ?? now) - now) * scale + 0.1}`).join("");
              return d && <path key={String(running)} data-runs={running ? "running" : "ended"} d={d} strokeWidth={6} strokeLinecap="round"
                className={running ? "stroke-info/60" : "stroke-muted-foreground/20"} />;
            })}
            {wait && (
              <path data-wait={wait.id} d={`M${at(wait.since)} ${y}H0`} strokeWidth={2.5} strokeLinecap="round" strokeDasharray="1 6" className="stroke-muted-foreground">
                <title>{text.wait(wait.kind)}</title>
              </path>
            )}
          </g>
        );
      })}
    </>
  );
});

type LineStyle = { lane: Lanes; lit: (e: CoordinationExchange) => boolean; chain: ReadonlySet<string>; rowHeight: number; onSelect: (s: CoordinationSelection) => void };

const Lines = memo(function Lines({ marks, now, scale, labels, picked, stop, ...style }: LineStyle & {
  marks: Mark[]; now: number; scale: number; labels: ReadonlyMap<string, string>; picked: string | undefined; stop: string | undefined;
}) {
  return marks.map(({ e, ids }) => (
    <Line key={e.id} e={e} together={ids} x={(e.at - now) * scale} stop={e.id === stop} picked={ids.includes(picked ?? "")} label={labels.get(e.id)!} {...style} />
  ));
});

function Line({ e, together, x, hidden, stop, picked, label: name, lane, lit, chain, rowHeight, onSelect }: LineStyle & {
  e: CoordinationExchange; together: string[]; x: number; hidden?: boolean; stop: boolean; picked: boolean; label: string;
}) {
  const look = lookOf(e);
  const [y1, y2] = [lane.get(e.from)!, lane.get(e.to)!];
  const dir = Math.sign(y2 - y1);
  const lost = isLost(e);
  const calm = coordinationGroup(e) === "rest";
  const dark = calm && together.some((id) => chain.has(id));
  const end = lost ? y2 - dir * Math.min(rowHeight * 0.62, Math.abs(y2 - y1) * 0.45) : y2 - dir * 6;
  const label = together.length > 1 ? `${name} ×${together.length}` : name;
  return (
    <g data-exchange={e.id} data-state={e.state} data-basis={e.basis} role="button" tabIndex={stop ? 0 : -1} aria-label={label} aria-pressed={picked}
      transform={`translate(${x.toFixed(1)} 0)`} display={hidden ? "none" : undefined}
      // Pointers select the nearest line on release. This serves assistive technology.
      onClick={(event) => { if (event.detail === 0) onSelect({ exchange: e.id }); }}
      className="group/x cursor-pointer outline-none" opacity={lit(e) || dark ? 1 : 0.1}>
      <title>{label}</title>
      {lost && dir !== 0 && <line y1={end} y2={y2} className="stroke-surface-border" strokeWidth={1.5} />}
      <line y1={dir ? y1 : y1 - 8} y2={dir ? end : y1 + 8} strokeWidth={picked ? 9 : 14}
        className={cn("stroke-transparent group-hover/x:stroke-foreground/6 group-focus-visible/x:stroke-ring/50", picked && "stroke-foreground/12")} />
      {dir !== 0 && (
        <line y1={y1} y2={end} className={cn(look.stroke, dark && "stroke-foreground")}
          strokeWidth={calm ? Math.min(3.5, 1 + together.length * 0.4) : 2} strokeDasharray={dashOf(e)} />
      )}
      <circle cy={y1} r={dir ? 2.5 : 4} className={dark ? "fill-foreground" : look.fill} />
      {dir !== 0 && (lost
        ? <circle cy={end} r={4} className={look.fill} />
        : <path d={arrowhead(0, end, (dir * Math.PI) / 2, calm ? 3.6 : 4.5)} className={dark ? "fill-foreground" : look.fill} />)}
    </g>
  );
}

function Timeline({ data, rows, conversations, height, left, rowHeight, width, domain, exchanges, chain, selection, lit, active, onSelect, onDomain }: Shared & {
  left: number; rowHeight: number; active: ReadonlySet<string | undefined> | null;
}) {
  const text = useCoordinationText();
  const now = data.as_of;
  const right = width - 6;
  // Rounded, so that float noise in a drag does not count as zoom.
  const scale = (right - left) / Math.round(domain[1] - domain[0]);
  const x = (at: number) => left + (at - now - domain[0]) * scale;
  const inside = (at: number) => Math.max(left, Math.min(right, x(at)));
  const lane = useMemo(() => new Map(rows.map(({ conversation }, i) => [conversation.id, i * rowHeight + rowHeight / 2])), [rows, rowHeight]);
  // Settled exchanges of one pair that would overlap become one line with a count.
  // Grouped in steps of zoom, so that zooming mostly moves lines instead of replacing them.
  const grain = 2 ** (Math.round(Math.log2(scale) * 2) / 2);
  const { calm, live: open } = useMemo(() => {
    const last = new Map<string, Mark>();
    const calm: Mark[] = [];
    const live: Mark[] = [];
    for (const e of [...exchanges].sort((a, b) => a.at - b.at)) {
      if (coordinationGroup(e) !== "rest") {
        live.push({ e, ids: [e.id] });
        continue;
      }
      const key = `${e.from}>${e.to}`;
      const had = last.get(key);
      if (had && (e.at - had.e.at) * grain < 9) {
        had.ids.push(e.id);
        continue;
      }
      const mark = { e, ids: [e.id] };
      calm.push(mark);
      last.set(key, mark);
    }
    return { calm, live };
  }, [exchanges, grain]);
  // Formatting dates and names costs more than drawing, and does not depend on the period.
  const labels = useMemo(() => new Map(exchanges.map((e) => [e.id, text.t(($) => $.coordination.edge, {
    time: text.stamp(e.at, now), from: text.title(conversations.get(e.from)), to: text.title(conversations.get(e.to)), kind: text.kind(e), state: text.state(e),
  })])), [exchanges, conversations, text, now]);
  const visible = (e: CoordinationExchange) => e.at - now <= domain[1] && (e.at - now >= domain[0] || coordinationGroup(e) !== "rest");
  const marks = useMemo(() => [...calm, ...open].sort((a, b) => a.e.at - b.e.at), [calm, open]);
  const ids = useMemo(() => marks.map((m) => m.e.id), [marks]);
  const stop = marks.find((m) => m.ids.includes(selection.exchange ?? ""))?.e.id ?? ids.at(-1);

  // Drag moves through time, pinch or Ctrl + wheel zooms. A vertical swipe still scrolls the page.
  const clip = useId();
  const root = useRef<SVGSVGElement>(null);
  const latest = useRef({ domain, onDomain });
  latest.current = { domain, onDomain };
  const pointers = useRef(new Map<number, number>());
  const gesture = useRef<{ xs: number[]; domain: Domain; moved: boolean } | null>(null);
  const local = (clientX: number) => clientX - root.current!.getBoundingClientRect().left;
  const sorted = () => [...pointers.current.values()].sort((a, b) => a - b);
  const restart = () => {
    gesture.current = { xs: sorted(), domain: latest.current.domain, moved: gesture.current?.moved ?? false };
  };
  const down = (event: PointerEvent) => {
    if (event.button) return;
    if (!pointers.current.size) gesture.current = null;
    pointers.current.set(event.pointerId, local(event.clientX));
    restart();
  };
  const move = (event: PointerEvent) => {
    const from = gesture.current;
    if (!pointers.current.has(event.pointerId) || !from) return;
    pointers.current.set(event.pointerId, local(event.clientX));
    const xs = sorted();
    if (!from.moved && Math.abs(xs[0]! - from.xs[0]!) < 5 && Math.abs(xs.at(-1)! - from.xs.at(-1)!) < 5) return;
    if (!from.moved) root.current?.setPointerCapture(event.pointerId);
    from.moved = true;
    const span = from.domain[1] - from.domain[0];
    const zoom = xs.length > 1 ? Math.max(20, xs[1]! - xs[0]!) / Math.max(20, from.xs[1]! - from.xs[0]!) : 1;
    const anchor = from.domain[0] + (span * ((from.xs[0]! + from.xs.at(-1)!) / 2 - left)) / (right - left);
    const next = span / zoom;
    const start = anchor - (next * ((xs[0]! + xs.at(-1)!) / 2 - left)) / (right - left);
    onDomain(clampDomain([start, start + next]));
  };
  const up = (event: PointerEvent) => {
    if (!pointers.current.delete(event.pointerId)) return;
    if (pointers.current.size) return restart();
    if (gesture.current?.moved || event.type !== "pointerup") return;
    // Lines are thin, so take the nearest one within reach of a finger.
    const box = root.current!.getBoundingClientRect();
    const [px, py] = [event.clientX - box.left, event.clientY - box.top];
    const reach = event.pointerType === "mouse" ? 9 : 22;
    let best: { id: string; d: number } | null = null;
    for (const { e } of marks) {
      if (!visible(e)) continue;
      const [a, b] = [lane.get(e.from)!, lane.get(e.to)!];
      if (py < Math.min(a, b) - 14 || py > Math.max(a, b) + 14) continue;
      const d = Math.abs(px - inside(e.at)) - (coordinationGroup(e) === "rest" ? 0 : 3);
      if (d < reach && (!best || d < best.d)) best = { id: e.id, d };
    }
    onSelect(best ? { exchange: best.id } : {});
  };
  useEffect(() => {
    const element = root.current!;
    const wheel = (event: WheelEvent) => {
      const { domain, onDomain } = latest.current;
      const span = domain[1] - domain[0];
      if (event.ctrlKey || event.metaKey) {
        const at = Math.max(0, Math.min(1, (event.clientX - element.getBoundingClientRect().left - left) / (right - left)));
        const next = span * Math.exp(event.deltaY * 0.004);
        const start = domain[0] + (span - next) * at;
        onDomain(clampDomain([start, start + next]));
      } else if (Math.abs(event.deltaX) > Math.abs(event.deltaY)) {
        const by = (span * event.deltaX) / (right - left);
        onDomain(clampDomain([domain[0] + by, domain[1] + by]));
      } else return;
      event.preventDefault();
    };
    element.addEventListener("wheel", wheel, { passive: false });
    return () => element.removeEventListener("wheel", wheel);
  }, [left, right]);

  return (
    <svg ref={root} width={width} height={height} role="group" aria-label={text.t(($) => $.coordination.timeline_help)}
      className={cn("absolute inset-0 cursor-grab touch-pan-y select-none active:cursor-grabbing", fade)}
      onKeyDown={rovingKeys(ids, (exchange) => onSelect({ exchange }))}
      onFocus={(event) => {
        // The arrow keys can walk out of the period, so the period follows.
        const id = (event.target as Element).closest<SVGElement>("[data-exchange]")?.dataset.exchange;
        const e = marks.find((m) => m.e.id === id)?.e;
        const half = (domain[1] - domain[0]) / 2;
        if (e && !visible(e)) onDomain(clampDomain([e.at - now - half, e.at - now + half]));
      }}
      onPointerDown={down} onPointerMove={move} onPointerUp={up} onPointerCancel={up}>
      <rect width={width} height={height} fill="transparent" />
      {data.ledger_since != null && x(data.ledger_since) > left && (
        <rect data-before-ledger x={left} y={0} width={inside(data.ledger_since) - left} height={height} className="fill-muted/50" />
      )}
      <clipPath id={clip}><rect x={left - 3} y={0} width={right - left + 9} height={height} /></clipPath>
      <g clipPath={`url(#${clip})`}>
        {/* Moving through time changes this one transform. Adding or removing any element restyles the whole page. */}
        <g transform={`translate(${(left - domain[0] * scale).toFixed(2)} 0)`}>
          <Track {...{ data, rows, lane, scale, height, active }} />
          <Lines marks={calm} {...{ now, scale, lane, labels, lit, chain, rowHeight, stop, onSelect }} picked={selection.exchange} />
        </g>
        {/* Something older that is still open waits at the left edge. */}
        {open.map(({ e, ids: together }) => (
          <Line key={e.id} {...{ e, together, lane, lit, chain, rowHeight, onSelect }} x={inside(e.at)} hidden={!visible(e)} stop={e.id === stop} picked={e.id === selection.exchange} label={labels.get(e.id)!} />
        ))}
        <line x1={x(now)} x2={x(now)} y1={0} y2={height} className="stroke-foreground/30" />
      </g>
    </svg>
  );
}

// Structure -----------------------------------------------------------------

/** All exchanges of one direction between two conversations, worst first. */
export function groupPairs(exchanges: CoordinationExchange[], key: (e: CoordinationExchange) => [string, string] | null) {
  const pairs = new Map<string, { from: string; to: string; all: CoordinationExchange[] }>();
  for (const e of exchanges) {
    const ends = key(e);
    if (!ends || ends[0] === ends[1]) continue;
    const id = ends.join(">");
    const pair = pairs.get(id);
    if (pair) pair.all.push(e);
    else pairs.set(id, { from: ends[0], to: ends[1], all: [e] });
  }
  return [...pairs.values()].map((pair) => {
    const worst = [...pair.all].sort(bySeverity)[0]!;
    const last = pair.all.reduce((a, b) => (b.at > a.at ? b : a));
    // An open line leads to what is open, a settled one to the latest exchange.
    return { ...pair, worst, target: coordinationGroup(worst) === "rest" ? last : worst };
  });
}

function Topology({ rows, exchanges, conversations, boxes, height, width, arcs, chain, selection, lit, onSelect }: Shared & {
  boxes: ReadonlyMap<string, Box>; arcs: boolean;
}) {
  const text = useCoordinationText();
  const pairs = useMemo(() => groupPairs(exchanges, (e) => (boxes.has(e.from) && boxes.has(e.to) ? [e.from, e.to] : null)).map((pair) => {
    const [a, b] = [boxes.get(pair.from)!, boxes.get(pair.to)!];
    const manager = (id: string) => conversations.get(id)?.kind === "manager";
    return { ...pair, curve: arcs ? arc(a, b, width, height) : route(a, b, manager(pair.from) ? "a" : manager(pair.to) ? "b" : undefined) };
  }), [exchanges, boxes, conversations, arcs, width, height]);
  const ids = pairs.map((p) => p.target.id);
  const picked = pairs.find((p) => p.all.some((e) => e.id === selection.exchange))?.target.id;
  return (
    <svg width={width} height={height} role="group" aria-label={text.t(($) => $.coordination.topology_help)}
      className={cn("absolute inset-0", fade)} onKeyDown={rovingKeys(ids, (exchange) => onSelect({ exchange }))}
      onClick={(event) => event.target === event.currentTarget && onSelect({})}>
      {/* Structure first: no arrowheads, no color. It says where work belongs, not that anyone talked. */}
      {!arcs && rows.map(({ conversation: c }) => {
        const box = boxes.get(c.id)!;
        const parent = c.parent_id && boxes.get(c.parent_id);
        return (
          <g key={c.id} className="pointer-events-none" fill="none">
            {parent && <path data-structure="parent" d={pathOf(route(parent, box))} strokeWidth={1.5} className="stroke-surface-border" />}
            {/* Dependencies only for the chosen conversation. All of them at once hide the exchanges. */}
            {c.depends_on.map((id) => boxes.has(id) && (selection.conversation === c.id || selection.conversation === id) && (
              <path key={id} data-structure="depends" d={pathOf(route(boxes.get(id)!, box))} strokeWidth={1.5} strokeDasharray="1 5" strokeLinecap="round" className="stroke-muted-foreground" />
            ))}
          </g>
        );
      })}
      {[...pairs].sort((a, b) => bySeverity(b.worst, a.worst)).map(({ from, to, all, curve, worst, target }) => {
        const look = lookOf(worst);
        const lost = isLost(worst);
        const open = coordinationGroup(worst) !== "rest";
        const shown = lost ? cut(curve, 0.58) : curve;
        const tip = shown[3];
        const dark = !open && all.some((e) => chain.has(e.id));
        const pressed = target.id === picked;
        const label = text.t(($) => $.coordination.edge_count, {
          from: text.title(conversations.get(from)), to: text.title(conversations.get(to)), count: all.length, state: text.state(worst),
        });
        return (
          <g key={`${from}>${to}`} data-exchange={target.id} data-state={worst.state} data-basis={worst.basis} data-count={all.length} role="button"
            tabIndex={target.id === (picked ?? ids[0]) ? 0 : -1} aria-pressed={pressed} aria-label={label} onClick={() => onSelect({ exchange: target.id })}
            className="group/x cursor-pointer outline-none motion-safe:transition-opacity motion-safe:duration-200" opacity={all.some(lit) ? 1 : 0.1}>
            <title>{label}</title>
            <path d={pathOf(shown)} fill="none" strokeWidth={14}
              className={cn("stroke-transparent group-hover/x:stroke-foreground/6 group-focus-visible/x:stroke-ring/50", pressed && "stroke-foreground/10")} />
            {/* Faint: where the lost message was going. */}
            {lost && <path d={pathOf(curve)} fill="none" strokeWidth={1.5} className="stroke-surface-border" />}
            <path d={pathOf(shown)} fill="none" strokeWidth={open ? 2 : 1.25} strokeDasharray={dashOf(worst)} className={cn(look.stroke, dark && "stroke-foreground")} />
            {lost
              ? <circle cx={tip.x} cy={tip.y} r={4} className={look.fill} />
              : <path d={arrowhead(tip.x, tip.y, Math.atan2(tip.y - shown[2].y, tip.x - shown[2].x))} className={dark ? "fill-foreground" : look.fill} />}
          </g>
        );
      })}
    </svg>
  );
}
