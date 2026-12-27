"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { statusCategoryOfKey } from "@multica/core/issues";
import type { Issue } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { SliderRow } from "./graph-setting-controls";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import {
  AlertTriangle,
  LocateFixed,
  Minus,
  Network,
  Plus,
  Search,
  SlidersHorizontal,
} from "lucide-react";
import { AppLink, resolveClickIntent, useIntentNavigate } from "../../navigation";
import { useT } from "../../i18n";
import {
  buildIssueGraphModel,
  type IssueGraphEdgeKind,
} from "./issue-graph-model";
import {
  FORCE_RANGES,
  bounds,
  createSimulation,
  isActive,
  reheat,
  settle,
  tick,
  type GraphForces,
  type SimNode,
  type Simulation,
} from "./issue-graph-physics";
import {
  DEFAULT_GRAPH_SETTINGS,
  DISPLAY_RANGES,
  filterGraphIssues,
  labelOpacity,
  loadGraphSettings,
  normalizeGraphSettings,
  saveGraphSettings,
  withoutOrphans,
  type IssueGraphSettings,
} from "./issue-graph-settings";

import { GRAPH_DRAG_THRESHOLD, zoomGraphAround } from "./issue-graph-viewport";
import { PropositionGraphView, type PropositionGraphProps } from "./proposition-graph-view";

const MIN_ZOOM = 0.15;
const MAX_ZOOM = 3;

const EDGE_STYLE: Record<
  IssueGraphEdgeKind,
  { stroke: string; dash?: string; marker: string }
> = {
  explicit: {
    stroke: "var(--color-accent-foreground)",
    marker: "issue-graph-arrow-explicit",
  },
  stage: {
    stroke: "var(--color-muted-foreground)",
    marker: "issue-graph-arrow-stage",
  },
  parent: {
    stroke: "var(--color-faint-foreground)",
    dash: "6 5",
    marker: "issue-graph-arrow-parent",
  },
};

const STATUS_COLOR: Record<string, string> = {
  backlog: "var(--color-faint-foreground)",
  todo: "var(--color-muted-foreground)",
  in_progress: "var(--color-info)",
  in_review: "var(--color-warning)",
  done: "var(--color-success)",
  blocked: "var(--color-destructive)",
  cancelled: "var(--color-faint-foreground)",
};

/** Field heat held while a node is dragged (d3's conventional 0.3). */
const DRAG_ALPHA_TARGET = 0.3;
/** Release fling: world px per frame, capped, then damped by the field. */
const FLING_MAX = 30;
const FLING_GAIN = 0.8;

/** Edge endpoints on the two circles' rims, leaving room for an arrowhead. */
function edgeLine(
  source: { x: number; y: number; radius: number },
  target: { x: number; y: number; radius: number },
  gap: number,
) {
  const dx = target.x - source.x;
  const dy = target.y - source.y;
  const distance = Math.max(1, Math.hypot(dx, dy));
  return {
    x1: source.x + (dx / distance) * source.radius,
    y1: source.y + (dy / distance) * source.radius,
    x2: target.x - (dx / distance) * (target.radius + gap),
    y2: target.y - (dy / distance) * (target.radius + gap),
  };
}

function clampVector(x: number, y: number, maximum: number) {
  const length = Math.hypot(x, y);
  return length > maximum ? { x: (x / length) * maximum, y: (y / length) * maximum } : { x, y };
}

function clamp(value: number, minimum: number, maximum: number) {
  return Math.min(maximum, Math.max(minimum, value));
}

function prefersReducedMotion() {
  return typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function LegendLine({ kind }: { kind: IssueGraphEdgeKind }) {
  const style = EDGE_STYLE[kind];
  return (
    <svg className="h-3 w-8 shrink-0" viewBox="0 0 32 12" aria-hidden="true">
      <path
        d="M1 6 H29"
        fill="none"
        stroke={style.stroke}
        strokeWidth="1.75"
        strokeDasharray={style.dash}
      />
      <path d="M25 2 L31 6 L25 10 Z" fill={style.stroke} />
    </svg>
  );
}

function SettingsSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="space-y-2.5 border-t px-3 py-3 first:border-t-0">
      <h3 className="text-caption font-medium text-muted-foreground">{title}</h3>
      {children}
    </section>
  );
}

function ToggleRow({ label, checked, onChange }: { label: string; checked: boolean; onChange: (value: boolean) => void }) {
  return (
    <label className="flex cursor-pointer items-center justify-between gap-3 text-body">
      <span>{label}</span>
      <Switch size="sm" checked={checked} onCheckedChange={(value) => onChange(Boolean(value))} />
    </label>
  );
}


interface GraphPalette {
  edge: Record<IssueGraphEdgeKind, string>;
  status: Record<string, string>;
  nodeStroke: string;
  ring: string;
  warning: string;
  label: string;
  labelMuted: string;
  halo: string;
  font: string;
}

