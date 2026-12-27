import { statusCategoryOfKey } from "@multica/core/issues";
import type { Issue } from "@multica/core/types";
import type { IssueGraphModel } from "./issue-graph-model";
import { DEFAULT_FORCES, FORCE_RANGES, type GraphForces } from "./issue-graph-physics";

// Graph settings follow Obsidian's panel: Filters, Display, Forces. They are
// a per-browser convenience, so they live in localStorage and fall back to
// the defaults whenever storage is unavailable or holds something odd.

export interface IssueGraphSettings {
  search: string;
  showCompleted: boolean;
  showOrphans: boolean;
  arrows: boolean;
  /** Zoom at which labels start to fade in; above 2 they never show. */
  labelZoom: number;
  nodeSize: number;
  linkWidth: number;
  forces: GraphForces;
}

export const DEFAULT_GRAPH_SETTINGS: IssueGraphSettings = {
  search: "",
  showCompleted: true,
  showOrphans: true,
  arrows: true,
  labelZoom: 1.1,
  nodeSize: 1,
  linkWidth: 1,
  forces: DEFAULT_FORCES,
};

export const DISPLAY_RANGES = {
  labelZoom: { min: 0.25, max: 2.05, step: 0.05 },
  nodeSize: { min: 0.5, max: 2.5, step: 0.1 },
  linkWidth: { min: 0.5, max: 4, step: 0.1 },
} as const;

const STORAGE_KEY = "multica.issueGraph.settings.v1";

function num(value: unknown, range: { min: number; max: number }, fallback: number) {
  return typeof value === "number" && Number.isFinite(value)
    ? Math.min(range.max, Math.max(range.min, value))
    : fallback;
}

function bool(value: unknown, fallback: boolean) {
  return typeof value === "boolean" ? value : fallback;
}

/** Coerce anything (stored JSON, partial objects) into valid settings. */
export function normalizeGraphSettings(raw: unknown, d = DEFAULT_GRAPH_SETTINGS): IssueGraphSettings {
  if (!raw || typeof raw !== "object") return { ...d, forces: { ...d.forces } };
  const r = raw as Record<string, unknown>;
  const f = (r.forces && typeof r.forces === "object" ? r.forces : {}) as Record<string, unknown>;
  return {
    // The search box is per visit, not a remembered setting.
    search: "",
    showCompleted: bool(r.showCompleted, d.showCompleted),
    showOrphans: bool(r.showOrphans, d.showOrphans),
    arrows: bool(r.arrows, d.arrows),
    labelZoom: num(r.labelZoom, DISPLAY_RANGES.labelZoom, d.labelZoom),
    nodeSize: num(r.nodeSize, DISPLAY_RANGES.nodeSize, d.nodeSize),
    linkWidth: num(r.linkWidth, DISPLAY_RANGES.linkWidth, d.linkWidth),
    forces: {
      center: num(f.center, FORCE_RANGES.center, d.forces.center),
      repel: num(f.repel, FORCE_RANGES.repel, d.forces.repel),
      link: num(f.link, FORCE_RANGES.link, d.forces.link),
      distance: num(f.distance, FORCE_RANGES.distance, d.forces.distance),
      dependency: num(f.dependency, FORCE_RANGES.dependency, d.forces.dependency),
      cluster: num(f.cluster, FORCE_RANGES.cluster, d.forces.cluster),
    },
  };
}

export function loadGraphSettings(storageKey = STORAGE_KEY, fallback = normalizeGraphSettings(null)): IssueGraphSettings {
  try {
    const stored = window.localStorage.getItem(storageKey);
    return stored ? normalizeGraphSettings(JSON.parse(stored), fallback) : fallback;
  } catch {
    return fallback;
  }
}

export function saveGraphSettings(settings: IssueGraphSettings, storageKey = STORAGE_KEY) {
  try {
    const { search: _search, ...rest } = settings;
    window.localStorage.setItem(storageKey, JSON.stringify(rest));
  } catch {
    // Private windows and blocked storage: settings last for this visit.
  }
}

const CLOSED = new Set(["done", "cancelled"]);

function matches(issue: Issue, query: string) {
  return (
    issue.identifier.toLowerCase().includes(query) ||
    issue.title.toLowerCase().includes(query)
  );
}

/** Issues the graph should lay out, before relationships are known. */
export function filterGraphIssues(issues: Issue[], settings: IssueGraphSettings): Issue[] {
  const query = settings.search.trim().toLowerCase();
  return issues.filter((issue) => {
    if (!settings.showCompleted) {
      const category = issue.status_category ?? statusCategoryOfKey(issue.status);
      if (CLOSED.has(category)) return false;
    }
    return !query || matches(issue, query);
  });
}

/** Drop nodes without any relationship when orphans are hidden. */
export function withoutOrphans(model: IssueGraphModel): IssueGraphModel {
  const linked = new Set<string>();
  for (const edge of model.edges) {
    linked.add(edge.source);
    linked.add(edge.target);
  }
  return { ...model, nodes: model.nodes.filter((node) => linked.has(node.issue.id)) };
}

/** Label opacity for a zoom level: fades in over 0.25 above the threshold. */
export function labelOpacity(zoom: number, threshold: number) {
  if (threshold > 2) return 0;
  return Math.min(1, Math.max(0, (zoom - threshold) / 0.25));
}
