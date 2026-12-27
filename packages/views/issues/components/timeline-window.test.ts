// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  TIMELINE_WINDOW_MIN_ITEMS,
  TIMELINE_WINDOW_STEP,
  earlierWindowStart,
  effectiveWindowStart,
  timelineWindowStart,
} from "./timeline-window";

const items = (n: number) => Array.from({ length: n }, (_, i) => ({ id: `i${i}` }));

describe("timelineWindowStart", () => {
  it("renders a short timeline whole", () => {
    expect(timelineWindowStart(items(TIMELINE_WINDOW_MIN_ITEMS), undefined)).toBe(0);
  });

  it("opens a long timeline on its newest window", () => {
    expect(timelineWindowStart(items(455), undefined)).toBe(455 - TIMELINE_WINDOW_STEP);
  });

  it("holds the revealed anchor as items arrive", () => {
    const before = items(100);
    const anchor = before[60]!.id;
    expect(timelineWindowStart(before, anchor)).toBe(60);
    expect(timelineWindowStart(items(130), anchor)).toBe(60);
  });

  it("falls back to the newest window when the anchor is gone", () => {
    expect(timelineWindowStart(items(100), "deleted")).toBe(100 - TIMELINE_WINDOW_STEP);
  });
});

describe("earlierWindowStart", () => {
  it("steps back and stops at the first item", () => {
    expect(earlierWindowStart(100)).toBe(100 - TIMELINE_WINDOW_STEP);
    expect(earlierWindowStart(10)).toBe(0);
  });
});

describe("effectiveWindowStart", () => {
  it("renders everything while find is open", () => {
    expect(effectiveWindowStart(400, { findOpen: true, targetIndex: -1 })).toBe(0);
  });

  it("widens to an older deep-link target and ignores a newer one", () => {
    expect(effectiveWindowStart(400, { findOpen: false, targetIndex: 12 })).toBe(12);
    expect(effectiveWindowStart(400, { findOpen: false, targetIndex: 420 })).toBe(400);
  });
});
