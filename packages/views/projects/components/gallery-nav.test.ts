import { describe, expect, it } from "vitest";
import { pickNext, type NavRect } from "./gallery-nav";

const r = (left: number, top: number, width = 100, height = 50): NavRect => ({ left, top, width, height });

describe("pickNext", () => {
  // Two shelves: row 0 at y=0, row 1 at y=100.
  const grid = [r(0, 0), r(120, 0), r(240, 0), r(0, 100), r(120, 100), r(240, 100)];

  it("moves along a shelf", () => {
    expect(pickNext(grid[0]!, grid, "right")).toBe(1);
    expect(pickNext(grid[1]!, grid, "left")).toBe(0);
    expect(pickNext(grid[2]!, grid, "right")).toBe(-1);
  });

  it("stops at the end of a shelf instead of wrapping to another row", () => {
    const rows = [r(0, 0), r(0, 100), r(400, 100)];
    expect(pickNext(rows[0]!, rows, "right")).toBe(-1);
  });

  it("drops to the card underneath, not the nearest corner", () => {
    expect(pickNext(grid[1]!, grid, "down")).toBe(4);
    expect(pickNext(grid[5]!, grid, "up")).toBe(2);
    expect(pickNext(grid[3]!, grid, "down")).toBe(-1);
  });

  it("prefers alignment over raw distance when nothing overlaps", () => {
    const from = r(500, 0);
    const candidates = [r(0, 80), r(520, 300)];
    expect(pickNext(from, candidates, "down")).toBe(1);
  });

  it("reaches a wide button row from a card", () => {
    const button = r(0, 0, 300, 40);
    const cards = [button, r(400, 100), r(10, 100)];
    expect(pickNext(cards[1]!, cards, "up")).toBe(0);
  });
});