/** Canvas cannot read CSS variables, so resolve the theme tokens through a
 * probe element; re-run whenever the theme changes. */
function resolvePalette(host: HTMLElement): GraphPalette {
  const probe = document.createElement("span");
  probe.style.display = "none";
  host.appendChild(probe);
  const read = (value: string) => {
    probe.style.color = "";
    probe.style.color = value;
    return getComputedStyle(probe).color;
  };
  const palette: GraphPalette = {
    edge: {
      explicit: read(EDGE_STYLE.explicit.stroke),
      stage: read(EDGE_STYLE.stage.stroke),
      parent: read(EDGE_STYLE.parent.stroke),
    },
    status: Object.fromEntries(
      Object.entries(STATUS_COLOR).map(([key, value]) => [key, read(value)]),
    ),
    nodeStroke: read("var(--color-surface-raised)"),
    ring: read("var(--color-ring)"),
    warning: read("var(--color-warning)"),
    label: read("var(--color-foreground)"),
    labelMuted: read("var(--color-muted-foreground)"),
    halo: read("var(--color-background)"),
    font: getComputedStyle(host).fontFamily || "sans-serif",
  };
  probe.remove();
  return palette;
}

function truncate(text: string, maximum: number) {
  return text.length > maximum ? `${text.slice(0, maximum - 1)}…` : text;
}

interface NodeDrag {
  id: string;
  x: number;
  y: number;
  /** Grab point relative to the node centre, in world units. */
  offsetX: number;
  offsetY: number;
  moved: boolean;
  button: number;
  /** Plain primary presses drag; modified and middle presses only open. */
  draggable: boolean;
  /** Recent pointer samples for the release fling. */
  samples: { x: number; y: number; t: number }[];
}

type IssueGraphProps = { issues: Issue[]; layout?: "force" | "chronological" };

export function IssueGraphView(props: IssueGraphProps | PropositionGraphProps) {
  if ("tree" in props) return <PropositionGraphView {...props} />;
  return <DependencyGraphView {...props} />;
}

