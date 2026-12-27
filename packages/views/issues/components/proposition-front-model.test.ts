// @vitest-environment node

import { describe, expect, it } from "vitest";
import { buildIssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { buildNodeWork, buildPropositionGraphModel } from "./proposition-graph-model";
import {
  buildFrontHud,
  buildFrontOverlay,
  ENVELOPE_GAP,
  envelopePath,
  minutesSince,
  nextFrontId,
  nodeProgress,
  outlineLabels,
} from "./proposition-front-model";

// root ─AND─ a ─ a1 (live leaf)      critical: a (slowest AND child), a1
//      ─AND─ b ─ b1 (live leaf)
//      ─OR── c (stale)
//      ─OR── d (proved) ─ d1 (live, hidden when d collapses)
//      ─OR── e (idle)
const ids = ["root", "a", "a1", "b", "b1", "c", "d", "d1", "e"] as const;
const parent: Record<string, string | null> = { root: null, a: "root", a1: "a", b: "root", b1: "b", c: "root", d: "root", d1: "d", e: "root" };
const status: Record<string, string> = { root: "running", a: "running", a1: "running", b: "running", b1: "running", c: "stale", d: "proved", d1: "running", e: "pending" };

function fixture(front: string[], critical: string[]) {
  return PropositionTreeSchema.parse({
    nodes: ids.map((id, index) => ({
      id,
      workspace_id: "ws",
      project_id: "p",
      parent_node_id: parent[id],
      relation_type: parent[id] ? "AND" : "ROOT",
      status: status[id],
      title: id,
      created_at: `2026-12-10T00:00:0${index}Z`,
      updated_at: `2026-12-10T00:00:0${index}Z`,
    })),
    front: front.map((node_id) => ({ node_id, last_active_at: "2026-12-10T00:10:00Z" })),
    front_node_ids: front,
    critical_node_ids: critical,
  });
}

describe("buildFrontOverlay", () => {
  const tree = fixture(["a1", "b1", "d1"], ["a", "a1"]);
  const model = buildPropositionGraphModel(tree, false);

  it("anchors the envelope at every visible Front card's right edge, top to bottom", () => {
    const overlay = buildFrontOverlay(tree, model.nodes, "all");
    expect([...overlay.frontIds].sort()).toEqual(["a1", "b1", "d1"]);
    const placed = new Map(model.nodes.map((node) => [node.item.id, node]));
    for (const anchor of overlay.anchors) {
      const card = placed.get(anchor.id)!;
      expect(anchor).toMatchObject({ x: card.x + 2 * card.radius + ENVELOPE_GAP, y: card.y + card.radius });
    }
    const ys = overlay.anchors.map((anchor) => anchor.y);
    expect(ys).toEqual([...ys].sort((a, b) => a - b));
    expect(overlay.envelope.startsWith(`M${overlay.anchors[0]!.x},${overlay.anchors[0]!.y}`)).toBe(true);
    expect(overlay.highlighted).toBeNull();
    expect(overlay.toned.size).toBe(0);
  });

  it("keeps each filter's nodes and their root paths, muting the rest", () => {
    const focus = buildFrontOverlay(tree, model.nodes, "front");
    expect([...focus.highlighted!].sort()).toEqual(["a", "a1", "b", "b1", "d", "d1", "root"]);
    expect([...focus.toned.keys()].sort()).toEqual(["a1", "b1", "d1"]);

    const critical = buildFrontOverlay(tree, model.nodes, "critical");
    expect([...critical.highlighted!].sort()).toEqual(["a", "a1", "root"]);
    expect(critical.toned.get("a")).toBe("critical");
    expect(critical.toned.has("root")).toBe(false);

    const stale = buildFrontOverlay(tree, model.nodes, "stale");
    expect([...stale.highlighted!].sort()).toEqual(["c", "root"]);
    expect(stale.toned.get("c")).toBe("stale");
  });

  it("moves a Front node inside a collapsed branch onto its nearest visible ancestor", () => {
    const collapsed = buildPropositionGraphModel(tree, true);
    // Active work is retained even below a proved ancestor. Exercise the
    // overlay fallback separately with a node omitted from the visible list.
    expect(collapsed.nodes.some(node => node.item.id === "d1")).toBe(true);
    const overlay = buildFrontOverlay(tree, collapsed.nodes.filter(node => node.item.id !== "d1"), "front");
    expect(overlay.frontIds.has("d1")).toBe(false);
    expect(overlay.frontIds.has("d")).toBe(true);
    expect(overlay.entries.get("d")?.node_id).toBe("d1");
    expect(overlay.anchors.map((anchor) => anchor.id)).toContain("d");
  });

  it("highlights nothing when the filter matches no node, and ignores unknown ids", () => {
    const idle = fixture(["ghost"], []);
    const overlay = buildFrontOverlay(idle, buildPropositionGraphModel(idle, false).nodes, "critical");
    expect(overlay.frontIds.size).toBe(0);
    expect(overlay.anchors).toEqual([]);
    expect(overlay.envelope).toBe("");
    expect(overlay.highlighted!.size).toBe(0);
  });
});

describe("Front helpers", () => {
  it("draws no envelope for a single anchor and a vertical-tangent curve for two", () => {
    expect(envelopePath([{ x: 1, y: 2 }])).toBe("");
    expect(envelopePath([{ x: 10, y: 0 }, { x: 30, y: 100 }])).toBe("M10,0 C10,50 30,50 30,100");
  });

  it("reports progress and elapsed minutes defensively", () => {
    expect(nodeProgress({ status: "proved", progress_done: 0, progress_total: 4 })).toBe(1);
    expect(nodeProgress({ status: "running", progress_done: 1, progress_total: 4 })).toBe(0.25);
    expect(nodeProgress({ status: "running", progress_done: 3, progress_total: 0 })).toBe(0);
    const now = Date.parse("2026-12-10T00:10:30Z");
    expect(minutesSince("2026-12-10T00:10:00Z", now)).toBe(0);
    expect(minutesSince("2026-12-10T00:05:00Z", now)).toBe(5);
    expect(minutesSince("not a time", now)).toBeNull();
    expect(minutesSince(null, now)).toBeNull();
  });
});

describe("buildFrontHud", () => {
  const withStats = (front: string[], stats: Record<string, number>) =>
    PropositionTreeSchema.parse({ ...fixture(front, []), stats });

  it("splits the bar by the server's counts and lists the Front in tree order", () => {
    const tree = withStats(["a1", "b1", "d1"], { total: 9, live: 5, proved: 1, refuted: 0, pruned: 0, total_done: 12, total_steps: 30 });
    const hud = buildFrontHud(tree);
    expect(hud).toMatchObject({ done: 12, steps: 30, live: 3, proved: 1, pruned: 0, total: 9 });
    expect(hud.segments).toEqual({ proved: 1, front: 3, waiting: 5, closed: 0 });
    expect(hud.markers.map((marker) => [marker.id, marker.label])).toEqual([["a1", "1.1"], ["b1", "2.1"], ["d1", "4.1"]]);
    expect(hud.markers[0]).toMatchObject({ title: "a1", done: 0, total: 1, lastActiveAt: "2026-12-10T00:10:00Z" });
  });

  it("counts pruned and refuted nodes as closed and never lets segments exceed the total", () => {
    const hud = buildFrontHud(withStats(["a1", "b1"], { total: 4, proved: 2, refuted: 1, pruned: 2, total_done: 0, total_steps: 0 }));
    expect(hud.segments).toEqual({ proved: 2, front: 0, waiting: 0, closed: 2 });
    expect(Object.values(hud.segments).reduce((sum, count) => sum + count, 0)).toBe(4);
  });

  it("counts unfinished nodes once across issue categories, compute and Front updates", () => {
    const row = { binding: "direct", identifier: "R-1", title: "Result",
      last_activity_at: "2026-12-10", comment_count: 0, run_count: 1 };
    const tree = PropositionTreeSchema.parse({
      ...fixture(["a"], []),
      nodes: fixture([], []).nodes.slice(0, 5).map((node, index) => ({
        ...node, status: ["proved", "refuted", "proved", "proved", "pruned"][index],
      })),
      stats: { total: 5, proved: 3, refuted: 1, pruned: 1, total_done: 4, total_steps: 4 },
      issue_activity: [
        { ...row, node_id: "root", issue_id: "1", status: "qa" },
        { ...row, node_id: "root", issue_id: "2", status: "todo" },
        { ...row, node_id: "a", issue_id: "3", status: "in_progress", active_task_ids: ["t"] },
        { ...row, node_id: "a1", issue_id: "4", status: "done", active_jobs: [{ id: "j", status: "running", workload: "test" }] },
        { ...row, node_id: "b", issue_id: "5", status: "accepted" },
        { ...row, node_id: "b1", issue_id: "6", status: "blocked" },
      ],
    });
    const { categoryOf } = buildIssueStatusCatalog(undefined);
    const work = buildNodeWork(tree, (key) => key === "qa" ? "in_review" : key === "accepted" ? "done" : categoryOf(key));
    expect(work.get("root")?.status).toBe("in_review");
    expect(work.get("a1")?.status).toBe("in_progress");
    expect(work.get("b")?.status).toBeUndefined();
    expect(work.has("b1")).toBe(false);
    expect(buildFrontHud(tree, work)).toMatchObject({
      completion: { complete: 1, planned: 4 },
      segments: { proved: 1, front: 1, waiting: 2, closed: 1 },
    });
  });

  it("has no markers and only waiting nodes for an empty Front", () => {
    const hud = buildFrontHud(withStats([], { total: 9 }));
    expect(hud.markers).toEqual([]);
    expect(hud.segments).toEqual({ proved: 0, front: 0, waiting: 9, closed: 0 });
  });

  it("skips Front ids the snapshot has no node for", () => {
    expect(buildFrontHud(withStats(["a1", "gone"], { total: 9 })).markers.map((marker) => marker.id)).toEqual(["a1"]);
  });
});

describe("outlineLabels", () => {
  it("numbers a single root's descendants by creation order", () => {
    const labels = outlineLabels(fixture([], []));
    expect(Object.fromEntries(labels)).toEqual({ root: "R", a: "1", a1: "1.1", b: "2", b1: "2.1", c: "3", d: "4", d1: "4.1", e: "5" });
  });
});

describe("nextFrontId", () => {
  const markers = [{ id: "a1" }, { id: "b1" }, { id: "d1" }];
  it("steps to the next marker and wraps", () => {
    expect(nextFrontId(markers, null)).toBe("a1");
    expect(nextFrontId(markers, "a1")).toBe("b1");
    expect(nextFrontId(markers, "d1")).toBe("a1");
    expect(nextFrontId(markers, "e")).toBe("a1");
    expect(nextFrontId([], "a1")).toBeNull();
  });
});
