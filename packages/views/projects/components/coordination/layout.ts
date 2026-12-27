import type { CoordinationConversation } from "@multica/core/projects/coordination";

/** Geometry only. What gets drawn is decided in core/projects/coordination. */
export type Row = { conversation: CoordinationConversation; depth: number };
export type Box = { x: number; y: number; w: number; h: number };
export type Point = { x: number; y: number };
export type Curve = [Point, Point, Point, Point];
/** Start and end of the visible period, in ms relative to now. */
export type Domain = [number, number];

export const HOUR = 3_600_000;
export const CARD_H = 60;
const MIN_SPAN = HOUR / 2;
/** Room on the right for lines between two cards of the last column. */
const GUTTER = 44;
const GAP = 22;

export const LIMITS: Domain = [-168 * HOUR, 0.4 * HOUR];

export function clampDomain([a, b]: Domain): Domain {
  const [lo, hi] = LIMITS;
  const span = Math.min(hi - lo, Math.max(MIN_SPAN, b - a));
  const start = Math.min(hi - span, Math.max(lo, a));
  return [start, start + span];
}
export const presetDomain = (hours: number) => clampDomain([-hours * HOUR, hours * HOUR * 0.015]);

/** One conversation per line, as in the timeline. A phone's topology uses it too. */
export function lines(rows: Row[], { width, height, indent }: { width: number; height: number; indent: number }) {
  const boxes = new Map<string, Box>();
  rows.forEach(({ conversation, depth }, i) => {
    // A long parent chain must not push the name out of its column.
    const x = Math.min(depth * indent, width * 0.3);
    boxes.set(conversation.id, { x, y: i * height + 2, w: width - x, h: height - 4 });
  });
  return { boxes, height: rows.length * height + 4 };
}

/** The manager in the middle, its issues beside it, everything below those outside. */
export function hub(rows: Row[], width: number) {
  const w = Math.min(190, Math.max(112, width * 0.15));
  const at = (column: number) => 8 + ((width - 16 - GUTTER - w) * column) / 4;
  const branches: { root: string; rest: string[] }[] = [];
  let manager: string | undefined;
  for (const { conversation, depth } of rows) {
    if (conversation.kind === "manager") manager ??= conversation.id;
    else if (depth === 0 || !branches.length) branches.push({ root: conversation.id, rest: [] });
    else branches.at(-1)!.rest.push(conversation.id);
  }
  const step = CARD_H + GAP;
  const sides: (typeof branches)[] = [[], []];
  const load = [0, 0];
  for (const branch of branches) {
    const side = load[1]! < load[0]! ? 1 : 0;
    sides[side]!.push(branch);
    load[side]! += Math.max(1, branch.rest.length);
  }
  const height = Math.max(...load, 2) * step + 16;
  const boxes = new Map<string, Box>();
  sides.forEach((side, right) => {
    let y = (height - load[right]! * step) / 2;
    for (const { root, rest } of side) {
      const span = Math.max(1, rest.length);
      boxes.set(root, { x: at(right ? 3 : 1), y: y + ((span - 1) * step + GAP) / 2, w, h: CARD_H });
      rest.forEach((id, i) => boxes.set(id, { x: at(right ? 4 : 0), y: y + i * step + GAP / 2, w, h: CARD_H }));
      y += span * step;
    }
  });
  // In the middle, but never below the first screen of a long project.
  if (manager) boxes.set(manager, { x: at(2), y: Math.min((height - CARD_H) / 2, 280), w, h: CARD_H });
  return { boxes, height };
}

