// Spatial navigation for the Projects gallery: from the focused capsule, pick the
// nearest capsule in a direction, the way arrow keys should move across shelves. Pure
// geometry so it can be tested without a layout engine.

export type NavDirection = "up" | "down" | "left" | "right";

export interface NavRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * Index of the best candidate in `direction` from `from`, or -1.
 *
 * Candidates must lie beyond the current element's edge in that direction.
 * Distance along the direction counts once; misalignment across it counts
 * three times, and zero when the two overlap on that axis — so moving down
 * from a shelf lands on the card underneath, not on the closest corner.
 * Left and right stay on the current row: at a shelf's end they stop.
 */
export function pickNext(from: NavRect, candidates: NavRect[], direction: NavDirection): number {
  const horizontal = direction === "left" || direction === "right";
  const sign = direction === "right" || direction === "down" ? 1 : -1;
  const fromStart = horizontal ? from.left : from.top;
  const fromEnd = fromStart + (horizontal ? from.width : from.height);
  const fromCrossStart = horizontal ? from.top : from.left;
  const fromCrossEnd = fromCrossStart + (horizontal ? from.height : from.width);

  let best = -1;
  let bestScore = Infinity;
  candidates.forEach((c, i) => {
    const start = horizontal ? c.left : c.top;
    const end = start + (horizontal ? c.width : c.height);
    const crossStart = horizontal ? c.top : c.left;
    const crossEnd = crossStart + (horizontal ? c.height : c.width);

    // Must be past our leading edge (1px slack for sub-pixel layouts).
    const primary = sign > 0 ? start - fromEnd : fromStart - end;
    if (primary < -1) return;
    if (start === fromStart && end === fromEnd && crossStart === fromCrossStart) return;

    const overlap = Math.min(crossEnd, fromCrossEnd) - Math.max(crossStart, fromCrossStart);
    if (horizontal && overlap <= 0) return;
    const cross = overlap > 0
      ? 0
      : Math.abs((crossStart + crossEnd) / 2 - (fromCrossStart + fromCrossEnd) / 2);
    const score = Math.max(0, primary) + cross * 3;
    if (score < bestScore) {
      bestScore = score;
      best = i;
    }
  });
  return best;
}
