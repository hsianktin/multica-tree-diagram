"use client";

import { Fragment, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { PropositionTree } from "@multica/core/api/schemas";
import { buildIssueStatusCatalog, type IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { Button } from "@multica/ui/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuTrigger } from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { ArrowRight, Ban, ChevronDown, ChevronsDownUp, Clock3, Cpu, HelpCircle, Eye, GitBranchPlus, Link2, LocateFixed, Maximize, Minus, Pause, Plus, SlidersHorizontal, Target } from "lucide-react";
import { useT } from "../../i18n";
import { useAgentWaitLabel } from "../../common/agent-waiting-events";
import { PropositionIssues } from "./proposition-issues";
import { CoordinationOverlay, managerCircle, moveCoordination, type TreeCoordination } from "./proposition-coordination";
import { GRAPH_DRAG_THRESHOLD, zoomGraphAround, type GraphView } from "./issue-graph-viewport";
import { applyPropositionPositions, branchPath, branchRelations, buildNodeStates, buildNodeWaits, buildNodeWork, buildPropositionGraphModel, circleClearanceScale, clusterOutlines, CLUSTER_OUTLINE_WIDTH, dependencyEdges, frontierTargets, propositionSprings, groupNodeIssues, singleNodeIssue, type CardPosition, type Circle, type PropositionLayoutCache } from "./proposition-graph-model";
import {
  buildFrontHud,
  buildFrontOverlay,
  ENVELOPE_GAP,
  envelopePath,
  FRONT_FILTERS,
  HUD_SEGMENTS,
  minutesSince,
  MUTED_OPACITY,
  nextFrontId,
  nodeProgress,
  type FrontFilter,
} from "./proposition-front-model";

import { SliderRow } from "./graph-setting-controls";
import { loadGraphSettings, saveGraphSettings, DEFAULT_GRAPH_SETTINGS } from "./issue-graph-settings";
import { createSimulation, FORCE_RANGES, isActive, reheat, settle, tick, type GraphForces } from "./issue-graph-physics";

const statusColors = {
  pending: "bg-muted-foreground",
  running: "bg-info",
  proved: "bg-success",
  refuted: "bg-destructive",
  stale: "bg-warning",
  pruned: "bg-muted border-muted-foreground",
} as const;

// Open nodes nobody is working on. Blue means active work. The glyph carries
// the state where the colors are hard to tell apart.
const waitingStates = {
  resource_waiting: { fill: "bg-state-resource", text: "text-state-resource", Icon: Clock3 },
  queued: { fill: "bg-muted-foreground", text: "text-muted-foreground", Icon: Clock3 },
  unknown: { fill: "bg-muted-foreground", text: "text-muted-foreground", Icon: HelpCircle },
  idle: { fill: "bg-state-idle", text: "text-state-idle", Icon: Pause },
  review: { fill: "bg-state-review", text: "text-state-review", Icon: Eye },
  blocked: { fill: "bg-state-blocked", text: "text-state-blocked", Icon: Ban },
} as const;
type WaitingState = keyof typeof waitingStates;

function isWaiting(state: string): state is WaitingState {
  return Object.hasOwn(waitingStates, state);
}

function WaitingGlyph({ state, className }: { state: WaitingState; className: string }) {
  const { Icon } = waitingStates[state];
  return <Icon aria-hidden data-waiting-glyph={state} strokeWidth={2.5} className={cn("text-background", className)} />;
}

const defaultStatuses = buildIssueStatusCatalog(undefined);
const MIN_ZOOM = 0.06;
const MAX_ZOOM = 3;

/** Duration of the pan that centers a node picked from the Front HUD. */
const FOCUS_PAN_MS = 420;
/** Space kept clear between the HUD's top edge and the area the canvas fits into. */
const HUD_CLEARANCE = 12;

function prefersReducedMotion() {
  return typeof window !== "undefined" && typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

function clampZoom(value: number, minimum: number) {
  return Math.min(MAX_ZOOM, Math.max(minimum, value));
}

/** Re-render every 30 s while live cards show how long ago they were active. */
function useMinuteClock(enabled: boolean) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!enabled) return;
    setNow(Date.now());
    const timer = setInterval(() => setNow(Date.now()), 30_000);
    return () => clearInterval(timer);
  }, [enabled]);
  return now;
}

interface CanvasGesture {
  card?: CardPosition & { id: string };
  pointerId: number;
  x: number;
  y: number;
  origin: GraphView;
  moved: boolean;
}

type TouchPoint = { x: number; y: number };