/** Leave and arrive on facing sides. The two directions of one pair run side by side. */
export function route(a: Box, b: Box, lead?: "a" | "b"): Curve {
  const [ca, cb] = [a.x + a.w / 2, b.x + b.w / 2];
  // A line that skips a column would run behind the cards in it, so it leaves
  // the leading card through its free top or bottom instead.
  if (Math.abs(ca - cb) > a.w * 2.2 && Math.abs(a.y - b.y) > a.h * 0.8) {
    const first = lead ? lead === "a" : ca < cb;
    const [from, to] = first ? [a, b] : [b, a];
    const right = to.x > from.x;
    const p = { x: from.x + from.w / 2 + (first ? 7 : -7), y: to.y > from.y ? from.y + from.h : from.y };
    const q = { x: right ? to.x : to.x + to.w, y: to.y + to.h / 2 + (first ? -7 : 7) };
    const curve: Curve = [p, { x: p.x, y: q.y }, { x: (p.x + q.x) / 2, y: q.y }, q];
    return first ? curve : [curve[3], curve[2], curve[1], curve[0]];
  }
  if (Math.abs(ca - cb) < a.w * 0.6) {
    const down = a.y < b.y ? 1 : -1;
    const p = { x: a.x + a.w, y: a.y + a.h / 2 + 6 * down };
    const q = { x: b.x + b.w, y: b.y + b.h / 2 - 6 * down };
    const bulge = Math.min(GUTTER - 6, 26 + Math.abs(a.y - b.y) * 0.08) + (down > 0 ? 0 : 10);
    return [p, { x: p.x + bulge, y: p.y }, { x: q.x + bulge, y: q.y }, q];
  }
  const right = ca < cb;
  const shift = right ? -7 : 7;
  const p = { x: right ? a.x + a.w : a.x, y: a.y + a.h / 2 + shift };
  const q = { x: right ? b.x : b.x + b.w, y: b.y + b.h / 2 + shift };
  const mid = (q.x - p.x) / 2;
  return [p, { x: p.x + mid, y: p.y }, { x: q.x - mid, y: q.y }, q];
}

/** An arc beside a list, farther out the longer it is. */
export function arc(a: Box, b: Box, width: number, height: number): Curve {
  const down = a.y < b.y ? 1 : -1;
  const p = { x: a.x + a.w + 4, y: a.y + a.h / 2 + 4 * down };
  const q = { x: b.x + b.w + 4, y: b.y + b.h / 2 - 4 * down };
  const edge = Math.max(p.x, q.x);
  const bulge = edge + 14 + (Math.abs(a.y - b.y) / height) * (width - edge - 22) + (down > 0 ? 0 : 8);
  return [p, { x: bulge, y: p.y }, { x: bulge, y: q.y }, q];
}

const mix = (a: Point, b: Point, t: number) => ({ x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t });
/** The first part of a curve, for a line that ends where the record ends. */
export function cut([a, b, c, d]: Curve, t: number): Curve {
  const [ab, bc, cd] = [mix(a, b, t), mix(b, c, t), mix(c, d, t)];
  const [abc, bcd] = [mix(ab, bc, t), mix(bc, cd, t)];
  return [a, ab, abc, mix(abc, bcd, t)];
}
export const pathOf = ([a, b, c, d]: Curve) =>
  `M${a.x.toFixed(1)} ${a.y.toFixed(1)}C${[b, c, d].map((p) => `${p.x.toFixed(1)} ${p.y.toFixed(1)}`).join(" ")}`;
export const arrowhead = (x: number, y: number, angle: number, size = 4.5) =>
  `M${x} ${y}l${-size * 1.7 * Math.cos(angle) - size * Math.sin(angle)} ${-size * 1.7 * Math.sin(angle) + size * Math.cos(angle)}l${2 * size * Math.sin(angle)} ${-2 * size * Math.cos(angle)}z`;

/** Round steps with room for a label each. `scale` is px per ms. */
export const tickStep = (scale: number) =>
  [0.25, 0.5, 1, 2, 3, 6, 12, 24, 48].map((h) => h * HOUR).find((step) => step * scale >= 116) ?? 48 * HOUR;

/** Round local clock times inside a period around now, in absolute ms. */
export function ticks([a, b]: Domain, now: number, step: number) {
  const zone = new Date(now + a).getTimezoneOffset() * 60_000;
  const out: number[] = [];
  for (let t = Math.ceil((now + a - zone) / step) * step + zone; t < now + b; t += step) out.push(t);
  return out;
}
