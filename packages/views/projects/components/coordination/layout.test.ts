// @vitest-environment node
import { expect, it } from "vitest";
import { orderConversations, type CoordinationConversation } from "@multica/core/projects/coordination";
import { arc, clampDomain, cut, hub, HOUR, LIMITS, lines, presetDomain, route, ticks, tickStep, type Box } from "./layout";

const conversation = (id: string, parent_id?: string, kind: CoordinationConversation["kind"] = "issue"): CoordinationConversation =>
  ({ id, kind, title: id, parent_id, depends_on: [], opened_at: undefined });
const project = (issues: number) => orderConversations([
  conversation("pm", undefined, "manager"),
  // Every third issue starts a chain, so grandchildren are covered too.
  ...Array.from({ length: issues }, (_, i) => conversation(`i${i}`, i % 3 ? `i${i - 1}` : undefined)),
]);
const overlaps = (boxes: Box[]) => boxes.flatMap((a, i) => boxes.slice(i + 1).filter((b) =>
  a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h));

it.each([1, 12, 80, 160])("places every one of %i issues around the manager without overlap", (count) => {
  for (const width of [660, 1000, 1400]) {
    const rows = project(count);
    const { boxes, height } = hub(rows, width);
    expect(boxes.size).toBe(rows.length);
    expect(overlaps([...boxes.values()])).toEqual([]);
    for (const box of boxes.values()) {
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.w).toBeLessThanOrEqual(width);
      expect(box.y).toBeGreaterThanOrEqual(0);
      expect(box.y + box.h).toBeLessThanOrEqual(height);
    }
  }
});

it("keeps names readable in a deep chain and arcs inside a phone", () => {
  const deep = orderConversations(Array.from({ length: 40 }, (_, i) => conversation(`d${i}`, i ? `d${i - 1}` : undefined)));
  const { boxes, height } = lines(deep, { width: 220, height: 54, indent: 16 });
  const all = [...boxes.values()];
  expect(Math.min(...all.map((b) => b.w))).toBeGreaterThan(150);
  for (const [a, b] of [[all[0]!, all.at(-1)!], [all.at(-1)!, all[0]!]] as const) {
    expect(Math.max(...arc(a, b, 358, height).map((p) => p.x))).toBeLessThanOrEqual(358);
  }
});

it("ends a cut line on the way to its target", () => {
  const curve = route({ x: 0, y: 0, w: 100, h: 60 }, { x: 300, y: 0, w: 100, h: 60 });
  expect(curve[3].x).toBe(300);
  const end = cut(curve, 0.5)[3];
  expect(end.x).toBeGreaterThan(100);
  expect(end.x).toBeLessThan(300);
});

it("clamps the period and puts ticks on round times", () => {
  expect(clampDomain([-1e12, 0])[0]).toBe(LIMITS[0]);
  const narrow = clampDomain([-1000, 0]);
  expect(narrow[1] - narrow[0]).toBe(HOUR / 2);
  const now = new Date(2026, 11, 27, 10, 30).getTime();
  const domain = presetDomain(24);
  const scale = 800 / (domain[1] - domain[0]);
  const times = ticks(domain, now, tickStep(scale));
  expect((times[1]! - times[0]!) * scale).toBeGreaterThan(100);
  expect(times.length).toBeGreaterThan(1);
  expect(times.every((t) => new Date(t).getMinutes() === 0 && t <= now + HOUR)).toBe(true);
});
