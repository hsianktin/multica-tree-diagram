import { act, fireEvent, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useIssueSidebarToggle } from "./use-issue-sidebar-toggle";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function setup(following = false) {
  let resize: () => void = () => {};
  const disconnect = vi.fn();
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect = disconnect;
  });

  const group = document.createElement("div");
  group.getBoundingClientRect = () => new DOMRect(0, 0, 1000, 600);
  const composer = document.createElement("div");
  const scroller = document.createElement("div");
  const column = scroller.appendChild(document.createElement("div"));
  // jsdom drops valid mixed-unit min() expressions. Record the assignments
  // here and leave computed widths to the browser replay.
  for (const node of [column, composer]) {
    Object.defineProperty(node, "style", {
      value: { width: "", removeProperty(name: string) { if (name === "width") this.width = ""; } },
    });
  }
  scroller.getBoundingClientRect = () => new DOMRect(0, 40, 1000, 400);
  Object.defineProperties(scroller, { offsetWidth: { value: 1000 }, clientWidth: { value: 978 } });
  scroller.scrollTop = 300;
  let height = 280;
  for (const offset of [-150, 0, 120]) {
    const row = column.appendChild(document.createElement("li"));
    row.dataset.conversationRow = String(offset);
    row.getBoundingClientRect = () => new DOMRect(0, 40 + height + offset - scroller.scrollTop, 500, 100);
  }

  let percent = 0;
  const panelRef = { current: {
    getSize: () => ({ asPercentage: percent, inPixels: 17 }),
    isCollapsed: () => percent === 0,
    expand: () => { percent = 42; },
    collapse: () => { percent = 0; },
    resize: vi.fn(),
  } };
  const beginToggle = vi.fn();
  const view = renderHook(
    ({ open, motionEnabled, issueId }) => useIssueSidebarToggle({
      issueId, scroller, following, panelRef, beginToggle, motionEnabled, open,
    }),
    { initialProps: { open: false, motionEnabled: false, issueId: "a" } },
  );
  view.result.current.groupRef.current = group;
  view.result.current.composerRef.current = composer;
  function toggle(motionEnabled = true) {
    act(() => view.result.current.toggle());
    view.rerender({ open: percent > 0, motionEnabled, issueId: "a" });
  }
  return {
    ...view, toggle, column, composer, scroller, disconnect, beginToggle,
    grow: (delta: number) => { height += delta; resize(); },
  };
}

describe("issue sidebar toggle", () => {
  it("uses the restored target and both gutters, holds the visible row through late growth and releases on settle", () => {
    const view = setup();
    view.toggle();
    expect(view.column.style.width).toContain("558px");
    expect(view.composer.style.width).toContain("580px");
    view.grow(135);
    expect(view.scroller.scrollTop).toBe(435);
    view.toggle();
    expect(view.column.style.width).toContain("558px");
    view.toggle();
    expect(view.beginToggle.mock.calls).toEqual([[true], [false], [true]]);
    expect(view.disconnect).not.toHaveBeenCalled();
    view.rerender({ open: true, motionEnabled: false, issueId: "a" });
    expect(view.disconnect).toHaveBeenCalledOnce();
    expect(view.column.style.width).toBe("");
    expect(view.composer.style.width).toBe("");
    view.grow(50);
    expect(view.scroller.scrollTop).toBe(435);
  });

  it("retargets after the reader scrolls and yields immediately to a drag", () => {
    const view = setup();
    view.toggle();
    view.scroller.scrollTop = 425;
    fireEvent.scroll(view.scroller);
    view.grow(45);
    expect(view.scroller.scrollTop).toBe(470);
    view.result.current.onLayoutChange({ sidebar: 45, content: 55 });
    expect(view.column.style.width).toBe("");
    expect(view.disconnect).toHaveBeenCalledOnce();
  });

  it("leaves the bottom pin to conversation scroll and cancels on issue switch", () => {
    const view = setup(true);
    view.toggle();
    view.grow(75);
    expect(view.scroller.scrollTop).toBe(300);
    view.rerender({ open: true, motionEnabled: true, issueId: "b" });
    expect(view.column.style.width).toBe("");
    expect(view.disconnect).toHaveBeenCalledOnce();
  });

  it("releases fixed widths when the Pin transition owns the conversation layout", () => {
    const view = setup();
    view.toggle();
    expect(view.column.style.width).toContain("558px");
    act(() => view.result.current.toggle(false));
    expect(view.beginToggle.mock.calls).toEqual([[true], [false]]);
    expect(view.column.style.width).toBe("");
    expect(view.composer.style.width).toBe("");
    expect(view.disconnect).toHaveBeenCalledOnce();
  });

  it("does not hold widths under reduced motion", () => {
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
    const view = setup();
    view.toggle(false);
    expect(view.column.style.width).toBe("");
    expect(view.composer.style.width).toBe("");
    expect(view.disconnect).toHaveBeenCalledOnce();
  });

  it("clears pending alignment on unmount", () => {
    const view = setup();
    view.toggle();
    view.unmount();
    view.grow(100);
    expect(view.disconnect).toHaveBeenCalledOnce();
    expect(view.scroller.scrollTop).toBe(300);
    expect(view.column.style.width).toBe("");
  });
});
