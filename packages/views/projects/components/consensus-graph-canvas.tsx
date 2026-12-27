"use client";

import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Locate, Maximize2, Minus, Plus } from "lucide-react";
import { useT } from "../../i18n";
import {
  DEFAULT_FORCES,
  bounds,
  createSimulation,
  isActive,
  reheat,
  settle,
  tick,
  type Simulation,
} from "../../issues/components/issue-graph-physics";
import { GRAPH_DRAG_THRESHOLD, zoomGraphAround, type GraphView } from "../../issues/components/issue-graph-viewport";
import {
  CONSENSUS_EDGE_KINDS,
  buildCanvasEdges,
  consensusAdjacency,
  consensusSeeds,
  localNeighborhood,
  searchConsensus,
  truncateLabel,
  type ConsensusCanvasEdge,
  type ConsensusEdgeKind,
} from "./consensus-canvas-model";
import { CONSENSUS_TYPES } from "./consensus-graph-model";

type Entity = ProjectConsensus["entities"][number];

export interface ConsensusGraphCanvasProps {
  /** Entities that pass the current filters, already scoped to one project. */
  entities: readonly Entity[];
  /** Stored typed edges; edges to hidden entities are ignored. */
  edges: readonly ProjectConsensus["edges"][number][];
  /** Resolved wikilinks from buildConsensusWikilinks. */
  links: readonly { from: string; to: string }[];
  tagsById?: ReadonlyMap<string, readonly string[]>;
  selectedId: string | null;
  onSelect: (id: string) => void;
}

type Mode = "overview" | "local";

const MIN_ZOOM = 0.15;
const MAX_ZOOM = 4;
const DEFAULT_SIZE = { width: 800, height: 480 };
/** Below this many visible entities every label is drawn; above it, only
 * once zoomed in, so a dense overview stays legible. */
const ALL_LABELS_LIMIT = 40;
const ALL_LABELS_ZOOM = 2;
const EMPTY_TAGS = new Map<string, readonly string[]>();

const NODE_FILL: Record<string, string> = {
  ASSUMPTION: "fill-warning",
  LEMMA: "fill-info",
  DEAD_END: "fill-muted-foreground",
  ARTIFACT: "fill-success",
};

const EDGE_STYLE: Record<ConsensusEdgeKind, { className: string; dash?: string; width: number }> = {
  DEPENDS_ON: { className: "text-foreground", width: 1.4 },
  DERIVES: { className: "text-brand", width: 1.6 },
  CONTRADICTS: { className: "text-destructive", dash: "6 4", width: 1.6 },
  WIKILINK: { className: "text-muted-foreground", dash: "2 4", width: 1.2 },
  OTHER: { className: "text-faint-foreground", width: 1.2 },
};

function clamp(value: number, minimum: number, maximum: number) {
  return Math.min(maximum, Math.max(minimum, value));
}

