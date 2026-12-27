import { useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useConversationScroll } from "./use-conversation-scroll";

const VIEWPORT = 100;
let height = 0;
let resize: () => void;
let scroll: ReturnType<typeof useConversationScroll>;
let keys = 0;
let key = "";

function Harness({ restoreKey = key, ...props }: { restoreKey?: string; ready?: boolean; disabled?: boolean; overrideTop?: number }) {
  const [el, setEl] = useState<HTMLElement | null>(null);
  scroll = useConversationScroll({ ready: true, ...props, restoreKey, scrollContainerEl: el });
  return (
    <div data-testid="scroller" ref={(node) => {
      if (node && !Object.hasOwn(node, "scrollHeight")) {
        let top = 0;
        Object.defineProperties(node, {
          clientHeight: { get: () => VIEWPORT },
          scrollHeight: { get: () => height },
          // Browsers clamp; jsdom does not.
          scrollTop: { get: () => top, set: (value: number) => { top = Math.max(0, Math.min(value, height - VIEWPORT)); } },
        });
      }
      setEl(node);
    }}><div /></div>
  );
}

const top = () => screen.getByTestId("scroller").scrollTop;
function scrollTo(value: number) {
  const el = screen.getByTestId("scroller");
  el.scrollTop = value;
  fireEvent.scroll(el);
}
function grow(by: number) {
  height += by;
  act(() => resize());
}

beforeEach(() => {
  height = 1000;
  key = `issue-${++keys}`;
  vi.stubGlobal("requestAnimationFrame", (run: FrameRequestCallback) => setTimeout(() => run(0), 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: () => void) { resize = callback; }
    observe() {}
    disconnect() {}
  });
});
afterEach(() => vi.unstubAllGlobals());

describe("useConversationScroll", () => {
  it("opens at the latest message and follows new ones", () => {
    render(<Harness />);
    expect(top()).toBe(900);
    grow(300);
    expect(top()).toBe(1200);
    expect(scroll.atEnd).toBe(true);
  });

  it("stops following once the reader scrolls up, until they return", () => {
    render(<Harness />);
    scrollTo(400);
    expect(scroll.atEnd).toBe(false);
    grow(300);
    expect(top()).toBe(400);

    act(() => scroll.scrollToEnd());
    expect(top()).toBe(1200);
    grow(100);
    expect(top()).toBe(1300);
  });

  it("does not mistake growth during its own scroll for the reader leaving", () => {
    render(<Harness />);
    height += 500; // Grew before the scroll event of the last pin arrived.
    fireEvent.scroll(screen.getByTestId("scroller"));
    expect(scroll.atEnd).toBe(true);
  });

  it("keeps following when a sidebar reversal rewraps rows before the pin's scroll event", () => {
    render(<Harness />);
    grow(-300); // The wider column briefly clamps the bottom to 600.
    expect(top()).toBe(600);
    height += 300;
    // Scroll anchoring moves down, but still short of the original 900.
    scrollTo(800);
    grow(150); // A live reply arrives.
    expect(top()).toBe(1050);
    expect(scroll.atEnd).toBe(true);
  });

  it("releases when the reader scrolls up before a resize pin's scroll event", () => {
    render(<Harness />);
    grow(300);
    scrollTo(1100); // Up from the new bottom, still below the old one.
    grow(150);
    expect(top()).toBe(1100);
    expect(scroll.atEnd).toBe(false);
  });

  it("returns to where the reader was, per issue", () => {
    const first = render(<Harness />);
    scrollTo(400);
    first.rerender(<Harness restoreKey={`${key}-b`} />);
    expect(top()).toBe(900);
    first.unmount();
    render(<Harness />);
    expect(top()).toBe(400);
  });

  it("returns to the end, not the old offset, when messages arrived while away", () => {
    const first = render(<Harness />);
    fireEvent.scroll(screen.getByTestId("scroller"));
    first.unmount();
    height = 1500;
    render(<Harness overrideTop={900} />);
    expect(top()).toBe(1400);
  });

  it("prefers the platform's offset over its own", () => {
    const first = render(<Harness />);
    scrollTo(400);
    first.unmount();
    render(<Harness overrideTop={450} />);
    expect(top()).toBe(450);
  });

  it("waits for content, and leaves the first scroll to a deep link", () => {
    const view = render(<Harness ready={false} />);
    expect(top()).toBe(0);
    view.rerender(<Harness ready disabled />);
    grow(100);
    expect(top()).toBe(0);
    expect(scroll.atEnd).toBe(false);
  });
});
