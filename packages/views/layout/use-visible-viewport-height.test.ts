import { describe, expect, it } from "vitest";
import { measureVisibleHeight } from "./use-visible-viewport-height";

const win = (innerHeight: number, clientHeight: number) => ({
  innerHeight,
  document: { documentElement: { clientHeight } },
});

describe("measureVisibleHeight", () => {
  it("takes the smaller of innerHeight and the root clientHeight", () => {
    expect(measureVisibleHeight(win(800, 760))).toBe(760);
    expect(measureVisibleHeight(win(700, 760))).toBe(700);
  });
  it("ignores zero readings and gives up when nothing is usable", () => {
    expect(measureVisibleHeight(win(0, 740))).toBe(740);
    expect(measureVisibleHeight(win(0, 0))).toBeNull();
  });
});