function midpoint(a: TouchPoint, b: TouchPoint): TouchPoint {
  return { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
}

function distance(a: TouchPoint, b: TouchPoint) {
  return Math.hypot(a.x - b.x, a.y - b.y);
}

export interface PropositionGraphProps {
  tree: PropositionTree;
  projectId?: string;
  statuses?: IssueStatusCatalog;
  nodeWork?: ReturnType<typeof buildNodeWork>;
  stateUnavailable?: boolean;
  agentNames?: ReadonlyMap<string, string>;
  selectedId: string | null;
  focusId?: string | null;
  focusRequest?: number;
  canvasVisible?: boolean;
  onSelectNode: (id: string) => void;
  /**
   * Called when a Front marker or the step button targets a node. Unlike a
   * card click it fires on every activation, including the selected node, so
   * the host can reopen that node's conversation.
   */
  onFocusNode?: (id: string) => void;
  onOpenReference?: (id: string) => void;
  onBranch?: (id: string) => void;
  onAddRoot?: () => void;
  /** Draw exchanges between conversations over the tree. The Front controls step aside. */
  coordination?: TreeCoordination;
}

/** Room above a fitted graph for the name of its topmost cluster, in px. */
const CLUSTER_NAME_HEIGHT = 36;
const RESEARCH_DEFAULTS_KEY = "multica.researchGraph.defaults.v1";
const RESEARCH_FACTORY_SETTINGS = {
  ...DEFAULT_GRAPH_SETTINGS,
  forces: { center: 0.005, repel: 3200, link: 0.05, distance: 40, dependency: 440, cluster: 0.1 },
};

export function PropositionGraphView(props: PropositionGraphProps) {
  const projectId = props.projectId ?? props.tree.nodes[0]?.project_id;
  return <ProjectPropositionGraph key={projectId} {...props} projectId={projectId} />;
}

function ProjectPropositionGraph({ tree, projectId, statuses = defaultStatuses, nodeWork, stateUnavailable, agentNames, selectedId, focusId, focusRequest = 0, canvasVisible = true, onSelectNode, onFocusNode, onOpenReference, onBranch, onAddRoot, coordination }: PropositionGraphProps) {
  const { t } = useT("projects");
  const { t: graphT } = useT("issues");
  const referenceArrow = useId();
  const childArrow = useId();
  const proofArrow = useId();
  const [keyboardNode, setKeyboardNode] = useState<string | null>(null);
  const [collapseConverged, setCollapseConverged] = useState(false);
  const [filter, setFilter] = useState<FrontFilter>("all");
  const viewport = useRef<HTMLDivElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const zoomLabel = useRef<HTMLSpanElement>(null);
  const hud = useRef<HTMLDivElement>(null);
  const markerStrip = useRef<HTMLDivElement>(null);
  const focusAnimation = useRef<number | null>(null);
  const centeredFocus = useRef<string | null>(null);
  const view = useRef<GraphView>({ x: 0, y: 0, zoom: 1 });
  const minZoom = useRef(MIN_ZOOM);
  const framing = useRef<"fit" | "manual">("fit");
  const legend = useRef<HTMLDivElement>(null);
  const pan = useRef<CanvasGesture | null>(null);
  const touches = useRef(new Map<number, TouchPoint>());
  const touchStart = useRef<TouchPoint | null>(null);
  const legendId = useId();
  const legendKey = projectId ? `multica.researchGraph.legend.v2.${projectId}` : null;
  const [legendPreference, setLegendPreference] = useState<string | null>(() => {
    try {
      return legendKey && window.localStorage.getItem(legendKey);
    } catch {
      return null;
    }
  });
  const [wide, setWide] = useState(false);
  const legendSize = wide ? "wide" : "narrow";
  // A manual choice applies to the canvas size where it was made. The other
  // size keeps its automatic default when a conversation pane is opened.
  const legendOpen = legendPreference === `${legendSize}:open` ||
    (wide && legendPreference !== `${legendSize}:closed`);
  const toggleLegend = () => {
    const preference = `${legendSize}:${legendOpen ? "closed" : "open"}`;
    setLegendPreference(preference);
    try {
      if (legendKey) window.localStorage.setItem(legendKey, preference);
    } catch {
      // The control still works when browser storage is disabled.
    }
  };
  const storageKey = projectId ? `multica.researchGraph.settings.v1.${projectId}` : null;
  const [forces, setForces] = useState(() => {
    const defaults = loadGraphSettings(RESEARCH_DEFAULTS_KEY, RESEARCH_FACTORY_SETTINGS);
    return storageKey ? loadGraphSettings(storageKey, defaults).forces : defaults.forces;
  });
  const updateForces = (next: GraphForces) => {
    setForces(next);
    if (storageKey) saveGraphSettings({ ...DEFAULT_GRAPH_SETTINGS, forces: next }, storageKey);
  };
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [hoveredId, setHoveredId] = useState<string | null>(null);
  // Runs again whenever the view or the layout moves under an open card.
  const placeCard = useRef(() => {});
  const referenceNode = keyboardNode ?? selectedId;
  const edgeFocus = hoveredId ?? referenceNode;
  const [positions, setPositions] = useState(() => new Map<string, CardPosition>());
  const dragSimulation = useRef<{ move: (card: CardPosition & { id: string }) => void; release: () => void } | null>(null);
  const suppressClick = useRef(false);
  const nodeStates = useMemo(() => buildNodeStates(tree), [tree]);
  const nodeWaits = useMemo(() => buildNodeWaits(tree), [tree]);
  const waitReason = useAgentWaitLabel();
  const { t: chatT } = useT("chat");
  const waitingLabels: Record<WaitingState, string> = {
    resource_waiting: chatT(($) => $.resource_wait.title),
    queued: chatT(($) => $.resource_wait.queued),
    unknown: chatT(($) => $.resource_wait.unknown),
    idle: t(($) => $.tree.conversation.idle),
    review: graphT(($) => $.status.in_review),
    blocked: graphT(($) => $.status.blocked),
  };
  const execution = useMemo(() => nodeWork ?? buildNodeWork(tree, statuses.categoryOf), [nodeWork, tree, statuses]);
  const issues = useMemo(() => groupNodeIssues(tree, statuses.categoryOf), [tree, statuses]);
  const layoutCache = useRef<PropositionLayoutCache>({});
  const automaticModel = useMemo(() => buildPropositionGraphModel(tree, collapseConverged, execution, layoutCache.current), [tree, collapseConverged, execution]);
  const model = useMemo(() => applyPropositionPositions(automaticModel, positions), [automaticModel, positions]);
  const initializedLayout = useRef(false);
  const manuallyDragged = useRef(false);
  const topology = layoutCache.current.key;
  const activeForceFrame = useRef<number | null>(null);
  const livePositions = useRef<ReadonlyMap<string, Circle> | null>(null);
  // The last positions the layout came to rest at, readable before React renders them.
  const restPositions = useRef<ReadonlyMap<string, Circle> | null>(null);
  const stopLayout = () => {
    if (activeForceFrame.current !== null) cancelAnimationFrame(activeForceFrame.current);
    activeForceFrame.current = null;
    layer.current?.removeAttribute("data-simulating");
    if (livePositions.current) {
      restPositions.current = livePositions.current;
      setPositions(new Map(livePositions.current));
      livePositions.current = null;
    }
  };
  const forceInputs = useRef({ automaticModel, tree, positions });
  forceInputs.current = { automaticModel, tree, positions };
  useLayoutEffect(() => {
    if (livePositions.current) return;
    layer.current?.querySelectorAll<HTMLElement>("[data-proposition-container], [data-front-label], [data-cluster-name]").forEach((element) => {
      element.style.transform = "";
    });
    layer.current?.querySelectorAll<SVGElement>("[data-front-anchor]").forEach((element) => element.removeAttribute("transform"));
  }, [positions]);
  useEffect(() => {
    if (!canvasVisible) return;
    const restartingLayout = !initializedLayout.current;
    initializedLayout.current = true;
    const { automaticModel, tree, positions } = forceInputs.current;
    if (!automaticModel.nodes.length) return;
    const { width, height, nodes, edges, clusters } = automaticModel;
    const cx = width / 2, cy = height / 2;
    const frontier = frontierTargets(nodes.map(({ item }) => item.id), new Set(tree.front_node_ids), clusters);
    const previousPositions = livePositions.current ?? positions;
    // A topology or force edit without drag history must converge to the same
    // coordinates as opening that graph directly with the same settings.
    const sim = createSimulation(nodes.map(({ item, x, y, radius }) => {
      const previous = manuallyDragged.current ? previousPositions.get(item.id) : undefined;
      return {
        id: item.id, radius,
        x: (previous?.x ?? x) + radius - cx,
        y: (previous?.y ?? y) + radius - cy,
        radialTarget: frontier.get(item.id),
        group: clusters.get(item.id),
      };
    }));
    const springs = propositionSprings(edges.map(({ from, to }) => ({ source: from.item.id, target: to.item.id })),
      dependencyEdges(tree, new Set(nodes.map(({ item }) => item.id))));
    let transition = manuallyDragged.current || restartingLayout ? 1 : 0;
    const publish = () => {
      const active = isActive(sim);
      const scale = active ? 1 : circleClearanceScale(sim.nodes, 4);
      transition = active ? Math.min(1, transition + 1 / 12) : 1;
      const next = new Map(sim.nodes.map(({ id, x, y, radius }) => {
        const position = { radius, x: x * scale + cx - radius, y: y * scale + cy - radius };
        const previous = previousPositions.get(id);
        if (transition < 1 && previous) {
          return [id, { radius, x: previous.x + (position.x - previous.x) * transition,
            y: previous.y + (position.y - previous.y) * transition }] as const;
        }
        return [id, position] as const;
      }));
      if (!active) {
        for (const node of sim.nodes) { node.x *= scale; node.y *= scale; }
        livePositions.current = null;
        restPositions.current = next;
        layer.current?.removeAttribute("data-simulating");
        setPositions(next);
        return;
      }
      livePositions.current = next;
      layer.current?.setAttribute("data-simulating", "");
      const surface = layer.current;
      if (!surface) return;
      // Paint only geometry while the simulation runs. The existing React
      // node details and HUD remain interactive without rebuilding each frame.
      surface.querySelectorAll<HTMLElement>("[data-proposition-container]").forEach((element) => {
        const id = element.dataset.propositionContainer!;
        const to = next.get(id);
        if (to) element.style.transform = `translate(${to.x - parseFloat(element.style.left)}px, ${to.y - parseFloat(element.style.top)}px)`;
      });
      surface.querySelectorAll<SVGPathElement>("[data-edge-source][data-edge-target]").forEach((element) => {
        const from = next.get(element.dataset.edgeSource!);
        const to = next.get(element.dataset.edgeTarget!);
        if (from && to) element.setAttribute("d", branchPath(from, to,
          element.dataset.edgeKind === "reference" ? 36 : element.dataset.edgeKind === "proof" ? -36 : 0));
      });
      moveCoordination(surface, next);
      for (const outline of clusterOutlines(next, clusters)) {
        const id = CSS.escape(outline.id);
        surface.querySelector(`[data-cluster-outline="${id}"]`)?.setAttribute("d", outline.path);
        const name = surface.querySelector<HTMLElement>(`[data-cluster-name="${id}"]`);
        if (name) name.style.transform = `translate(${outline.x - parseFloat(name.style.left)}px, ${outline.y - parseFloat(name.style.top)}px)`;
      }
      const anchors: Circle[] = [];
      surface.querySelectorAll<SVGGElement>("[data-front-anchor]").forEach((element) => {
        const id = element.dataset.frontAnchor!;
        const anchor = element.querySelector("circle");
        const to = next.get(id);
        if (!anchor || !to) return;
        element.setAttribute("transform", `translate(${to.x + 2 * to.radius + ENVELOPE_GAP - Number(anchor.getAttribute("cx"))},${to.y + to.radius - Number(anchor.getAttribute("cy"))})`);
        anchors.push({ x: to.x + 2 * to.radius + ENVELOPE_GAP, y: to.y + to.radius, radius: to.radius });
      });
      anchors.sort((a, b) => a.y - b.y || a.x - b.x);
      surface.querySelectorAll<SVGPathElement>("[data-front-envelope-path]").forEach((element) =>
        element.setAttribute("d", envelopePath(anchors)));
      const label = surface.querySelector<HTMLElement>("[data-front-label]");
      if (label && anchors[0]) label.style.transform = `translate(${anchors[0].x - 12 - parseFloat(label.style.left)}px,${anchors[0].y - anchors[0].radius - 24 - parseFloat(label.style.top)}px)`;
      placeCard.current();
    };
    if (!restartingLayout) framing.current = "manual";
    const advance = () => {
      for (let step = 0; step < 3 && isActive(sim); step += 1) tick(sim, springs, forces);
      publish();
      activeForceFrame.current = isActive(sim) ? requestAnimationFrame(advance) : null;
    };
    const kick = () => {
      if (activeForceFrame.current === null) {
        layer.current?.setAttribute("data-simulating", "");
        activeForceFrame.current = requestAnimationFrame(advance);
      }
    };
    const reducedMotion = prefersReducedMotion();
    const release = () => {
      for (const node of sim.nodes) { node.fx = null; node.fy = null; }
      sim.alphaTarget = 0;
      reheat(sim, 0.3);
      if (reducedMotion) { settle(sim, springs, forces); publish(); }
      else kick();
    };
    dragSimulation.current = {
      move(card) {
        const node = sim.byId.get(card.id);
        if (!node) return;
        manuallyDragged.current = true;
        if (transition < 1) {
          for (const member of sim.nodes) {
            const displayed = livePositions.current?.get(member.id);
            if (!displayed) continue;
            member.x = displayed.x + member.radius - cx;
            member.y = displayed.y + member.radius - cy;
          }
          transition = 1;
        }
        node.fx = node.x = card.x + node.radius - cx;
        node.fy = node.y = card.y + node.radius - cy;
        sim.alphaTarget = 0.3;
        reheat(sim, 0.3);
        if (reducedMotion) publish();
        else kick();
      },
      release,
    };
    reheat(sim);
    if (reducedMotion) { settle(sim, springs, forces); publish(); }
    else kick();
    return () => {
      if (activeForceFrame.current !== null) cancelAnimationFrame(activeForceFrame.current);
      activeForceFrame.current = null;
      dragSimulation.current = null;
      layer.current?.removeAttribute("data-simulating");
    };
  }, [forces, canvasVisible, topology]);
  const referenceGroups = useMemo(() => {
    const nodes = new Map(tree.nodes.map((node) => [node.id, node]));
    const outgoing: PropositionTree["nodes"] = [];
    const incoming: PropositionTree["nodes"] = [];
    const edges = [];
    for (const reference of tree.references ?? []) {
      const source = nodes.get(reference.source_node_id);
      const target = nodes.get(reference.target_node_id);
      if (!source || !target) continue;
      if (source.id === referenceNode) outgoing.push(target);
      else if (target.id === referenceNode) incoming.push(source);
      edges.push({ source, target });
    }
    return { edges, outgoing, incoming };
  }, [tree.nodes, tree.references, referenceNode]);
  const referencePaths = useMemo(() => {
    const cards = new Map(model.nodes.map((card) => [card.item.id, card]));
    return referenceGroups.edges.flatMap(({ source, target }) => {
      // The edge points from the cited input to the node that uses it.
      const from = cards.get(target.id);
      const to = cards.get(source.id);
      return from && to ? [{ source, target, from, to }] : [];
    });
  }, [model.nodes, referenceGroups]);
  const proofPaths = useMemo(() => {
    const cards = new Map(model.nodes.map((card) => [card.item.id, card]));
    return Object.entries(tree.proofs ?? {}).flatMap(([id, proof]) => {
      const result = cards.get(id);
      if (!result) return [];
      const premises = new Set(proof.input.arguments.flatMap((argument) => argument.premise_ids));
      return [...premises].flatMap((premiseId) => {
        const premise = cards.get(premiseId);
        return premise ? [{ premise, result }] : [];
      });
    });
  }, [model.nodes, tree.proofs]);
  const outlines = useMemo(() => {
    const titles = new Map(tree.nodes.map(({ id, title }) => [id, title]));
    return clusterOutlines(model.nodes.map((node) => [node.item.id, node]), model.clusters)
      .map((outline) => ({ ...outline, title: titles.get(outline.id) }));
  }, [model, tree.nodes]);
  const front = useMemo(() => buildFrontOverlay(tree, model.nodes, filter), [tree, model.nodes, filter]);
  const hudModel = useMemo(() => buildFrontHud(tree, execution), [tree, execution]);
  const now = useMinuteClock(front.frontIds.size > 0 || hudModel.markers.length > 0);
  const workers = useMemo(() => {
    const byNode = new Map<string, Map<string, string>>();
    for (const run of tree.live_runs ?? tree.front) {
      if (!run.agent_id || (run.expires_at && Date.parse(run.expires_at) <= now)) continue;
      const name = agentNames?.get(run.agent_id) ?? graphT(($) => $.agent_live.fallback_name);
      const agents = byNode.get(run.node_id) ?? new Map<string, string>();
      if (agents.has(run.agent_id) && run.run_status !== "running") continue;
      let state: string;
      switch (run.run_status) {
        case "running": state = graphT(($) => $.execution_log.status_running); break;
        case "dispatched": state = graphT(($) => $.execution_log.status_dispatched); break;
        case "waiting_local_directory": state = graphT(($) => $.execution_log.status_waiting_local_directory); break;
        case "queued": state = graphT(($) => $.execution_log.status_queued); break;
        case "deferred": state = graphT(($) => $.execution_log.status_scheduled); break;
        default: continue;
      }
      agents.set(run.agent_id, `${name} · ${state}`);
      byNode.set(run.node_id, agents);
    }
    return new Map(Array.from(byNode, ([id, agents]) => [id, [...agents.values()].join(" / ")]));
  }, [tree.live_runs, tree.front, agentNames, graphT, now]);
  const filterCounts: Record<FrontFilter, number | null> = {
    all: null,
    front: front.frontIds.size,
    critical: front.criticalIds.size,
    stale: front.staleIds.size,
  };
  const isMuted = (id: string) => front.highlighted !== null && !front.highlighted.has(id);
  const activeLabel = (iso: string | null | undefined) => {
    const minutes = minutesSince(iso, now);
    if (minutes === null) return null;
    if (minutes < 1) return t(($) => $.tree.front.just_now);
    if (minutes < 60) return t(($) => $.tree.front.minutes_ago, { count: minutes });
    return t(($) => $.tree.front.hours_ago, { count: Math.floor(minutes / 60) });
  };
  const waitLabel = (tag: string) => {
    if (!tag) return t(($) => $.tree.front.wait.reasoning);
    if (tag === "queue_key") return t(($) => $.tree.front.wait.queue_key);
    return tag;
  };

  const zoomSettle = useRef<ReturnType<typeof setTimeout> | null>(null);
  const wheelRect = useRef<DOMRect | null>(null);
  useEffect(() => () => {
    if (zoomSettle.current !== null) clearTimeout(zoomSettle.current);
  }, []);
  const applyView = useCallback((next: GraphView, deferZoomLabel = false) => {
    const zoomChanged = view.current.zoom !== next.zoom;
    view.current = next;
    const updateZoomLabel = () => {
      const label = zoomLabel.current;
      if (!label) return;
      const text = `${Math.round(view.current.zoom * 100)}%`;
      if (label.textContent !== text) label.textContent = text;
    };
    if (layer.current) {
      // Let the browser choose its compositing strategy. Forcing a layer for
      // the compact circular layout adds software compositing work during zoom.
      if (zoomChanged) {
        const element = layer.current;
        if (zoomSettle.current === null) {
          // SVG dash animation repaints the entire edge field on every frame.
          // Preserve the visible Front markers but pause their decorative motion
          // while the viewport is being scaled.
          if (element.querySelector(".animate-front-envelope, .animate-front-anchor, .animate-nav-progress-sweep, [class*='animate-ping']")) {
            element.setAttribute("data-zooming", "");
          }
        } else clearTimeout(zoomSettle.current);
        zoomSettle.current = setTimeout(() => {
          element.removeAttribute("data-zooming");
          wheelRect.current = null;
          zoomSettle.current = null;
          updateZoomLabel();
          placeCard.current();
          const titleScale = String(Math.min(2.4, Math.max(1, 0.85 / view.current.zoom)));
          if (element.style.getPropertyValue("--title-scale") !== titleScale) {
            element.style.setProperty("--title-scale", titleScale);
          }
        }, 150);
        const titleScale = String(Math.min(2.4, Math.max(1, 0.85 / next.zoom)));
        // A wheel stream only needs compositor transforms. Updating the
        // inherited custom property on every step invalidates the detail panels.
        if (!deferZoomLabel && element.style.getPropertyValue("--title-scale") !== titleScale) {
          element.style.setProperty("--title-scale", titleScale);
        }
      }
      layer.current.style.transform = `translate(${next.x}px, ${next.y}px) scale(${next.zoom})`;
    }
    // Changing the text in the floating toolbar triggers a full document layout
    // in Chromium. Keep the canvas transform responsive during continuous input
    // and publish the exact percentage when that input settles. Discrete zoom
    // and reset actions still update the label immediately.
    if (!deferZoomLabel) {
      updateZoomLabel();
      placeCard.current();
    }
  }, []);

  const { width, height } = model;
  const hasCoordination = coordination !== undefined;
  // Height of the canvas left open above the Front HUD.
  const openHeight = useCallback(() => {
    const element = viewport.current;
    if (!element) return 0;
    const reserved = hud.current ? hud.current.offsetHeight + HUD_CLEARANCE * 2 : 0;
    return Math.max(element.clientHeight - reserved, element.clientHeight / 2);
  }, []);
  const frameTree = useCallback(() => {
    const element = viewport.current;
    wheelRect.current = null;
    if (!element || framing.current === "manual") return;
    const { clientWidth } = element;
    const bottom = openHeight();
    if (!clientWidth || !bottom) return;
    const key = legend.current;
    const top = Math.min(bottom / 3, key ? key.offsetTop + key.offsetHeight + (model.clusters.size ? CLUSTER_NAME_HEIGHT : 12) : 0);
    const available = bottom - top;
    // Dragging can move cards outside the automatic layout on any side.
    let left = 0, right = width, upper = 0, lower = height;
    if (model.nodes.length && framing.current === "fit") {
      left = Infinity; right = -Infinity; upper = Infinity; lower = -Infinity;
    }
    if (framing.current === "fit") {
      for (const node of model.nodes) {
        const { x, y } = livePositions.current?.get(node.item.id) ?? node;
        left = Math.min(left, x - ENVELOPE_GAP);
        upper = Math.min(upper, y - ENVELOPE_GAP);
        right = Math.max(right, x + 2 * node.radius + ENVELOPE_GAP);
        lower = Math.max(lower, y + 2 * node.radius + ENVELOPE_GAP);
      }
    }
    if (hasCoordination && upper < lower) {
      const manager = managerCircle(livePositions.current?.values() ?? model.nodes);
      upper = Math.min(upper, manager.y - ENVELOPE_GAP);
    }
    const frameWidth = right - left + ENVELOPE_GAP;
    const frameHeight = lower - upper;
    const fitZoom = Math.min(1, clientWidth / frameWidth, available / frameHeight);
    minZoom.current = Math.min(MIN_ZOOM, fitZoom);
    applyView({
      zoom: fitZoom,
      x: (clientWidth - frameWidth * fitZoom) / 2 - left * fitZoom,
      y: top + (available - frameHeight * fitZoom) / 2 - upper * fitZoom,
    });
  }, [applyView, hasCoordination, height, model.clusters, model.nodes, openHeight, positions.size, width]);

  // Keep a node's card inside the canvas: right of the node, else left of it,
  // else below or above it.
  const openCard = hoveredId ?? keyboardNode;
  placeCard.current = () => {
    const element = viewport.current;
    const card = openCard && element?.querySelector<HTMLElement>(`[data-node-card="${CSS.escape(openCard)}"]`);
    if (!element || !card) return;
    const { zoom } = view.current;
    const frame = element.getBoundingClientRect();
    const bottom = frame.top + openHeight();
    const box = card.getBoundingClientRect();
    const node = card.parentElement!.getBoundingClientRect();
    const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(value, high));
    let left = node.right;
    let top = clamp(node.top, frame.top, bottom - box.height);
    if (left + box.width > frame.right) {
      if (node.left - box.width >= frame.left) left = node.left - box.width;
      else {
        left = clamp(node.left, frame.left, frame.right - box.width);
        top = node.bottom + box.height <= bottom ? node.bottom : node.top - box.height;
      }
    }
    // The card lives in the scaled layer.
    card.style.left = `${(left - node.left) / zoom}px`;
    card.style.top = `${(top - node.top) / zoom}px`;
  };
  useLayoutEffect(() => placeCard.current(), [openCard]);

  const stopFocus = useCallback(() => {
    if (focusAnimation.current !== null) cancelAnimationFrame(focusAnimation.current);
    focusAnimation.current = null;
  }, []);
  useLayoutEffect(() => () => {
    // A remounted effect must replay its focus after the previous pan is cancelled.
    centeredFocus.current = null;
    stopFocus();
  }, [stopFocus]);

  // The card that stands for a node on screen: itself, or the nearest visible
  // ancestor when a collapsed converged branch hides it.
  const visibleCard = useCallback((id: string) => {
    const parentOf = new Map(tree.nodes.map((node) => [node.id, node.parent_node_id]));
    const placed = new Map(model.nodes.map((node) => [node.item.id, node]));
    const seen = new Set<string>();
    let current: string | null | undefined = id;
    while (current && !seen.has(current)) {
      const card = placed.get(current);
      if (card) return card;
      seen.add(current);
      current = parentOf.get(current);
    }
    return null;
  }, [tree.nodes, model.nodes]);

  /**
   * Pans, at the current zoom, so the node's card sits in the middle of the
   * open canvas above the HUD. The target is re-read on every frame, so a
   * panel that opens with the selection cannot leave the card off centre.
   * Reduced motion jumps straight there.
   */
  const centerOn = useCallback((id: string, zoom = view.current.zoom) => {
    const card = visibleCard(id);
    const element = viewport.current;
    if (!card || !element || pan.current || touches.current.size) return;
    stopFocus();
    framing.current = "manual";
    const target = (): GraphView => {
      const displayed = (livePositions.current ?? restPositions.current)?.get(card.item.id) ?? card;
      return {
        zoom,
        x: element.clientWidth / 2 - (displayed.x + card.radius) * zoom,
        y: openHeight() / 2 - (displayed.y + card.radius) * zoom,
      };
    };
    if (prefersReducedMotion()) {
      applyView(target());
      return;
    }
    const origin = view.current;
    const started = performance.now();
    const step = (time: number) => {
      const progress = Math.min(1, (time - started) / FOCUS_PAN_MS);
      const eased = 1 - (1 - progress) ** 3;
      const goal = target();
      applyView({
        zoom: origin.zoom + (goal.zoom - origin.zoom) * eased,
        x: origin.x + (goal.x - origin.x) * eased,
        y: origin.y + (goal.y - origin.y) * eased,
      });
      // Stay on the node until the layout rests; any gesture stops this.
      focusAnimation.current = progress < 1 || livePositions.current ? requestAnimationFrame(step) : null;
    };
    focusAnimation.current = requestAnimationFrame(step);
  }, [applyView, openHeight, stopFocus, visibleCard]);

  const focusFront = (id: string) => {
    (onFocusNode ?? onSelectNode)(id);
    centerOn(id);
    markerStrip.current?.querySelector<HTMLElement>(`[data-front-marker="${CSS.escape(id)}"]`)
      ?.scrollIntoView({ block: "nearest", inline: "nearest", behavior: prefersReducedMotion() ? "auto" : "smooth" });
  };

  useLayoutEffect(() => {
    const element = viewport.current;
    if (!element) return;
    const resize = () => {
      // A tablet in split view can have a very narrow canvas on a wide screen.
      setWide(element.clientWidth >= 640);
      frameTree();
    };
    resize();
    const observer = new ResizeObserver(resize);
    observer.observe(element);
    if (hud.current) observer.observe(hud.current);
    if (legend.current) observer.observe(legend.current);
    return () => observer.disconnect();
  }, [frameTree]);

  useLayoutEffect(() => {
    if (!focusId) centeredFocus.current = null;
    const focusKey = `${focusId}:${focusRequest}`;
    if (!canvasVisible || !focusId || centeredFocus.current === focusKey) return;
    const card = visibleCard(focusId);
    if (!card) return;
    if (card.item.id !== focusId) {
      setCollapseConverged(false);
      return;
    }
    centeredFocus.current = focusKey;
    const selected = viewport.current?.querySelector<HTMLButtonElement>("[data-proposition-id][aria-pressed=true]");
    // The route can land after the reader has started typing in the conversation.
    const typing = document.activeElement?.matches("textarea, input, [contenteditable=true]");
    if (!typing && selected?.dataset.propositionId === focusId) selected.focus({ preventScroll: true });
    centerOn(focusId, Math.max(view.current.zoom, 1));
  }, [canvasVisible, centerOn, focusId, focusRequest, visibleCard]);

  useLayoutEffect(() => {
    const element = viewport.current;
    if (!element) return;
    const wheel = (event: WheelEvent) => {
      if (event.target instanceof Element && event.target.closest("[data-graph-panel]")) return;
      event.preventDefault();
      if (pan.current) return;
      // The viewport is stationary throughout a wheel gesture. Reuse its
      // geometry to avoid forcing style/layout after scaling the SVG layer.
      const rect = wheelRect.current ?? element.getBoundingClientRect();
      wheelRect.current = rect;
      const point = { x: event.clientX - rect.left, y: event.clientY - rect.top };
      const delta = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? rect.height : 1);
      framing.current = "manual";
      stopFocus();
      const next = clampZoom(view.current.zoom * Math.exp(-delta * 0.002), minZoom.current);
      if (next === view.current.zoom && zoomSettle.current === null) wheelRect.current = null;
      applyView(zoomGraphAround(view.current, point, next), true);
    };
    element.addEventListener("wheel", wheel, { passive: false });
    return () => element.removeEventListener("wheel", wheel);
  }, [applyView, stopFocus]);

  const zoomAtCenter = (factor: number) => {
    if (!viewport.current) return;
    const { clientWidth, clientHeight } = viewport.current;
    framing.current = "manual";
    stopFocus();
    applyView(zoomGraphAround(
      view.current, { x: clientWidth / 2, y: clientHeight / 2 }, clampZoom(view.current.zoom * factor, minZoom.current),
    ));
  };

  const endPan = (pointerId: number) => {
    if (pan.current?.pointerId !== pointerId) return;
    if (pan.current.card && pan.current.moved) dragSimulation.current?.release();
    pan.current = null;
    viewport.current?.removeAttribute("data-panning");
  };

  const endTouch = (pointerId: number) => {
    if (touches.current.delete(pointerId) && touches.current.size === 0) {
      touchStart.current = null;
      viewport.current?.removeAttribute("data-panning");
    }
  };

  const openReference = (id: string) => {
    if (onOpenReference) onOpenReference(id);
    else focusFront(id);
  };

  return (
    <div
      ref={viewport}
      role="region"
      aria-label={t(($) => $.tree.canvas)}
      className="@container/canvas relative min-h-0 min-w-0 flex-1 select-none overflow-clip bg-muted/25 cursor-grab data-[panning]:cursor-grabbing data-[panning]:[&_button]:cursor-grabbing"
      style={{ backgroundImage: "radial-gradient(circle, color-mix(in srgb, var(--color-muted-foreground) 22%, transparent) 1px, transparent 1px)", backgroundSize: "24px 24px" }}
      onPointerDown={(event) => {
        if (!event.currentTarget.contains(event.target as Node) || event.button !== 0) return;
        if (!pan.current && !touches.current.size) suppressClick.current = false;
        const target = event.target as Element;
        if (event.pointerType === "touch") {
          if (pan.current || !target.closest("[data-tree-gesture-surface]")) return;
          stopFocus();
          const point = { x: event.clientX, y: event.clientY };
          touches.current.set(event.pointerId, point);
          if (touches.current.size === 1) touchStart.current = point;
          else suppressClick.current = true;
          return;
        }
        if (!event.isPrimary || pan.current || touches.current.size ||
            target.closest("[data-graph-panel], [data-node-issues]")) return;
        stopFocus();
        const id = target.closest<HTMLElement>("[data-proposition-id]")?.dataset.propositionId;
        const node = id && model.nodes.find(({ item }) => item.id === id);
        pan.current = {
          pointerId: event.pointerId, x: event.clientX, y: event.clientY, origin: view.current, moved: false,
          card: node ? { id: node.item.id, ...(livePositions.current?.get(node.item.id) ?? { x: node.x, y: node.y }) } : undefined,
        };
      }}
      onPointerMove={(event) => {
        if (event.pointerType === "touch") {
          const points = touches.current;
          const previous = points.get(event.pointerId);
          if (!previous) return;
          const entries = points.entries();
          const first = entries.next().value;
          const second = entries.next().value;
          const point = { x: event.clientX, y: event.clientY };
          points.set(event.pointerId, point);
          const start = touchStart.current ?? previous;
          const alreadyDragging = suppressClick.current;
          if (!alreadyDragging && distance(start, point) <= GRAPH_DRAG_THRESHOLD) return;

          suppressClick.current = true;
          if (!event.currentTarget.hasPointerCapture(event.pointerId)) {
            event.currentTarget.setPointerCapture(event.pointerId);
          }
          event.currentTarget.setAttribute("data-panning", "");
          framing.current = "manual";

          if (first && second) {
            const [firstId, a] = first;
            const [secondId, b] = second;
            const nextA = firstId === event.pointerId ? point : a;
            const nextB = secondId === event.pointerId ? point : b;
            const oldCenter = midpoint(a, b);
            const newCenter = midpoint(nextA, nextB);
            const rect = event.currentTarget.getBoundingClientRect();
            const factor = distance(nextA, nextB) / Math.max(1, distance(a, b));
            const scaled = zoomGraphAround(view.current, { x: oldCenter.x - rect.left, y: oldCenter.y - rect.top },
              clampZoom(view.current.zoom * factor, minZoom.current));
            applyView({ ...scaled, x: scaled.x + newCenter.x - oldCenter.x, y: scaled.y + newCenter.y - oldCenter.y }, true);
          } else {
            const origin = alreadyDragging ? previous : start;
            applyView({ ...view.current, x: view.current.x + point.x - origin.x, y: view.current.y + point.y - origin.y });
          }
          return;
        }
        const active = pan.current;
        if (!active || active.pointerId !== event.pointerId) return;
        const dx = event.clientX - active.x;
        const dy = event.clientY - active.y;
        if (!active.moved) {
          if (Math.hypot(dx, dy) <= GRAPH_DRAG_THRESHOLD) return;
          active.moved = true;
          suppressClick.current = true;
          event.currentTarget.setPointerCapture(event.pointerId);
          event.currentTarget.setAttribute("data-panning", "");
        }
        framing.current = "manual";
        const { card, origin } = active;
        if (card) {
          dragSimulation.current?.move({ id: card.id, x: card.x + dx / origin.zoom, y: card.y + dy / origin.zoom });
        } else {
          applyView({ ...origin, x: origin.x + dx, y: origin.y + dy });
        }
      }}
      onPointerUp={(event) => {
        endTouch(event.pointerId);
        endPan(event.pointerId);
      }}
      onPointerCancel={(event) => {
        endTouch(event.pointerId);
        endPan(event.pointerId);
      }}
      onLostPointerCapture={(event) => {
        // A touch implicitly captures on the original target. Moving capture
        // to the viewport fires lostpointercapture on that original target.
        if (event.target === event.currentTarget) {
          endTouch(event.pointerId);
          endPan(event.pointerId);
        }
      }}
      onPointerLeave={(event) => {
        if (!pan.current?.moved) endPan(event.pointerId);
      }}
      onClickCapture={(event) => {
        if (event.detail > 0 && suppressClick.current) {
          event.preventDefault();
          event.stopPropagation();
        }
      }}
    >
      <div data-tree-gesture-surface className="absolute inset-0 touch-none" />
      <div ref={layer} data-tree-gesture-surface data-graph-layer className="group/layer absolute left-0 top-0 origin-top-left touch-none" style={{ width, height }}>
        <svg aria-hidden="true" className="pointer-events-none absolute left-0 top-0 overflow-visible" width={width} height={height}>
          <defs>
            <marker id={childArrow} markerWidth="9" markerHeight="9" viewBox="0 0 9 9"
              markerUnits="userSpaceOnUse" refX="8" refY="4.5" orient="auto">
              <path d="M0 0 L9 4.5 L0 9 Z" className="fill-muted-foreground" />
            </marker>
          </defs>
          {outlines.map(({ id, path }) => (
            <path key={id} data-cluster-outline={id} d={path} strokeWidth={CLUSTER_OUTLINE_WIDTH} strokeLinejoin="round"
              className="fill-muted-foreground stroke-muted-foreground opacity-10" />
          ))}
          {/* Scale strokes with the graph, as Issue Graph does, so SVG geometry
              can follow the compositor transform during zoom. */}
          {model.edges.map(({ from, to }) => {
            const muted = isMuted(from.item.id) || isMuted(to.item.id);
            const onPath = front.highlighted !== null && !muted;
            return <path key={to.item.id} data-parent-id={from.item.id} data-child-id={to.item.id} data-edge-kind="child" data-edge-source={from.item.id} data-edge-target={to.item.id}
              data-muted={muted || undefined}
              markerEnd={`url(#${childArrow})`}
              d={branchPath(from, to)}
              className={cn("fill-none stroke-muted-foreground/60 transition-opacity", onPath && {
                "stroke-info": filter === "front",
                "stroke-destructive": filter === "critical",
                "stroke-warning": filter === "stale",
              })}
              style={{ opacity: edgeFocus ? (from.item.id === edgeFocus || to.item.id === edgeFocus ? 1 : 0.22) : muted ? MUTED_OPACITY : undefined }}
              strokeWidth={onPath ? 2.5 : 1.5} />;
          })}
          {front.anchors.length > 0 && (
            <g data-front-envelope data-front-count={front.anchors.length}>
              {front.envelope && (
                <>
                  <path data-front-envelope-path d={front.envelope} className="fill-none stroke-info/15" strokeWidth={10} strokeLinecap="round" />
                  <path data-front-envelope-path d={front.envelope} className="animate-front-envelope fill-none stroke-info group-data-zooming/layer:[animation-play-state:paused]!" strokeWidth={2}
                    strokeDasharray="6 6" strokeLinecap="round" />
                </>
              )}
              {front.anchors.map(({ id, x, y }) => (
                <g key={id} data-front-anchor={id}>
                  <circle cx={x} cy={y} r={9} className="animate-front-anchor fill-info/30 group-data-zooming/layer:[animation-play-state:paused]!" />
                  <circle cx={x} cy={y} r={8} className="fill-none stroke-info/60" strokeWidth={1.5} />
                  <circle cx={x} cy={y} r={3.5} className="fill-info" />
                </g>
              ))}
            </g>
          )}
        </svg>
        {referencePaths.length > 0 && (
          <svg role="group" aria-label={t(($) => $.tree.references.label)}
            className="pointer-events-none absolute left-0 top-0 overflow-visible" width={width} height={height}>
            <defs>
              <marker id={referenceArrow} markerWidth="9" markerHeight="9" viewBox="0 0 9 9"
                markerUnits="userSpaceOnUse" refX="8" refY="4.5" orient="auto">
                <path d="M 0 0 L 9 4.5 L 0 9 Z" className="fill-primary" />
              </marker>
            </defs>
            {referencePaths.map(({ source, target, from, to }) => (
              <path key={`${source.id}:${target.id}`} role="img" data-edge-kind="reference" data-edge-source={from.item.id} data-edge-target={to.item.id}
                aria-label={t(($) => $.tree.references.edge, { source: source.title, target: target.title })}
                markerEnd={`url(#${referenceArrow})`} strokeDasharray="5 4" strokeWidth={2}
                className="fill-none stroke-primary"
                opacity={edgeFocus ? (source.id === edgeFocus || target.id === edgeFocus ? 1 : 0.22) : 0.8}
                d={branchPath(from, to, 36)} />
            ))}
          </svg>
        )}
        {proofPaths.length > 0 && (
          <svg role="group" aria-label={t(($) => $.tree.proof.arguments)}
            className="pointer-events-none absolute left-0 top-0 overflow-visible" width={width} height={height}>
            <defs>
              <marker id={proofArrow} markerWidth="9" markerHeight="9" viewBox="0 0 9 9"
                markerUnits="userSpaceOnUse" refX="8" refY="4.5" orient="auto">
                <path d="M 0 0 L 9 4.5 L 0 9 Z" className="fill-info" />
              </marker>
            </defs>
            {proofPaths.map(({ premise, result }) => (
              <path key={`${premise.item.id}:${result.item.id}`} role="img" data-edge-kind="proof" data-edge-source={premise.item.id} data-edge-target={result.item.id}
                aria-label={t(($) => $.tree.proof.edge, { premise: premise.item.title, result: result.item.title })}
                markerEnd={`url(#${proofArrow})`} strokeWidth={2}
                className="fill-none stroke-info"
                opacity={edgeFocus ? (premise.item.id === edgeFocus || result.item.id === edgeFocus ? 1 : 0.22) : 0.8}
                d={branchPath(premise, result, -36)} />
            ))}
          </svg>
        )}
        {coordination && model.nodes.length > 0 && (
          <CoordinationOverlay coordination={coordination} width={width} height={height}
            circles={livePositions.current ?? new Map(model.nodes.map(({ item, x, y, radius }) => [item.id, { x, y, radius }]))} />
        )}
        {model.nodes.map(({ item, x, y, radius }) => {
          const status = item.status;
          const proof = tree.proofs?.[item.id];
          const state = stateUnavailable && (status === "running" || status === "pending") ? "unknown" : nodeStates.get(item.id) ?? status;
          const reasons = (nodeWaits.get(item.id) ?? []).map(waitReason);
          const statusLabel = isWaiting(state) ? waitingLabels[state] : state === "running" ? t(($) => $.tree.status.running) : status === "proved" || status === "refuted" || status === "pruned" ||
            status === "running" || status === "pending" || status === "stale" ? t(($) => $.tree.status[status]) : status;
          const relation = item.gate_id ? model.gates.get(item.gate_id) ?? item.relation_type : item.relation_type;
          const collapsed = collapseConverged && model.collapsible.has(item.id);
          const branchLabel = t(($) => $.tree.branch.action_on_node, { title: item.title });
          const live = front.frontIds.has(item.id);
          const entry = front.entries.get(item.id);
          const worker = workers.get(item.id);
          const work = execution.get(item.id);
          const groups = issues.get(item.id);
          const single = groups && singleNodeIssue(groups);
          const sharedTitle = single?.title === item.title;
          let executionLabel: string | undefined;
          if (work) {
            if (work.jobs.length) executionLabel = t(($) => $.tree.conversation.compute);
            else if (work.tasks) executionLabel = t(($) => $.tree.conversation.active);
            else if (!tree.node_states && status === "running" && !worker) executionLabel = t(($) => $.tree.conversation.idle);
          }
          const concluded = status === "proved" || status === "refuted";
          const workStatus = work?.status;
          const workLabel = workStatus && graphT(($) => $.status[workStatus]);
          const followUp = concluded && Boolean(workStatus);
          const executing = state === "running";
          const badge = live ? t(($) => $.tree.front.badge) : single ? undefined : workLabel;
          let detail = executionLabel ?? statusLabel;
          const showVerdict = !proof && concluded && (followUp || Boolean(groups));
          if (showVerdict) {
            detail = [t(($) => $.tree.inspector.verdict), statusLabel, !worker && executionLabel].filter(Boolean).join(" · ");
          } else if (live && !concluded) {
            detail = waitLabel(item.wait_tag);
          }
          if (proof) detail = t(($) => $.tree.proof[proof.status]);
          if (isWaiting(state)) detail = waitingLabels[state];
          if (reasons.length) detail = [detail, ...reasons].filter(Boolean).join(" · ");
          const tone = front.toned.get(item.id);
          const muted = selectedId !== item.id && isMuted(item.id);
          const progress = nodeProgress(item);
          const lastActive = live ? activeLabel(entry?.last_active_at ?? item.last_active_at) : null;
          return (
            <Fragment key={item.id}>
              <div data-proposition-container={item.id} className="group/node absolute pointer-events-none [&_button]:pointer-events-auto"
                style={{ left: x, top: y, width: 2 * radius, height: 2 * radius, zIndex: hoveredId === item.id || keyboardNode === item.id ? 40 : undefined }} onBlur={(event) => { if (!event.currentTarget.contains(event.relatedTarget as Node)) setKeyboardNode(null); }} onPointerEnter={() => setHoveredId(item.id)} onPointerLeave={() => setHoveredId((id) => id === item.id ? null : id)}>
              {muted && (
                // An opaque backdrop keeps edges from showing through a muted card.
                <div aria-hidden="true" className="absolute rounded-full bg-background"
                  style={{ inset: 0 }} />
              )}
              {!item.parent_node_id && (
                <span data-root-mark aria-hidden="true" className={cn("absolute -inset-1.5 rounded-full border-2 border-foreground", muted && "opacity-25")} />
              )}
              <button
                type="button"
                aria-pressed={selectedId === item.id}
                onClick={() => onSelectNode(item.id)}
                onFocus={(event) => {
                  setKeyboardNode(event.currentTarget.matches(":focus-visible") ? item.id : null);
                }}
                onBlur={(event) => {
                  if (!event.currentTarget.parentElement?.contains(event.relatedTarget as Node)) setKeyboardNode(null);
                }}
                data-proposition-id={item.id}
                data-status={status}
                data-work-state={state}
                data-proof-status={proof?.status}
                data-work-status={workStatus}
                data-follow-up={followUp || undefined}
                data-front={live || undefined}
                data-critical={front.criticalIds.has(item.id) || undefined}
                data-tone={tone}
                data-muted={muted || undefined}
                className={cn(
                  "absolute flex cursor-grab items-center justify-center rounded-full border border-background shadow-sm outline-none transition-opacity focus-visible:ring-2 focus-visible:ring-ring",
                  isWaiting(state) ? waitingStates[state].fill : statusColors[(state === "running" ? state : status) as keyof typeof statusColors] ?? "bg-muted-foreground",
                  selectedId === item.id && "ring-2 ring-primary",
                  live && "outline-2 outline-offset-2",
                  live && (state === "resource_waiting" ? "outline-state-resource" : state === "queued" ? "outline-muted-foreground" : "outline-info"),
                  tone === "critical" && "outline-2 outline-offset-2 outline-destructive",
                  tone === "stale" && "outline-2 outline-offset-2 outline-warning",
                  muted && "opacity-25",
                )}
                style={{ inset: 0, opacity: muted ? MUTED_OPACITY : undefined }}
                aria-label={[item.title, statusLabel, relation, worker, ...reasons].filter(Boolean).join(" · ")}
                title={[item.title, statusLabel, relation, worker, ...reasons].filter(Boolean).join(" · ")}
              >
                {isWaiting(state) ? <WaitingGlyph state={state} className="size-1/2" />
                  : !item.parent_node_id && <Target aria-hidden className="size-1/2 text-background" />}
              </button>
                <div data-graph-panel data-node-card={item.id} className="pointer-events-auto absolute left-full top-0 z-30 w-56 space-y-1 rounded-md border bg-surface-raised p-2 text-left shadow-md whitespace-normal"
                  style={{ display: hoveredId === item.id || keyboardNode === item.id ? undefined : "none" }}>
                {badge && (
                  <span data-front-badge={live || undefined}
                    className="flex max-w-full items-center gap-1 rounded-full border border-info bg-surface-raised px-1.5 text-caption leading-4 text-info shadow-sm">
                    <span className="relative flex size-1.5 shrink-0">
                      {executing && <span className="absolute inline-flex size-full rounded-full bg-info opacity-75 motion-safe:animate-ping group-data-zooming/layer:[animation-play-state:paused]!" />}
                      <span className="relative inline-flex size-1.5 rounded-full bg-info" />
                    </span>
                    <span className="truncate">{badge}{lastActive ? ` · ${lastActive}` : ""}</span>
                  </span>
                )}
                <span className="flex w-full items-center gap-1 font-medium leading-tight"
                  style={{ fontSize: groups ? "var(--text-body)" : "calc(var(--text-body) * var(--title-scale, 1))" }}>
                  <span className="break-words whitespace-normal">{item.title}</span>
                  {!!work?.jobs.length && (
                    <span className="ml-auto inline-flex shrink-0 items-center gap-0.5 text-caption text-info"
                      title={work.jobs.join(" · ")} aria-label={`${t(($) => $.tree.conversation.compute)} · ${work.jobs.length}`}>
                      <Cpu aria-hidden className="size-3" />{work.jobs.length}
                    </span>
                  )}
                </span>
                {worker && (
                  <span data-node-agents className="max-w-full truncate rounded border bg-surface-raised px-1.5 text-caption leading-4 text-foreground">
                    {worker}
                  </span>
                )}
                <span className="flex w-full items-center gap-1.5 text-caption text-muted-foreground">
                  <span className={cn("size-1.5 shrink-0 rounded-full bg-current", {
                    "text-success": proof ? proof.status === "checked" || proof.status === "done" : status === "proved",
                    "text-destructive": proof ? proof.status === "refuted" : status === "refuted",
                    "text-info": proof ? proof.status === "running" : state === "running",
                    "text-warning": proof ? proof.status === "conditional" : status === "stale",
                  }, !proof && isWaiting(state) && waitingStates[state].text)} />
                  <span className={cn("break-words", live && !concluded && "text-info")}>{!showVerdict && detail !== statusLabel ? `${statusLabel} · ${detail}` : detail}</span>
                  {relation && relation !== "ROOT" && <span className={showVerdict ? "sr-only" : undefined} aria-label={relation}>{relation}</span>}
                  {collapsed && <ChevronsDownUp aria-label={t(($) => $.tree.collapse)} className="ml-auto size-3 shrink-0" />}
                </span>
                {!proof && (!workStatus || progress < 1) && <span aria-hidden="true" className="mt-1 block h-1 overflow-hidden rounded-full bg-muted">
                  <span
                    data-progress={Math.round(progress * 100)}
                    className={cn("relative block h-full overflow-hidden rounded-full transition-[width] duration-500", {
                      "bg-success": status === "proved",
                      "bg-destructive/60": status === "refuted",
                      "bg-info": live || status === "running",
                      "bg-warning": status === "stale",
                      "bg-muted-foreground/40": !live && !["proved", "refuted", "running", "stale"].includes(status),
                    })}
                    style={{ width: `${Math.max(progress * 100, live ? 6 : 0)}%` }}
                  >
                    {live && (
                      <span data-front-shimmer
                        className="animate-nav-progress-sweep absolute inset-0 bg-gradient-to-r from-transparent via-background/70 to-transparent group-data-zooming/layer:[animation-play-state:paused]!" />
                    )}
                  </span>
                </span>}
              {onBranch && branchRelations(item).length > 0 && <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                data-graph-panel
                className="rounded-full bg-surface-raised"
                aria-label={branchLabel}
                title={branchLabel}
                onClick={() => onBranch(item.id)}
              >
                <Plus />
              </Button>}
              {groups && (
                <div data-node-issues={item.id}
                  className="flex items-center gap-1 border-t pt-1 text-caption">
                  <PropositionIssues groups={groups} statuses={statuses} sharedTitle={sharedTitle} />
                </div>
              )}
                </div>
              </div>
            </Fragment>
          );
        })}
        {outlines.map(({ id, title, x, y }) => (
          <div key={id} data-cluster-name={id} aria-hidden="true" className="pointer-events-none absolute" style={{ left: x, top: y }}>
            <div className="max-w-96 -translate-x-1/2 -translate-y-full truncate pb-1 font-medium text-muted-foreground"
              style={{ fontSize: "calc(var(--text-body) * var(--title-scale, 1))" }}>
              {title}
            </div>
          </div>
        ))}
        {front.anchors.length > 0 && (
          // Drawn above the cards so none hides it, in the row gap over the
          // topmost anchor's card, starting at the anchor.
          <div
            data-front-label
            className="pointer-events-none absolute flex items-center gap-1 whitespace-nowrap rounded-full border border-info/60 bg-surface-raised px-2 text-caption font-medium leading-5 text-info shadow-sm"
            style={{ left: front.anchors[0]!.x - 12, top: front.anchors[0]!.y - front.anchors[0]!.radius - 24 }}
          >
            {t(($) => $.tree.front.label, { count: front.anchors.length })}
          </div>
        )}
      </div>
      {model.nodes.length === 0 && (
        <div className="pointer-events-none absolute inset-0 grid place-items-center px-4 text-body text-muted-foreground">
          {t(($) => $.tree.empty)}
        </div>
      )}
      <div
        data-graph-panel
        role="group"
        aria-label={t(($) => $.tree.filter.label)}
        className="absolute left-3 top-14 flex max-w-[calc(100%-1.5rem)] @[40rem]/canvas:top-3 @[40rem]/canvas:max-w-[calc(100%-18rem)] items-center gap-1 rounded-lg border bg-surface-raised p-1 shadow-sm"
      >
        <div hidden={hasCoordination} className={cn("flex min-w-0 items-center gap-1 overflow-x-auto", hasCoordination && "hidden")}>
          {FRONT_FILTERS.map((option) => {
            const count = filterCounts[option];
            return (
              <Button
                key={option}
                size="sm"
                variant={filter === option ? "secondary" : "ghost"}
                aria-pressed={filter === option}
                data-front-filter={option}
                className={cn("h-7 shrink-0 gap-1.5 px-2 text-caption", filter === option && "font-semibold")}
                onClick={() => setFilter(option)}
              >
                {option !== "all" && (
                  <span aria-hidden="true" className={cn("size-1.5 rounded-full", {
                    "bg-info": option === "front",
                    "bg-destructive": option === "critical",
                    "bg-warning": option === "stale",
                  })} />
                )}
                {t(($) => $.tree.filter[option])}
                {count !== null && <span className="tabular-nums text-muted-foreground">{count}</span>}
              </Button>
            );
          })}
        </div>
        <Button
          size="sm"
          variant={legendOpen ? "secondary" : "ghost"}
          className="h-7 shrink-0 gap-1 px-2 text-caption"
          aria-expanded={legendOpen}
          aria-controls={legendId}
          onClick={toggleLegend}
        >
          {t(($) => $.consensus.graph.legend)}
          <ChevronDown aria-hidden className={cn("size-3", legendOpen && "rotate-180")} />
        </Button>
      </div>
      <div data-graph-panel className="absolute right-3 top-3 flex items-center gap-1 rounded-lg border bg-surface-raised p-1 shadow-sm">
        {onAddRoot && (
          <Button size="icon-sm" className="max-md:size-10" variant="ghost" aria-label={t(($) => $.tree.root.create)}
            title={t(($) => $.tree.root.create)} onClick={onAddRoot}>
            <GitBranchPlus />
          </Button>
        )}
        <Button size="icon-sm" className="max-md:size-10" variant="ghost" aria-label={graphT(($) => $.graph.zoom_out)} onClick={() => zoomAtCenter(0.8)}>
          <Minus />
        </Button>
        <span ref={zoomLabel} className="w-10 text-center text-caption tabular-nums">100%</span>
        <Button size="icon-sm" className="max-md:size-10" variant="ghost" aria-label={graphT(($) => $.graph.zoom_in)} onClick={() => zoomAtCenter(1.25)}>
          <Plus />
        </Button>
        <Button size="icon-sm" className="max-md:size-10" variant="ghost" aria-label={graphT(($) => $.graph.fit_tree)}
          title={graphT(($) => $.graph.fit_tree)} onClick={() => {
            stopFocus();
            framing.current = "fit";
            frameTree();
          }}>
          <Maximize />
        </Button>
        <Button size="icon-sm" variant="ghost" aria-label={graphT(($) => $.graph.reset)} title={graphT(($) => $.graph.reset)} onClick={() => {
          stopFocus();
          framing.current = "fit";
          stopLayout();
          restPositions.current = null;
          setPositions(new Map());
          initializedLayout.current = false;
          manuallyDragged.current = false;
          setForces({ ...forces });
          frameTree();
        }}>
          <LocateFixed />
        </Button>
        <Button size="icon-sm" variant={settingsOpen ? "secondary" : "ghost"}
          aria-label={graphT(($) => $.graph.forces)} aria-expanded={settingsOpen}
          onClick={() => setSettingsOpen(!settingsOpen)}>
          <SlidersHorizontal />
        </Button>
        {selectedId && referenceNode === selectedId && (referenceGroups.incoming.length + referenceGroups.outgoing.length) > 0 && (
          <DropdownMenu>
            <DropdownMenuTrigger render={
              <Button size="icon-sm" variant="ghost" aria-label={t(($) => $.tree.references.label)}>
                <Link2 />
              </Button>
            } />
            <DropdownMenuContent align="end" className="max-w-72">
              {(["outgoing", "incoming"] as const).map((direction) => referenceGroups[direction].length > 0 && (
                <DropdownMenuGroup key={direction}>
                  <DropdownMenuLabel>{t(($) => $.tree.references[direction])}</DropdownMenuLabel>
                  {referenceGroups[direction].map((node) => (
                    <DropdownMenuItem key={node.id} onClick={() => openReference(node.id)}>
                      <span className="truncate">{node.title}</span>
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuGroup>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        <Button
          size="icon-sm"
          variant={collapseConverged ? "secondary" : "ghost"}
          aria-label={t(($) => $.tree.collapse)}
          title={t(($) => $.tree.collapse)}
          aria-pressed={collapseConverged}
          disabled={!model.collapsible.size}
          onClick={() => {
            stopFocus();
            setCollapseConverged(!collapseConverged);
          }}
        >
          <ChevronsDownUp />
        </Button>
      </div>
      <div ref={legend} className="pointer-events-none absolute left-3 top-24 max-w-[calc(100%-1.5rem)] text-caption text-muted-foreground @[40rem]/canvas:top-14">
        {front.highlighted !== null && front.toned.size === 0 && model.nodes.length > 0 && (
          <div role="status" className="mb-1 w-fit rounded-md border bg-surface-raised px-2 py-1 text-caption text-muted-foreground shadow-sm">
            {t(($) => $.tree.filter.empty[filter as Exclude<FrontFilter, "all">])}
          </div>
        )}
        <div id={legendId} hidden={!legendOpen} className={cn("flex flex-wrap gap-x-3 gap-y-1 rounded-lg bg-surface-raised/85 px-2 py-1", !legendOpen && "hidden")}>
          {Object.entries(statusColors).map(([status, color]) => (
            <span key={status} className="flex items-center gap-1">
              <span className={cn("size-3 rounded-full border", color)} />
              {t(($) => $.tree.status[status as keyof typeof statusColors])}
            </span>
          ))}
          {tree.node_states && (Object.keys(waitingStates) as WaitingState[]).map((state) => (
            <span key={state} className="flex items-center gap-1">
              <span className={cn("flex size-3.5 items-center justify-center rounded-full", waitingStates[state].fill)}>
                <WaitingGlyph state={state} className="size-2.5" />
              </span>
              {waitingLabels[state]}
            </span>
          ))}
          <div className="flex basis-full flex-wrap gap-x-3 gap-y-1">
            {([
              ["child", "text-muted-foreground", ""],
              ["reference", "text-primary", "5 4"],
              ["proof", "text-info", ""],
            ] as const).map(([kind, color, dash]) => (
              <span key={kind} className="flex items-center gap-1">
                <svg aria-hidden="true" width="24" height="12" viewBox="0 0 24 12" className={color}>
                  <path d="M0 6 H19" stroke="currentColor" strokeWidth={kind === "child" ? 1.5 : 2} strokeDasharray={dash} />
                  <path d="M17 2 L24 6 L17 10 Z" fill="currentColor" />
                </svg>
                {t(($) => $.tree.edge_legend[kind])}
              </span>
            ))}
            <span className="flex items-center gap-1.5">
              <span aria-hidden="true" className="ml-0.5 size-2 rounded-full bg-muted-foreground outline-2 outline-offset-1 outline-foreground" />
              {t(($) => $.tree.root_legend)}
            </span>
            <span className="flex items-center gap-1">
              <span aria-hidden="true" className="size-2 rounded-full border border-muted-foreground" />
              <span aria-hidden="true" className="size-3.5 rounded-full border border-muted-foreground" />
              {t(($) => $.tree.size_legend)}
            </span>
          </div>
        </div>
      </div>
      {settingsOpen && <div data-graph-panel className="absolute right-3 top-14 z-50 w-64 max-w-[calc(100%-1.5rem)] space-y-3 rounded-lg border bg-surface-raised p-3 shadow-lg">
        {([
          ["center", graphT(($) => $.graph.center_force)],
          ["repel", graphT(($) => $.graph.repel_force)],
          ["link", graphT(($) => $.graph.link_force)],
          ["distance", graphT(($) => $.graph.link_distance)],
          ["dependency", graphT(($) => $.graph.dependency_distance)],
          ["cluster", graphT(($) => $.graph.cluster_force)],
        ] as const).map(([key, label]) => (
          <SliderRow key={key} label={label} value={forces[key]} range={FORCE_RANGES[key]} display={String(forces[key])}
            onChange={(value) => updateForces({ ...forces, [key]: Number(value.toFixed(3)) })} />
        ))}
        <Button size="sm" variant="outline" className="w-full" onClick={() =>
          saveGraphSettings({ ...DEFAULT_GRAPH_SETTINGS, forces }, RESEARCH_DEFAULTS_KEY)}>
          {graphT(($) => $.graph.save_as_default)}
        </Button>
        <Button size="sm" variant="ghost" className="w-full" onClick={() =>
          updateForces(loadGraphSettings(RESEARCH_DEFAULTS_KEY, RESEARCH_FACTORY_SETTINGS).forces)}>
          {graphT(($) => $.graph.restore_defaults)}
        </Button>
        <Button size="sm" variant="ghost" className="w-full" onClick={() => {
          saveGraphSettings(RESEARCH_FACTORY_SETTINGS, RESEARCH_DEFAULTS_KEY);
          updateForces({ ...RESEARCH_FACTORY_SETTINGS.forces });
        }}>
          {graphT(($) => $.graph.reset_factory_defaults)}
        </Button>
      </div>}
      {model.nodes.length > 0 && !hasCoordination && (
        <div
          ref={hud}
          data-graph-panel
          data-front-hud
          role="group"
          aria-label={t(($) => $.tree.hud.label)}
          className="absolute bottom-3 left-1/2 flex w-[calc(100%-1.5rem)] max-md:above-chat-launcher -translate-x-1/2 flex-col gap-1.5 rounded-2xl @[40rem]/canvas:w-[min(44rem,calc(100%-6rem))] @[40rem]/canvas:gap-2 border bg-surface-raised/80 px-3 py-2.5 shadow-lg backdrop-blur-md supports-[backdrop-filter]:bg-surface-raised/65"
        >
          <div className="flex min-w-0 items-center gap-x-2 gap-y-0.5 text-caption @[40rem]/canvas:flex-wrap">
            <span aria-hidden="true" className="relative flex size-2 shrink-0">
              {hudModel.live > 0 && <span className="absolute inline-flex size-full rounded-full bg-info opacity-75 motion-safe:animate-ping" />}
              <span className={cn("relative inline-flex size-2 rounded-full", hudModel.live > 0 ? "bg-info" : "bg-muted-foreground/50")} />
            </span>
            <span className="shrink-0 font-semibold">{t(($) => $.tree.hud.title)}</span>
            <span data-front-hud-summary className="min-w-0 truncate tabular-nums text-muted-foreground @[40rem]/canvas:whitespace-normal">
              {hudModel.completion ? t(($) => $.tree.hud.completion, {
                ...hudModel.completion,
                live: hudModel.live,
                pruned: hudModel.pruned,
              }) : t(($) => $.tree.hud.summary, {
                done: hudModel.done,
                steps: hudModel.steps,
                live: hudModel.live,
                proved: hudModel.proved,
                pruned: hudModel.pruned,
              })}
            </span>
          </div>
          <div
            role="img"
            aria-label={t(($) => $.tree.hud.bar, {
              proved: hudModel.segments.proved,
              front: hudModel.segments.front,
              waiting: hudModel.segments.waiting,
              closed: hudModel.segments.closed,
            })}
            data-front-hud-bar
            className="flex h-2 w-full gap-px overflow-hidden rounded-full bg-muted"
          >
            {HUD_SEGMENTS.map((segment) => {
              const count = hudModel.segments[segment];
              if (count === 0 || hudModel.total === 0) return null;
              return (
                <span
                  key={segment}
                  data-hud-segment={segment}
                  data-count={count}
                  title={t(($) => $.tree.hud.segment[segment], { count })}
                  className={cn("relative h-full overflow-hidden transition-[flex-grow] duration-500", {
                    "bg-success": segment === "proved",
                    "bg-info": segment === "front",
                    "bg-muted-foreground/25": segment === "waiting",
                    "bg-muted-foreground/10": segment === "closed",
                  })}
                  style={{ flexGrow: count, flexBasis: 0 }}
                >
                  {segment === "front" && (
                    <span data-front-shimmer
                      className="animate-nav-progress-sweep absolute inset-0 bg-gradient-to-r from-transparent via-background/70 to-transparent" />
                  )}
                </span>
              );
            })}
          </div>
          <div className="flex min-w-0 items-center gap-2">
            {hudModel.markers.length > 0 ? (
              <div
                ref={markerStrip}
                role="group"
                aria-label={t(($) => $.tree.hud.markers)}
                className="flex min-w-0 flex-1 gap-1.5 overflow-x-auto pb-0.5"
              >
                {hudModel.markers.map((marker) => {
                  const active = activeLabel(marker.lastActiveAt);
                  const current = selectedId === marker.id;
                  const workStatus = execution.get(marker.id)?.status;
                  const worker = workers.get(marker.id);
                  const label = worker ? `${marker.title} · ${worker}` : marker.title;
                  return (
                    <button
                      key={marker.id}
                      type="button"
                      data-front-marker={marker.id}
                      aria-current={current || undefined}
                      aria-label={t(($) => $.tree.hud.marker, { label: marker.label, title: label })}
                      title={label}
                      onClick={() => focusFront(marker.id)}
                      className={cn(
                        "flex max-w-80 shrink-0 cursor-pointer items-center gap-1.5 rounded-full border px-2 py-0.5 text-caption outline-none transition-colors focus-visible:ring-2 focus-visible:ring-ring",
                        current ? "border-info bg-info/15 font-medium text-foreground" : "border-info/40 bg-background/60 hover:bg-info/10",
                      )}
                    >
                      <span className="shrink-0 font-mono text-info">{marker.label}</span>
                      <span className="min-w-12 truncate">{marker.title}</span>
                      {worker && <span data-front-agents className="min-w-16 truncate text-info">{worker}</span>}
                      <span className="shrink-0 tabular-nums text-muted-foreground">
                        {workStatus && hudModel.completion ? graphT(($) => $.status[workStatus]) : t(($) => $.tree.hud.steps, { done: marker.done, total: marker.total })}
                        {active ? ` · ${active}` : ""}
                      </span>
                    </button>
                  );
                })}
              </div>
            ) : (
              <p data-front-hud-empty className="min-w-0 flex-1 truncate text-caption text-muted-foreground">
                {hudModel.completion ? t(($) => $.tree.hud.no_live_tasks) : t(($) => $.tree.filter.empty.front)}
              </p>
            )}
            <Button
              size="sm"
              variant="secondary"
              data-front-next
              className="h-7 shrink-0 gap-1 px-2 text-caption"
              disabled={hudModel.markers.length === 0}
              onClick={() => {
                const next = nextFrontId(hudModel.markers, selectedId);
                if (next) focusFront(next);
              }}
            >
              {t(($) => $.tree.hud.next)}
              <ArrowRight />
            </Button>
          </div>
        </div>
      )}
    </div>
  );
}