/** Animation is skipped without matchMedia (tests, old engines) and when the user asks. */
function prefersReducedMotion() {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return true;
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function edgeGeometry(edge: ConsensusCanvasEdge, sim: Simulation) {
  const source = sim.byId.get(edge.source);
  const target = sim.byId.get(edge.target);
  if (!source || !target) return null;
  const dx = target.x - source.x;
  const dy = target.y - source.y;
  const d = Math.max(1, Math.hypot(dx, dy));
  const ux = dx / d;
  const uy = dy / d;
  const x1 = source.x + ux * source.radius;
  const y1 = source.y + uy * source.radius;
  const x2 = target.x - ux * (target.radius + 2);
  const y2 = target.y - uy * (target.radius + 2);
  if (edge.kind !== "WIKILINK") return `M${x1},${y1} L${x2},${y2}`;
  // Bend wikilinks so they stay distinct from a typed edge on the same pair.
  const bend = Math.min(28, d * 0.18);
  const cx = (x1 + x2) / 2 - uy * bend;
  const cy = (y1 + y2) / 2 + ux * bend;
  return `M${x1},${y1} Q${cx},${cy} ${x2},${y2}`;
}

export function ConsensusGraphCanvas({ entities, edges, links, tagsById = EMPTY_TAGS, selectedId, onSelect }: ConsensusGraphCanvasProps) {
  const { t } = useT("projects");
  const g = (key: "canvas_label" | "overview" | "local" | "depth" | "local_needs_selection" | "search" | "search_placeholder" | "no_match" | "zoom_in" | "zoom_out" | "fit" | "center" | "legend" | "entities_legend" | "relations_legend" | "not_valid" | "text_view" | "text_empty" | "keyboard_hint" | "mode") => t(($) => $.consensus.graph[key]);
  const kindLabel = (kind: ConsensusEdgeKind) => t(($) => $.consensus.graph.kind[kind]);
  const markerPrefix = useId().replace(/:/g, "");
  const svgRef = useRef<SVGSVGElement | null>(null);
  const sectionRef = useRef<HTMLDivElement | null>(null);
  const simRef = useRef<Simulation | null>(null);
  const rafRef = useRef<number | null>(null);
  const [, setFrame] = useState(0);
  const [size, setSize] = useState(DEFAULT_SIZE);
  const [view, setView] = useState<GraphView>({ x: DEFAULT_SIZE.width / 2, y: DEFAULT_SIZE.height / 2, zoom: 1 });
  const viewRef = useRef(view);
  viewRef.current = view;
  const [mode, setMode] = useState<Mode>("overview");
  const [depth, setDepth] = useState(1);
  const [query, setQuery] = useState("");
  const [hoverId, setHoverId] = useState<string | null>(null);
  const pointer = useRef<
    | { kind: "node"; id: string; x: number; y: number; moved: boolean; pointerId: number }
    | { kind: "pan"; x: number; y: number; moved: boolean; viewX: number; viewY: number; pointerId: number }
    | null
  >(null);
  const suppressClick = useRef(false);

  const entityById = useMemo(() => new Map(entities.map((entity) => [entity.id, entity])), [entities]);
  const allIds = useMemo(() => new Set(entities.map((entity) => entity.id)), [entities]);
  const allEdges = useMemo(() => buildCanvasEdges(allIds, edges, links), [allIds, edges, links]);
  const selectedVisible = selectedId !== null && allIds.has(selectedId);
  const localActive = mode === "local" && selectedVisible;
  const distance = useMemo(
    () => (localActive ? localNeighborhood(allEdges, selectedId!, depth) : null),
    [localActive, allEdges, selectedId, depth],
  );
  const shown = useMemo(
    () => (distance ? entities.filter((entity) => distance.has(entity.id)) : [...entities]),
    [distance, entities],
  );
  const shownIds = useMemo(() => new Set(shown.map((entity) => entity.id)), [shown]);
  const shownEdges = useMemo(
    () => (distance ? allEdges.filter((edge) => shownIds.has(edge.source) && shownIds.has(edge.target)) : allEdges),
    [distance, allEdges, shownIds],
  );
  const adjacency = useMemo(() => consensusAdjacency(shownEdges), [shownEdges]);
  const ordered = useMemo(
    () => [...shown].sort((a, b) => a.title.localeCompare(b.title) || a.id.localeCompare(b.id)),
    [shown],
  );
  const matches = useMemo(() => searchConsensus(shown, tagsById, query), [shown, tagsById, query]);
  const matchSet = useMemo(() => new Set(matches), [matches]);

  const graphKey = useMemo(
    () => `${shown.map((entity) => entity.id).sort().join(",")}|${shownEdges.map((edge) => edge.id).join(",")}`,
    [shown, shownEdges],
  );

  const stop = useCallback(() => {
    if (rafRef.current !== null) cancelAnimationFrame(rafRef.current);
    rafRef.current = null;
  }, []);

  const run = useCallback(() => {
    const sim = simRef.current;
    if (!sim) return;
    if (prefersReducedMotion() || typeof requestAnimationFrame !== "function") {
      settle(sim, shownEdges, DEFAULT_FORCES);
      setFrame((frame) => frame + 1);
      return;
    }
    if (rafRef.current !== null) return;
    const step = () => {
      for (let i = 0; i < 2; i += 1) tick(sim, shownEdges, DEFAULT_FORCES);
      setFrame((frame) => frame + 1);
      rafRef.current = isActive(sim) ? requestAnimationFrame(step) : null;
    };
    rafRef.current = requestAnimationFrame(step);
  }, [shownEdges]);

  const fitTo = useCallback((sim: Simulation | null, target = size) => {
    if (!sim || sim.nodes.length === 0) {
      setView({ x: target.width / 2, y: target.height / 2, zoom: 1 });
      return;
    }
    const box = bounds(sim);
    const padX = sim.nodes.length <= ALL_LABELS_LIMIT ? Math.min(80, target.width / 4) : 48;
    const padY = 48;
    const width = Math.max(1, box.maxX - box.minX);
    const height = Math.max(1, box.maxY - box.minY);
    const zoom = clamp(Math.min((target.width - padX * 2) / width, (target.height - padY * 2) / height), MIN_ZOOM, 1.6);
    setView({
      zoom,
      x: target.width / 2 - ((box.minX + box.maxX) / 2) * zoom,
      y: target.height / 2 - ((box.minY + box.maxY) / 2) * zoom,
    });
  }, [size]);

  const centerOn = useCallback((id: string, zoom?: number) => {
    const node = simRef.current?.byId.get(id);
    if (!node) return;
    const nextZoom = zoom ?? viewRef.current.zoom;
    setView({ zoom: nextZoom, x: size.width / 2 - node.x * nextZoom, y: size.height / 2 - node.y * nextZoom });
  }, [size]);

  // Rebuild the simulation whenever the drawn graph changes. Known entities keep
  // their positions; a new entity starts beside a placed neighbour.
  const previousKey = useRef<string | null>(null);
  const previousMode = useRef<string>("");
  useLayoutEffect(() => {
    if (previousKey.current === graphKey && simRef.current) return;
    const previous = simRef.current ?? undefined;
    const degree = new Map<string, number>();
    for (const [id, neighbours] of adjacency) degree.set(id, neighbours.size);
    const seeds = consensusSeeds(shown, degree).map((seed) => {
      if (previous?.byId.has(seed.id)) return seed;
      for (const neighbour of adjacency.get(seed.id) ?? []) {
        const placed = previous?.byId.get(neighbour);
        if (placed) return { ...seed, x: placed.x + (seed.x % 37) + 12, y: placed.y + (seed.y % 29) + 12 };
      }
      return seed;
    });
    const sim = createSimulation(seeds, previous);
    const modeKey = `${mode}:${localActive ? `${selectedId}:${depth}` : ""}`;
    // The query resolves after the first render, so an empty field counts as fresh.
    const fresh = !previous || previous.nodes.length === 0 || previousMode.current !== modeKey;
    previousKey.current = graphKey;
    previousMode.current = modeKey;
    simRef.current = sim;
    stop();
    if (fresh) {
      // A first layout or a new neighbourhood is settled before it is shown,
      // so the view can be fitted to where the entities come to rest.
      settle(sim, shownEdges, DEFAULT_FORCES);
      fitTo(sim);
      setFrame((frame) => frame + 1);
    } else {
      // Draw the newcomers at their seeds at once; the field then animates.
      sim.alpha = 0.5;
      setFrame((frame) => frame + 1);
      run();
    }
  }, [graphKey, adjacency, shown, shownEdges, mode, localActive, selectedId, depth, fitTo, run, stop]);

  useEffect(() => stop, [stop]);

  // A responsive layout change needs a fresh fit before checking selection
  // against the old viewport. Merely centering one node can hide its neighbors.
  const previousSize = useRef(size);
  useLayoutEffect(() => {
    if (size !== previousSize.current) {
      previousSize.current = size;
      fitTo(simRef.current);
      return;
    }
    // Deep links and list selections can target an offscreen entity.
    if (!selectedId || !simRef.current?.byId.has(selectedId)) return;
    const node = simRef.current.byId.get(selectedId)!;
    const current = viewRef.current;
    const sx = node.x * current.zoom + current.x;
    const sy = node.y * current.zoom + current.y;
    // Keep the whole label on screen, not just the disc: about 0.6em per character.
    const title = entityById.get(selectedId)?.title ?? "";
    const marginX = Math.max(32, Array.from(truncateLabel(title)).length * 3.6 + 12);
    const marginY = node.radius * current.zoom + 32;
    if (sx < marginX || sy < marginY || sx > size.width - marginX || sy > size.height - marginY) centerOn(selectedId);
  }, [selectedId, graphKey, size, centerOn, entityById, fitTo]);

  useEffect(() => {
    const element = sectionRef.current;
    if (!element || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(([entry]) => {
      if (!entry) return;
      const { width, height } = entry.contentRect;
      if (width > 0 && height > 0) setSize((current) => (current.width === width && current.height === height ? current : { width, height }));
    });
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const zoomAround = useCallback((point: { x: number; y: number }, zoom: number) => {
    setView(zoomGraphAround(viewRef.current, point, clamp(zoom, MIN_ZOOM, MAX_ZOOM)));
  }, []);
  const zoomBy = (factor: number) => zoomAround({ x: size.width / 2, y: size.height / 2 }, viewRef.current.zoom * factor);

  // React registers wheel listeners as passive; zooming must cancel page scroll.
  useEffect(() => {
    const svg = svgRef.current;
    if (!svg) return;
    const onWheel = (event: WheelEvent) => {
      event.preventDefault();
      const rect = svg.getBoundingClientRect();
      zoomAround({ x: event.clientX - rect.left, y: event.clientY - rect.top }, viewRef.current.zoom * Math.exp(-event.deltaY * 0.0015));
    };
    svg.addEventListener("wheel", onWheel, { passive: false });
    return () => svg.removeEventListener("wheel", onWheel);
  }, [zoomAround]);

  const toWorld = (clientX: number, clientY: number) => {
    const rect = svgRef.current?.getBoundingClientRect();
    const current = viewRef.current;
    return {
      x: (clientX - (rect?.left ?? 0) - current.x) / current.zoom,
      y: (clientY - (rect?.top ?? 0) - current.y) / current.zoom,
    };
  };

  const focusNode = (id: string) => {
    const nodes = svgRef.current?.querySelectorAll<SVGGElement>("[data-graph-consensus-id]") ?? [];
    for (const node of nodes) if (node.getAttribute("data-graph-consensus-id") === id) node.focus();
  };

  const onNodeKeyDown = (event: React.KeyboardEvent, id: string) => {
    const index = ordered.findIndex((entity) => entity.id === id);
    let next: string | undefined;
    switch (event.key) {
      case "Enter":
      case " ":
        event.preventDefault();
        onSelect(id);
        return;
      case "ArrowRight":
      case "ArrowDown":
        next = ordered[(index + 1) % ordered.length]?.id;
        break;
      case "ArrowLeft":
      case "ArrowUp":
        next = ordered[(index - 1 + ordered.length) % ordered.length]?.id;
        break;
      case "Home":
        next = ordered[0]?.id;
        break;
      case "End":
        next = ordered[ordered.length - 1]?.id;
        break;
      default:
        return;
    }
    if (!next) return;
    event.preventDefault();
    focusNode(next);
    centerOn(next);
  };

  const onCanvasKeyDown = (event: React.KeyboardEvent) => {
    if (event.target instanceof HTMLInputElement) return;
    if (event.key === "+" || event.key === "=") zoomBy(1.25);
    else if (event.key === "-" || event.key === "_") zoomBy(0.8);
    else if (event.key === "0") fitTo(simRef.current);
    else return;
    event.preventDefault();
  };

  const submitSearch = () => {
    const first = matches[0];
    if (!first) return;
    onSelect(first);
    centerOn(first, Math.max(viewRef.current.zoom, 1));
  };

  const sim = simRef.current;
  const focus = hoverId ?? (selectedVisible ? selectedId : null);
  const focusNeighbours = focus ? adjacency.get(focus) ?? new Set<string>() : null;
  const searching = query.trim().length > 0;
  const tabbableId = selectedVisible && shownIds.has(selectedId!) ? selectedId : ordered[0]?.id ?? null;
  const allLabels = shown.length <= ALL_LABELS_LIMIT || view.zoom >= ALL_LABELS_ZOOM;
  const fontSize = 12 / view.zoom;
  const presentKinds = new Set(allEdges.map((edge) => edge.kind));

  const describe = (edge: ConsensusCanvasEdge) => {
    const from = entityById.get(edge.storedFrom)?.title ?? edge.storedFrom;
    const to = entityById.get(edge.storedTo)?.title ?? edge.storedTo;
    return { from, to, verb: t(($) => $.consensus.graph.sentence[edge.kind]) };
  };

  return (
    <div className="flex min-w-0 flex-none flex-col lg:flex-1" onKeyDown={onCanvasKeyDown}>
      <div className="flex flex-wrap items-center gap-2 border-b p-2" role="toolbar" aria-label={g("canvas_label")}>
        <div className="flex rounded-md border p-0.5" role="group" aria-label={g("mode")}>
          {(["overview", "local"] as const).map((value) => (
            <Button key={value} size="sm" variant={mode === value ? "secondary" : "ghost"} aria-pressed={mode === value} onClick={() => setMode(value)}>
              {g(value)}
            </Button>
          ))}
        </div>
        {mode === "local" && (
          <label className="flex items-center gap-1.5 text-caption text-muted-foreground">
            {g("depth")}
            <input type="range" min={1} max={4} step={1} value={depth} aria-valuetext={String(depth)}
              onChange={(event) => setDepth(Number(event.target.value))} className="w-20 accent-primary" />
            <span className="w-3 tabular-nums text-foreground">{depth}</span>
          </label>
        )}
        <form role="search" className="flex min-w-[10rem] flex-1 items-center gap-1.5" onSubmit={(event) => { event.preventDefault(); submitSearch(); }}>
          <Input value={query} onChange={(event) => setQuery(event.target.value)} aria-label={g("search")} placeholder={g("search_placeholder")} className="h-8 min-w-0 flex-1" />
          {searching && (
            <span className="shrink-0 text-caption text-muted-foreground" aria-live="polite" data-testid="consensus-graph-matches">
              {matches.length ? t(($) => $.consensus.graph.matches, { count: matches.length }) : g("no_match")}
            </span>
          )}
        </form>
        <div className="flex items-center gap-0.5">
          <span className="w-10 text-right text-caption tabular-nums text-muted-foreground" data-testid="consensus-canvas-zoom">{Math.round(view.zoom * 100)}%</span>
          <Button size="icon-sm" variant="ghost" aria-label={g("zoom_out")} title={g("zoom_out")} onClick={() => zoomBy(0.8)}><Minus /></Button>
          <Button size="icon-sm" variant="ghost" aria-label={g("zoom_in")} title={g("zoom_in")} onClick={() => zoomBy(1.25)}><Plus /></Button>
          <Button size="icon-sm" variant="ghost" aria-label={g("fit")} title={g("fit")} onClick={() => fitTo(simRef.current)}><Maximize2 /></Button>
          <Button size="icon-sm" variant="ghost" aria-label={g("center")} title={g("center")} disabled={!selectedVisible} onClick={() => selectedId && centerOn(selectedId)}><Locate /></Button>
        </div>
      </div>
      {mode === "local" && !selectedVisible && (
        <p className="border-b px-3 py-1.5 text-caption text-muted-foreground" role="status">{g("local_needs_selection")}</p>
      )}
      <div ref={sectionRef} data-testid="consensus-canvas-viewport" className="relative min-h-[320px] flex-1 overflow-hidden bg-muted/20">
        <svg
          ref={svgRef}
          role="group"
          aria-label={g("canvas_label")}
          aria-describedby={`${markerPrefix}-hint`}
          data-testid="consensus-canvas"
          data-mode={localActive ? "local" : "overview"}
          width="100%"
          height="100%"
          className="absolute inset-0 h-full w-full cursor-grab select-none touch-none active:cursor-grabbing"
          onPointerDown={(event) => {
            const target = (event.target as Element).closest?.("[data-graph-consensus-id]");
            if (event.button !== 0) return;
            if (target) {
              pointer.current = { kind: "node", id: target.getAttribute("data-graph-consensus-id")!, x: event.clientX, y: event.clientY, moved: false, pointerId: event.pointerId };
            } else {
              pointer.current = { kind: "pan", x: event.clientX, y: event.clientY, moved: false, viewX: viewRef.current.x, viewY: viewRef.current.y, pointerId: event.pointerId };
            }
            suppressClick.current = false;
          }}
          onPointerMove={(event) => {
            const state = pointer.current;
            if (!state || state.pointerId !== event.pointerId) return;
            const dx = event.clientX - state.x;
            const dy = event.clientY - state.y;
            if (state.kind === "pan") {
              if (!state.moved && Math.hypot(dx, dy) < GRAPH_DRAG_THRESHOLD) return;
              state.moved = true;
              setView({ ...viewRef.current, x: state.viewX + dx, y: state.viewY + dy });
              return;
            }
            if (!state.moved && Math.hypot(dx, dy) < GRAPH_DRAG_THRESHOLD) return;
            if (!state.moved) {
              state.moved = true;
              (event.currentTarget as Element).setPointerCapture?.(event.pointerId);
            }
            const node = simRef.current?.byId.get(state.id);
            if (!node || !simRef.current) return;
            const world = toWorld(event.clientX, event.clientY);
            node.fx = world.x;
            node.fy = world.y;
            node.x = world.x;
            node.y = world.y;
            setFrame((frame) => frame + 1);
            if (!prefersReducedMotion()) {
              simRef.current.alphaTarget = 0.3;
              reheat(simRef.current, 0.3);
              run();
            }
          }}
          onPointerUp={(event) => {
            const state = pointer.current;
            pointer.current = null;
            if (!state || state.pointerId !== event.pointerId) return;
            if (state.kind === "node" && state.moved) {
              suppressClick.current = true;
              const node = simRef.current?.byId.get(state.id);
              if (node && simRef.current) {
                // Release the pin as Obsidian does; reduced motion leaves it where dropped.
                if (!prefersReducedMotion()) {
                  node.fx = null;
                  node.fy = null;
                }
                simRef.current.alphaTarget = 0;
              }
            }
          }}
          onPointerCancel={() => {
            pointer.current = null;
            if (simRef.current) simRef.current.alphaTarget = 0;
          }}
        >
          <defs>
            {CONSENSUS_EDGE_KINDS.map((kind) => (
              <marker key={kind} id={`${markerPrefix}-arrow-${kind}`} viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse" markerUnits="userSpaceOnUse">
                <path d="M0,0 L10,5 L0,10 z" fill="currentColor" className={EDGE_STYLE[kind].className} />
              </marker>
            ))}
          </defs>
          <g transform={`translate(${view.x},${view.y}) scale(${view.zoom})`}>
            {sim && shownEdges.map((edge) => {
              const d = edgeGeometry(edge, sim);
              if (!d) return null;
              const style = EDGE_STYLE[edge.kind];
              const incident = focus !== null && (edge.source === focus || edge.target === focus);
              const dim = focus !== null && !incident;
              const sentence = describe(edge);
              return (
                <g key={edge.id} data-edge-kind={edge.kind} data-stored-from={edge.storedFrom} data-stored-to={edge.storedTo}
                  data-display-from={edge.source} data-display-to={edge.target} className={style.className}
                  opacity={dim ? 0.15 : incident ? 1 : 0.6}>
                  <title>{`${sentence.from} — ${sentence.verb} → ${sentence.to}`}</title>
                  <path d={d} fill="none" stroke="currentColor" strokeWidth={incident ? style.width * 1.6 : style.width}
                    strokeDasharray={style.dash} markerEnd={`url(#${markerPrefix}-arrow-${edge.kind})`} vectorEffect="non-scaling-stroke" />
                </g>
              );
            })}
            {sim && shown.map((entity) => {
              const node = sim.byId.get(entity.id);
              if (!node) return null;
              const selected = entity.id === selectedId;
              const isFocus = entity.id === focus;
              const neighbour = focusNeighbours?.has(entity.id) ?? false;
              const matched = matchSet.has(entity.id);
              const dim = (focus !== null && !isFocus && !neighbour) || (searching && !matched);
              const showLabel = allLabels || selected || isFocus || neighbour || matched;
              const valid = entity.status === "valid";
              const radius = node.radius;
              const degree = adjacency.get(entity.id)?.size ?? 0;
              return (
                <g key={entity.id} data-graph-consensus-id={entity.id} role="button" tabIndex={entity.id === tabbableId ? 0 : -1}
                  aria-pressed={selected}
                  aria-label={t(($) => $.consensus.graph.node_label, { title: entity.title, type: entity.entity_type, status: entity.status, count: degree })}
                  data-dimmed={dim || undefined} data-neighbor={neighbour || undefined} data-match={matched || undefined}
                  data-distance={distance?.get(entity.id)}
                  transform={`translate(${node.x},${node.y})`}
                  opacity={dim ? 0.25 : 1}
                  className="cursor-pointer outline-none [&:focus-visible>circle.ring]:stroke-ring"
                  onClick={() => {
                    if (suppressClick.current) { suppressClick.current = false; return; }
                    onSelect(entity.id);
                  }}
                  onKeyDown={(event) => onNodeKeyDown(event, entity.id)}
                  onPointerEnter={() => setHoverId(entity.id)}
                  onPointerLeave={() => setHoverId((current) => (current === entity.id ? null : current))}
                  onFocus={() => setHoverId(entity.id)}
                  onBlur={() => setHoverId((current) => (current === entity.id ? null : current))}>
                  <title>{`${entity.title} · ${entity.entity_type} · ${entity.status}`}</title>
                  <circle className="ring" r={radius + 4} fill="none" stroke="transparent" strokeWidth={3} vectorEffect="non-scaling-stroke" />
                  {(selected || matched) && (
                    <circle r={radius + 4} fill="none" stroke="currentColor" strokeWidth={selected ? 2.5 : 1.5}
                      strokeDasharray={selected ? undefined : "3 2"} className="text-foreground" vectorEffect="non-scaling-stroke" />
                  )}
                  <circle r={radius} className={`${NODE_FILL[entity.entity_type] ?? "fill-faint-foreground"} stroke-background`}
                    strokeWidth={valid ? 1.5 : 2} strokeDasharray={valid ? undefined : "3 2"} fillOpacity={valid ? 1 : 0.45} vectorEffect="non-scaling-stroke" />
                  {!valid && <circle r={radius} fill="none" stroke="currentColor" strokeDasharray="3 2" className="text-foreground" strokeWidth={1.25} vectorEffect="non-scaling-stroke" />}
                  {showLabel && (
                    <text y={radius + fontSize + 2} textAnchor="middle" fontSize={fontSize}
                      className={`fill-foreground stroke-background ${selected || isFocus ? "font-semibold" : ""}`}
                      strokeWidth={3 / view.zoom} paintOrder="stroke" strokeLinejoin="round">
                      {truncateLabel(entity.title)}
                    </text>
                  )}
                </g>
              );
            })}
          </g>
        </svg>
        <p id={`${markerPrefix}-hint`} className="sr-only">{g("keyboard_hint")}</p>
        <details className="absolute bottom-2 left-2 max-w-[calc(100%-1rem)] rounded-md border bg-background/90 p-2 text-caption shadow-sm backdrop-blur" data-testid="consensus-graph-legend">
          <summary className="cursor-pointer font-medium">{g("legend")}</summary>
          <div className="mt-2 grid gap-3 sm:grid-cols-2">
            <div>
              <p className="mb-1 text-muted-foreground">{g("entities_legend")}</p>
              <ul className="space-y-1">
                {CONSENSUS_TYPES.map((type) => (
                  <li key={type} className="flex items-center gap-2">
                    <svg className="size-3 shrink-0" viewBox="0 0 12 12" aria-hidden="true"><circle cx="6" cy="6" r="5" className={NODE_FILL[type]} /></svg>
                    {type}
                  </li>
                ))}
                <li className="flex items-center gap-2">
                  <svg className="size-3 shrink-0" viewBox="0 0 12 12" aria-hidden="true"><circle cx="6" cy="6" r="5" fill="none" stroke="currentColor" strokeDasharray="3 2" /></svg>
                  {g("not_valid")}
                </li>
              </ul>
            </div>
            <div>
              <p className="mb-1 text-muted-foreground">{g("relations_legend")}</p>
              <ul className="space-y-1">
                {CONSENSUS_EDGE_KINDS.filter((kind) => kind !== "OTHER" || presentKinds.has("OTHER")).map((kind) => (
                  <li key={kind} className="flex items-start gap-2" data-legend-kind={kind}>
                    <svg className={`mt-1 h-2 w-8 shrink-0 ${EDGE_STYLE[kind].className}`} viewBox="0 0 32 8" aria-hidden="true">
                      <line x1="1" y1="4" x2="25" y2="4" stroke="currentColor" strokeWidth={1.5} strokeDasharray={EDGE_STYLE[kind].dash} />
                      <path d="M24,0 L31,4 L24,8 z" fill="currentColor" />
                    </svg>
                    <span><span className="text-foreground">{kindLabel(kind)}</span> <span className="text-muted-foreground">— {t(($) => $.consensus.graph.kind_hint[kind])}</span></span>
                  </li>
                ))}
              </ul>
            </div>
          </div>
        </details>
      </div>
      <details className="border-t px-3 py-2 text-caption" data-testid="consensus-graph-text-view">
        <summary className="cursor-pointer font-medium">{g("text_view")} ({shownEdges.length})</summary>
        {shownEdges.length === 0 ? <p className="mt-1 text-muted-foreground">{g("text_empty")}</p> : (
          <ul className="mt-1 max-h-48 space-y-0.5 overflow-y-auto">
            {shownEdges.map((edge) => {
              const sentence = describe(edge);
              return (
                <li key={edge.id} data-relation-kind={edge.kind} className="flex flex-wrap items-baseline gap-x-1">
                  <button type="button" className="text-primary underline-offset-2 hover:underline [overflow-wrap:anywhere]" onClick={() => onSelect(edge.storedFrom)}>{sentence.from}</button>
                  <span className="text-muted-foreground">— {sentence.verb} →</span>
                  <button type="button" className="text-primary underline-offset-2 hover:underline [overflow-wrap:anywhere]" onClick={() => onSelect(edge.storedTo)}>{sentence.to}</button>
                </li>
              );
            })}
          </ul>
        )}
      </details>
    </div>
  );
}