function DependencyGraphView({ issues, layout = "force" }: IssueGraphProps) {
  const chronological = layout === "chronological";
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const navigate = useIntentNavigate();
  const viewportRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [settings, setSettings] = useState<IssueGraphSettings>(loadGraphSettings);
  const [view, setView] = useState({ zoom: 1, x: 0, y: 0 });
  const [hoveredId, setHoveredId] = useState<string | null>(null);
  const [draggedId, setDraggedId] = useState<string | null>(null);
  const [focusedId, setFocusedId] = useState<string | null>(null);
  const [panning, setPanning] = useState(false);
  // Everything the frame loop reads lives in refs: one canvas is redrawn per
  // frame and React renders only when the UI around it changes.
  const simRef = useRef<Simulation | null>(null);
  const rafRef = useRef(0);
  const drawRafRef = useRef(0);
  const viewTouched = useRef(false);
  const nodeDrag = useRef<NodeDrag | null>(null);
  const canvasDrag = useRef<{ x: number; y: number; panX: number; panY: number } | null>(null);
  const viewRef = useRef(view);
  const sizeRef = useRef({ width: 0, height: 0, dpr: 1 });
  const paletteRef = useRef<GraphPalette | null>(null);

  useEffect(() => saveGraphSettings(settings), [settings]);

  const { search, showCompleted } = settings;
  const filtered = useMemo(
    () => filterGraphIssues(issues, { ...DEFAULT_GRAPH_SETTINGS, search, showCompleted }),
    [issues, search, showCompleted],
  );
  const model = useMemo(() => {
    const built = buildIssueGraphModel(filtered, layout);
    return settings.showOrphans ? built : withoutOrphans(built);
  }, [filtered, layout, settings.showOrphans]);
  const neighbors = useMemo(() => {
    const map = new Map<string, Set<string>>();
    for (const node of model.nodes) map.set(node.issue.id, new Set());
    for (const edge of model.edges) {
      map.get(edge.source)?.add(edge.target);
      map.get(edge.target)?.add(edge.source);
    }
    return map;
  }, [model]);

  // A dragged node keeps its neighbourhood lit even when the pointer outruns
  // it, as in Obsidian; keyboard focus lights it the same way.
  const focusId = draggedId ?? hoveredId ?? focusedId;
  const highlightedIds = useMemo(() => {
    if (!focusId) return null;
    return new Set([focusId, ...(neighbors.get(focusId) ?? [])]);
  }, [focusId, neighbors]);

  const frameState = useRef({ model, settings, focusId, draggedId, focusedId, highlightedIds });
  frameState.current = { model, settings, focusId, draggedId, focusedId, highlightedIds };
  const forcesRef = useRef<GraphForces>(settings.forces);
  forcesRef.current = settings.forces;

  const draw = useCallback(() => {
    const canvas = canvasRef.current;
    const sim = simRef.current;
    const ctx = canvas?.getContext("2d");
    if (!canvas || !ctx) return;
    if (!paletteRef.current && viewportRef.current) {
      paletteRef.current = resolvePalette(viewportRef.current);
    }
    const palette = paletteRef.current;
    const { width, height, dpr } = sizeRef.current;
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, width, height);
    if (!sim || !palette) return;
    const { model: current, settings: config, focusId: lit, draggedId: dragged, focusedId: keyboard, highlightedIds: litIds } = frameState.current;
    const { zoom, x: panX, y: panY } = viewRef.current;
    const scaleOf = (id: string) => (id === dragged ? 1.4 : id === lit ? 1.25 : 1);

    ctx.save();
    ctx.translate(panX, panY);
    ctx.scale(zoom, zoom);

    // Edges first, under the nodes.
    const arrowGap = config.arrows ? 5 : 0;
    ctx.lineCap = "round";
    for (const edge of current.edges) {
      const source = sim.byId.get(edge.source);
      const target = sim.byId.get(edge.target);
      if (!source || !target) continue;
      const touches = lit !== null && (edge.source === lit || edge.target === lit);
      const start = { ...source, radius: source.radius * scaleOf(source.id) };
      const end = { ...target, radius: target.radius * scaleOf(target.id) };
      // Route a backward-in-time edge away from a forward edge between the
      // same nodes, so the two directions remain individually visible.
      const control = chronological && source.x > target.x
        ? {
            x: (source.x + target.x) / 2,
            y: (source.y + target.y) / 2 - 42,
            radius: 0,
          }
        : null;
      const { x2, y2 } = edgeLine(control ?? start, end, arrowGap);
      const { x1, y1 } = edgeLine(start, control ?? end, 0);
      const color = palette.edge[edge.kind];
      ctx.globalAlpha = lit === null ? 0.7 : touches ? 0.95 : 0.08;
      ctx.strokeStyle = color;
      ctx.lineWidth = (touches ? 2.4 : 1.3) * config.linkWidth;
      ctx.setLineDash(EDGE_STYLE[edge.kind].dash ? [6, 5] : []);
      ctx.beginPath();
      ctx.moveTo(x1, y1);
      if (control) ctx.quadraticCurveTo(control.x, control.y, x2, y2);
      else ctx.lineTo(x2, y2);
      ctx.stroke();
      if (config.arrows) {
        const angle = Math.atan2(y2 - (control?.y ?? y1), x2 - (control?.x ?? x1));
        const size = 5 + ctx.lineWidth;
        ctx.setLineDash([]);
        ctx.fillStyle = color;
        ctx.beginPath();
        ctx.moveTo(x2 + Math.cos(angle) * arrowGap, y2 + Math.sin(angle) * arrowGap);
        ctx.lineTo(x2 + Math.cos(angle + 2.6) * size, y2 + Math.sin(angle + 2.6) * size);
        ctx.lineTo(x2 + Math.cos(angle - 2.6) * size, y2 + Math.sin(angle - 2.6) * size);
        ctx.closePath();
        ctx.fill();
      }
    }
    ctx.setLineDash([]);

    // Nodes, with the lit neighbourhood drawn last so it sits on top.
    const left = -panX / zoom;
    const top = -panY / zoom;
    const right = left + width / zoom;
    const bottom = top + height / zoom;
    const visible = (node: SimNode, margin: number) =>
      node.x + margin >= left && node.x - margin <= right && node.y + margin >= top && node.y - margin <= bottom;
    const order = litIds
      ? [...current.nodes.filter((node) => !litIds.has(node.issue.id)), ...current.nodes.filter((node) => litIds.has(node.issue.id))]
      : current.nodes;
    for (const node of order) {
      const position = sim.byId.get(node.issue.id);
      if (!position || !visible(position, position.radius * 2 + 8)) continue;
      const radius = position.radius * scaleOf(node.issue.id);
      const category = node.issue.status_category ?? statusCategoryOfKey(node.issue.status);
      ctx.globalAlpha = litIds && !litIds.has(node.issue.id) ? 0.2 : 1;
      ctx.beginPath();
      ctx.arc(position.x, position.y, radius, 0, Math.PI * 2);
      ctx.fillStyle = palette.status[category] ?? palette.status.todo!;
      ctx.fill();
      ctx.lineWidth = 2;
      ctx.strokeStyle = palette.nodeStroke;
      ctx.stroke();
      if (current.cyclicNodeIds.has(node.issue.id)) {
        ctx.beginPath();
        ctx.arc(position.x, position.y, radius + 4, 0, Math.PI * 2);
        ctx.strokeStyle = palette.warning;
        ctx.lineWidth = 2;
        ctx.stroke();
      }
      if (node.issue.id === keyboard) {
        ctx.beginPath();
        ctx.arc(position.x, position.y, radius + 6, 0, Math.PI * 2);
        ctx.strokeStyle = palette.ring;
        ctx.lineWidth = 2.5;
        ctx.stroke();
      }
    }
    ctx.restore();

    // Labels in screen space, so text stays at application size: faded in by
    // zoom, and always shown for the lit neighbourhood.
    const baseOpacity = labelOpacity(zoom, config.labelZoom);
    if (baseOpacity === 0 && !litIds) return;
    ctx.textAlign = "center";
    ctx.textBaseline = "top";
    ctx.lineJoin = "round";
    for (const node of order) {
      const id = node.issue.id;
      const opacity = litIds ? (litIds.has(id) ? 1 : 0) : baseOpacity;
      if (opacity === 0) continue;
      const position = sim.byId.get(id);
      if (!position || !visible(position, 120 / zoom)) continue;
      const sx = panX + position.x * zoom;
      const sy = panY + (position.y + position.radius * scaleOf(id)) * zoom + 5;
      ctx.globalAlpha = opacity;
      ctx.lineWidth = 3;
      ctx.strokeStyle = palette.halo;
      ctx.font = `500 12px ${palette.font}`;
      const title = truncate(node.issue.title, 32);
      ctx.strokeText(title, sx, sy);
      ctx.fillStyle = palette.label;
      ctx.fillText(title, sx, sy);
      ctx.font = `400 11px ${palette.font}`;
      ctx.strokeText(node.issue.identifier, sx, sy + 15);
      ctx.fillStyle = palette.labelMuted;
      ctx.fillText(node.issue.identifier, sx, sy + 15);
    }
    ctx.globalAlpha = 1;
  }, [chronological]);

  const requestDraw = useCallback(() => {
    if (drawRafRef.current) return;
    drawRafRef.current = requestAnimationFrame(() => {
      drawRafRef.current = 0;
      draw();
    });
  }, [draw]);

  const applyView = useCallback(
    (next: { zoom: number; x: number; y: number }) => {
      viewRef.current = next;
      setView(next);
      requestDraw();
    },
    [requestDraw],
  );

  const fit = useCallback(() => {
    const viewport = viewportRef.current;
    const sim = simRef.current;
    if (!viewport || !sim) return;
    const rect = viewport.getBoundingClientRect();
    const box = bounds(sim);
    const margin = 64;
    const width = Math.max(1, box.maxX - box.minX);
    const height = Math.max(1, box.maxY - box.minY);
    const zoom = clamp(
      Math.min((rect.width - margin * 2) / width, (rect.height - margin * 2) / height),
      chronological ? 0.5 : MIN_ZOOM,
      // Fitting never zooms past 100%, so a small graph does not open with
      // every label showing.
      1,
    );
    applyView({
      zoom,
      x: chronological && width * zoom + margin * 2 > rect.width
        ? rect.width - margin - box.maxX * zoom
        : rect.width / 2 - ((box.minX + box.maxX) / 2) * zoom,
      y: rect.height / 2 - ((box.minY + box.maxY) / 2) * zoom,
    });
  }, [applyView, chronological]);

  // Keep the simulation loop running while the field is warm.
  const kick = useCallback(() => {
    if (chronological || rafRef.current || prefersReducedMotion()) return;
    const step = () => {
      const sim = simRef.current;
      if (!sim) {
        rafRef.current = 0;
        return;
      }
      tick(sim, frameState.current.model.edges, forcesRef.current);
      draw();
      if (isActive(sim)) {
        rafRef.current = requestAnimationFrame(step);
      } else {
        rafRef.current = 0;
        if (!viewTouched.current) fit();
      }
    };
    rafRef.current = requestAnimationFrame(step);
  }, [chronological, draw, fit]);

  useEffect(
    () => () => {
      cancelAnimationFrame(rafRef.current);
      cancelAnimationFrame(drawRafRef.current);
    },
    [],
  );

  const empty = issues.length === 0;

  // Size the canvas to its box at device resolution.
  useEffect(() => {
    const viewport = viewportRef.current;
    const canvas = canvasRef.current;
    if (!viewport || !canvas) return;
    const resize = () => {
      const rect = viewport.getBoundingClientRect();
      const dpr = window.devicePixelRatio || 1;
      sizeRef.current = { width: rect.width, height: rect.height, dpr };
      canvas.width = Math.max(1, Math.round(rect.width * dpr));
      canvas.height = Math.max(1, Math.round(rect.height * dpr));
      canvas.style.width = `${rect.width}px`;
      canvas.style.height = `${rect.height}px`;
      if (chronological && !viewTouched.current) fit();
      else draw();
    };
    resize();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(resize);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [chronological, draw, empty, fit]);

  // Re-resolve colours when the theme flips.
  useEffect(() => {
    const refresh = () => {
      paletteRef.current = null;
      requestDraw();
    };
    const observer = new MutationObserver(refresh);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme", "style"] });
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    media.addEventListener("change", refresh);
    return () => {
      observer.disconnect();
      media.removeEventListener("change", refresh);
    };
  }, [requestDraw]);

  // React registers wheel listeners as passive; zooming must not also
  // scroll the page underneath.
  useEffect(() => {
    const viewport = viewportRef.current;
    if (!viewport) return;
    const stop = (event: WheelEvent) => event.preventDefault();
    viewport.addEventListener("wheel", stop, { passive: false });
    return () => viewport.removeEventListener("wheel", stop);
  }, [empty]);

  // A new node set (issues, filters, node size) keeps the positions nodes
  // already had and lets the field settle around the change.
  useEffect(() => {
    const scale = settings.nodeSize;
    const seeds = model.nodes.map((node) => ({
      id: node.issue.id,
      x: node.x + node.radius - (chronological ? 0 : model.width / 2),
      y: node.y + node.radius - (chronological ? 0 : model.height / 2),
      radius: node.radius * scale,
    }));
    const previous = simRef.current;
    const sim = createSimulation(seeds, chronological ? undefined : previous ?? undefined);
    sim.alpha = previous ? 0.5 : 0.8;
    simRef.current = sim;
    if (chronological) {
      if (!viewTouched.current) fit();
      else draw();
      return;
    }
    if (prefersReducedMotion()) {
      settle(sim, model.edges, forcesRef.current);
      if (!viewTouched.current) fit();
      else draw();
      return;
    }
    if (!previous) requestAnimationFrame(fit);
    kick();
  }, [chronological, draw, fit, kick, model, settings.nodeSize]);

  // Changing a force reheats the field so the change is visible.
  useEffect(() => {
    const sim = simRef.current;
    if (!sim || chronological) return;
    if (prefersReducedMotion()) {
      reheat(sim, 1);
      settle(sim, frameState.current.model.edges, settings.forces);
      draw();
      return;
    }
    reheat(sim, 0.6);
    kick();
  }, [chronological, draw, kick, settings.forces]);

  // Hover, drag, focus and display settings only change the picture.
  useEffect(() => {
    requestDraw();
  }, [requestDraw, highlightedIds, draggedId, focusedId, settings.arrows, settings.labelZoom, settings.linkWidth]);

  const update = (patch: Partial<IssueGraphSettings>) =>
    setSettings((current) => ({ ...current, ...patch }));
  const updateForce = (key: keyof GraphForces, value: number) =>
    setSettings((current) => ({ ...current, forces: { ...current.forces, [key]: value } }));

  const zoomAround = (point: { x: number; y: number }, nextZoom: number) => {
    viewTouched.current = true;
    const zoom = clamp(nextZoom, MIN_ZOOM, MAX_ZOOM);
    applyView(zoomGraphAround(viewRef.current, point, zoom));
  };
  const zoomAtCenter = (nextZoom: number) => {
    const rect = viewportRef.current?.getBoundingClientRect();
    if (rect) zoomAround({ x: rect.width / 2, y: rect.height / 2 }, nextZoom);
  };
  const toWorld = (clientX: number, clientY: number) => {
    const rect = viewportRef.current!.getBoundingClientRect();
    const current = viewRef.current;
    return {
      x: (clientX - rect.left - current.x) / current.zoom,
      y: (clientY - rect.top - current.y) / current.zoom,
    };
  };
  /** The topmost node under a client point, with a little slop for small dots. */
  const nodeAt = (clientX: number, clientY: number): SimNode | null => {
    const sim = simRef.current;
    if (!sim) return null;
    const world = toWorld(clientX, clientY);
    const slop = 4 / viewRef.current.zoom;
    let best: SimNode | null = null;
    let bestDistance = Infinity;
    for (const node of frameState.current.model.nodes) {
      const position = sim.byId.get(node.issue.id);
      if (!position) continue;
      const distance = Math.hypot(position.x - world.x, position.y - world.y);
      if (distance <= position.radius + slop && distance < bestDistance) {
        best = position;
        bestDistance = distance;
      }
    }
    return best;
  };

  const issueById = useMemo(
    () => new Map(model.nodes.map((node) => [node.issue.id, node.issue])),
    [model.nodes],
  );
  const openIssue = (id: string, event: Pick<MouseEvent, "button" | "metaKey" | "ctrlKey" | "shiftKey">) => {
    const issue = issueById.get(id);
    if (!issue) return;
    navigate(paths.issueDetail(id), resolveClickIntent(event), issue.identifier);
  };

  const endDrag = (fling: boolean) => {
    const active = nodeDrag.current;
    nodeDrag.current = null;
    setDraggedId(null);
    const sim = simRef.current;
    const node = active ? sim?.byId.get(active.id) : undefined;
    if (!sim || !node || !active) return;
    node.fx = null;
    node.fy = null;
    sim.alphaTarget = 0;
    if (fling && active.moved && !prefersReducedMotion()) {
      // Carry the pointer's last ~80 ms of motion into the release.
      const now = performance.now();
      const recent = active.samples.filter((sample) => now - sample.t < 80);
      if (recent.length >= 2) {
        const first = recent[0]!;
        const last = recent[recent.length - 1]!;
        const frames = Math.max(1, (last.t - first.t) / 16.7);
        const velocity = clampVector((last.x - first.x) / frames, (last.y - first.y) / frames, FLING_MAX);
        node.vx = velocity.x * FLING_GAIN;
        node.vy = velocity.y * FLING_GAIN;
        reheat(sim, 0.25);
      }
    }
    kick();
  };

  // Keyboard access: a visually hidden list of real issue links. Focusing
  // one lights its node and brings it into view; Enter opens it.
  const linkList = useMemo(
    () => (
      <ul className="sr-only">
        {model.nodes.map((node) => (
          <li key={node.issue.id}>
            <AppLink
              href={paths.issueDetail(node.issue.id)}
              newTabTitle={node.issue.identifier}
              data-graph-node={node.issue.id}
              onFocus={() => setFocusedId(node.issue.id)}
              onBlur={() => setFocusedId(null)}
            >
              {`${node.issue.identifier}: ${node.issue.title}`}
            </AppLink>
          </li>
        ))}
      </ul>
    ),
    [model.nodes, paths],
  );
  useEffect(() => {
    if (!focusedId) return;
    const position = simRef.current?.byId.get(focusedId);
    const { width, height } = sizeRef.current;
    if (!position) return;
    const current = viewRef.current;
    const sx = current.x + position.x * current.zoom;
    const sy = current.y + position.y * current.zoom;
    if (sx < 40 || sy < 40 || sx > width - 40 || sy > height - 40) {
      viewTouched.current = true;
      applyView({ ...current, x: width / 2 - position.x * current.zoom, y: height / 2 - position.y * current.zoom });
    }
  }, [applyView, focusedId]);

  if (empty) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-2 text-center text-muted-foreground">
        <Network className="size-9 text-faint-foreground" />
        <p className="text-body">{t(($) => $.graph.empty)}</p>
      </div>
    );
  }

  const fromPanel = (event: { currentTarget: HTMLElement; target: EventTarget }) =>
    // The settings popover is portalled out of the canvas, but React still
    // bubbles its events here.
    !event.currentTarget.contains(event.target as Node) ||
    Boolean((event.target as HTMLElement).closest("button, a, input, [data-graph-panel]"));

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2 border-b px-4 py-2 text-caption text-muted-foreground">
        <span className="font-medium text-foreground">{t(($) => $.graph.legend)}</span>
        {(["explicit", "stage", "parent"] as const).map((kind) => (
          <span key={kind} className="flex items-center gap-2">
            <LegendLine kind={kind} />
            {t(($) => $.graph[kind])}
          </span>
        ))}
        <span className="ml-auto tabular-nums">
          {t(($) => $.graph.counts, { nodes: model.nodes.length, links: model.edges.length })}
        </span>
      </div>
      {model.cyclicNodeIds.size > 0 && (
        <div
          role="status"
          className="flex items-center gap-2 border-b border-warning/30 bg-warning/10 px-4 py-2 text-caption text-foreground"
        >
          <AlertTriangle className="size-3.5 text-warning" />
          {t(($) => $.graph.cycle_warning, { count: model.cyclicNodeIds.size })}
        </div>
      )}
      {model.edges.length === 0 && (
        <div className="border-b px-4 py-2 text-caption text-muted-foreground">
          {t(($) => $.graph.no_relationships)}
        </div>
      )}
      <div
        ref={viewportRef}
        className={cn(
          "relative min-h-0 flex-1 overflow-hidden bg-muted/15 select-none",
          draggedId || panning ? "cursor-grabbing" : hoveredId ? "cursor-pointer" : "cursor-grab",
        )}
        aria-label={t(($) => $.graph.canvas_label)}
        style={{
          touchAction: "none",
          backgroundImage:
            "radial-gradient(circle, color-mix(in srgb, var(--color-muted-foreground) 22%, transparent) 1px, transparent 1px)",
          backgroundSize: `${22 * view.zoom}px ${22 * view.zoom}px`,
          backgroundPosition: `${view.x}px ${view.y}px`,
        }}
        onWheel={(event) => {
          if (!event.currentTarget.contains(event.target as Node)) return;
          const rect = event.currentTarget.getBoundingClientRect();
          zoomAround(
            { x: event.clientX - rect.left, y: event.clientY - rect.top },
            viewRef.current.zoom * Math.exp(-event.deltaY * 0.0015),
          );
        }}
        onPointerDown={(event) => {
          if (fromPanel(event)) return;
          const hit = nodeAt(event.clientX, event.clientY);
          if (hit && (event.button === 0 || event.button === 1)) {
            const world = toWorld(event.clientX, event.clientY);
            nodeDrag.current = {
              id: hit.id,
              x: event.clientX,
              y: event.clientY,
              offsetX: world.x - hit.x,
              offsetY: world.y - hit.y,
              moved: false,
              button: event.button,
              draggable: event.button === 0 && !event.ctrlKey && !event.metaKey,
              samples: [{ ...world, t: performance.now() }],
            };
            event.currentTarget.setPointerCapture(event.pointerId);
            if (!nodeDrag.current.draggable) return;
            if (chronological) {
              canvasDrag.current = { x: event.clientX, y: event.clientY, panX: viewRef.current.x, panY: viewRef.current.y };
              return;
            }
            setDraggedId(hit.id);
            // Grabbing pins the node where it is and warms the field at once,
            // so the neighbourhood is already live on the first move.
            const sim = simRef.current!;
            hit.fx = hit.x;
            hit.fy = hit.y;
            if (!prefersReducedMotion()) {
              sim.alphaTarget = DRAG_ALPHA_TARGET;
              reheat(sim, DRAG_ALPHA_TARGET);
              kick();
            }
            return;
          }
          if (event.button !== 0) return;
          canvasDrag.current = { x: event.clientX, y: event.clientY, panX: viewRef.current.x, panY: viewRef.current.y };
          setPanning(true);
          event.currentTarget.setPointerCapture(event.pointerId);
        }}
        onPointerMove={(event) => {
          const active = nodeDrag.current;
          if (active) {
            if (!active.draggable) return;
            if (!active.moved && Math.hypot(event.clientX - active.x, event.clientY - active.y) < GRAPH_DRAG_THRESHOLD) return;
            active.moved = true;
          }
          if (active && !chronological) {
            const sim = simRef.current;
            const current = sim?.byId.get(active.id);
            if (!sim || !current) return;
            viewTouched.current = true;
            const world = toWorld(event.clientX, event.clientY);
            const now = performance.now();
            active.samples.push({ ...world, t: now });
            while (active.samples.length > 2 && now - active.samples[0]!.t > 120) active.samples.shift();
            current.fx = world.x - active.offsetX;
            current.fy = world.y - active.offsetY;
            if (prefersReducedMotion()) {
              current.x = current.fx;
              current.y = current.fy;
              requestDraw();
              return;
            }
            sim.alphaTarget = DRAG_ALPHA_TARGET;
            reheat(sim, DRAG_ALPHA_TARGET);
            kick();
            return;
          }
          const pan = canvasDrag.current;
          if (pan) {
            setPanning(true);
            viewTouched.current = true;
            applyView({
              ...viewRef.current,
              x: pan.panX + event.clientX - pan.x,
              y: pan.panY + event.clientY - pan.y,
            });
            return;
          }
          if (fromPanel(event)) return;
          const hit = nodeAt(event.clientX, event.clientY);
          const id = hit?.id ?? null;
          if (id !== hoveredId) setHoveredId(id);
        }}
        onPointerUp={(event) => {
          canvasDrag.current = null;
          setPanning(false);
          const active = nodeDrag.current;
          if (active) {
            if (!active.moved && event.button === active.button) {
              endDrag(false);
              openIssue(active.id, event);
              return;
            }
            endDrag(true);
            return;
          }
        }}
        onPointerCancel={() => {
          if (nodeDrag.current) endDrag(false);
          canvasDrag.current = null;
          setPanning(false);
        }}
        onPointerLeave={() => {
          if (!nodeDrag.current) setHoveredId(null);
        }}
        onContextMenu={(event) => {
          if (nodeDrag.current) event.preventDefault();
        }}
      >
        <canvas ref={canvasRef} className="absolute inset-0" aria-hidden="true" />
        {linkList}
        <div
          data-graph-panel
          className="absolute right-3 top-3 z-20 flex items-center gap-1 rounded-lg border bg-surface-raised/95 p-1 shadow-sm"
        >
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.graph.zoom_out)}
            disabled={view.zoom <= MIN_ZOOM}
            onClick={() => zoomAtCenter(view.zoom / 1.25)}
          >
            <Minus className="size-4" />
          </Button>
          <span className="w-11 text-center text-caption tabular-nums">
            {Math.round(view.zoom * 100)}%
          </span>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.graph.zoom_in)}
            disabled={view.zoom >= MAX_ZOOM}
            onClick={() => zoomAtCenter(view.zoom * 1.25)}
          >
            <Plus className="size-4" />
          </Button>
          <Button
            size="icon-sm"
            variant="ghost"
            aria-label={t(($) => $.graph.reset)}
            onClick={() => {
              viewTouched.current = false;
              fit();
            }}
          >
            <LocateFixed className="size-4" />
          </Button>
          <Popover>
            <PopoverTrigger
              render={<Button size="icon-sm" variant="ghost" aria-label={t(($) => $.graph.settings)} />}
            >
              <SlidersHorizontal className="size-4" />
            </PopoverTrigger>
            <PopoverContent align="end" className="max-h-[min(36rem,80vh)] w-72 overflow-y-auto p-0">
              <SettingsSection title={t(($) => $.graph.filters)}>
                <div className="relative">
                  <Search className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={settings.search}
                    onChange={(event) => update({ search: event.target.value })}
                    placeholder={t(($) => $.graph.search_placeholder)}
                    aria-label={t(($) => $.graph.search_placeholder)}
                    className="h-8 pl-7"
                  />
                </div>
                <ToggleRow
                  label={t(($) => $.graph.show_completed)}
                  checked={settings.showCompleted}
                  onChange={(value) => update({ showCompleted: value })}
                />
                <ToggleRow
                  label={t(($) => $.graph.show_orphans)}
                  checked={settings.showOrphans}
                  onChange={(value) => update({ showOrphans: value })}
                />
              </SettingsSection>
              <SettingsSection title={t(($) => $.graph.display)}>
                <ToggleRow
                  label={t(($) => $.graph.arrows)}
                  checked={settings.arrows}
                  onChange={(value) => update({ arrows: value })}
                />
                <SliderRow
                  label={t(($) => $.graph.label_zoom)}
                  value={settings.labelZoom}
                  range={DISPLAY_RANGES.labelZoom}
                  display={settings.labelZoom > 2 ? t(($) => $.graph.label_hover_only) : `${Math.round(settings.labelZoom * 100)}%`}
                  onChange={(value) => update({ labelZoom: value })}
                />
                <SliderRow
                  label={t(($) => $.graph.node_size)}
                  value={settings.nodeSize}
                  range={DISPLAY_RANGES.nodeSize}
                  display={`${settings.nodeSize.toFixed(1)}×`}
                  onChange={(value) => update({ nodeSize: value })}
                />
                <SliderRow
                  label={t(($) => $.graph.link_width)}
                  value={settings.linkWidth}
                  range={DISPLAY_RANGES.linkWidth}
                  display={`${settings.linkWidth.toFixed(1)}×`}
                  onChange={(value) => update({ linkWidth: value })}
                />
              </SettingsSection>
              {!chronological && (
                <SettingsSection title={t(($) => $.graph.forces)}>
                  <SliderRow
                    label={t(($) => $.graph.center_force)}
                    value={settings.forces.center}
                    range={FORCE_RANGES.center}
                    onChange={(value) => updateForce("center", value)}
                  />
                  <SliderRow
                    label={t(($) => $.graph.repel_force)}
                    value={settings.forces.repel}
                    range={FORCE_RANGES.repel}
                    onChange={(value) => updateForce("repel", value)}
                  />
                  <SliderRow
                    label={t(($) => $.graph.link_force)}
                    value={settings.forces.link}
                    range={FORCE_RANGES.link}
                    onChange={(value) => updateForce("link", value)}
                  />
                  <SliderRow
                    label={t(($) => $.graph.link_distance)}
                    value={settings.forces.distance}
                    range={FORCE_RANGES.distance}
                    display={`${Math.round(settings.forces.distance)}`}
                    onChange={(value) => updateForce("distance", value)}
                  />
                </SettingsSection>
              )}
              <div className="border-t px-3 py-2">
                <Button
                  size="sm"
                  variant="ghost"
                  className="w-full"
                  onClick={() => setSettings({ ...normalizeGraphSettings(DEFAULT_GRAPH_SETTINGS), search: settings.search })}
                >
                  {t(($) => $.graph.restore_defaults)}
                </Button>
              </div>
            </PopoverContent>
          </Popover>
        </div>
        <div className="pointer-events-none absolute bottom-3 left-3 z-20 rounded-md bg-surface-raised/85 px-2 py-1 text-caption text-muted-foreground">
          {chronological ? t(($) => $.graph.chronological_hint) : t(($) => $.graph.drag_hint)}
        </div>
        {model.nodes.length === 0 && (
          <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-body text-muted-foreground">
            {t(($) => $.graph.no_matches)}
          </div>
        )}
      </div>
    </div>
  );
}
