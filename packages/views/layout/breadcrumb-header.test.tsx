import { act, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { BreadcrumbHeader } from "./breadcrumb-header";

afterEach(() => {
  const root = document.documentElement;
  root.style.removeProperty("--mc-controls");
  root.style.removeProperty("--mc-button");
  root.classList.remove("mc-fullscreen");
  vi.unstubAllGlobals();
});

it("keeps the browser's default gutter without an Electron overlay", () => {
  render(<BreadcrumbHeader segments={[]} leaf="Issue" actions={<button>Pin</button>} />);

  expect(screen.getByRole("banner").style.paddingRight).toBe("");
});

it("reserves Electron's menu and window controls as the detail pane resizes", async () => {
  const root = document.documentElement;
  root.style.setProperty("--mc-controls", "113px");
  root.style.setProperty("--mc-button", "40px");
  let resized: ResizeObserverCallback | undefined;
  vi.stubGlobal("ResizeObserver", class {
    constructor(callback: ResizeObserverCallback) {
      resized = callback;
    }
    observe() {}
    disconnect() {}
  });

  render(<BreadcrumbHeader segments={[]} leaf="Project" actions={<button>Pin</button>} />);
  const header = screen.getByRole("banner");
  const bounds = vi.spyOn(header, "getBoundingClientRect");
  const resizeTo = (right: number, top = 0) => {
    bounds.mockReturnValue(DOMRect.fromRect({ x: right - 400, y: top, width: 400, height: 48 }));
    resized?.([], {} as ResizeObserver);
  };

  resizeTo(window.innerWidth - 260);
  expect(header.style.paddingRight).toContain(", 0px)");
  resizeTo(window.innerWidth - 40);
  expect(header.style.paddingRight).toContain(", 121px)");
  resizeTo(window.innerWidth);
  expect(header.style.paddingRight).toContain(", 161px)");
  // A preview sliding in is measured while it is still past the window edge.
  resizeTo(window.innerWidth + 400);
  expect(header.style.paddingRight).toContain(", 161px)");
  await act(async () => {
    root.classList.add("mc-fullscreen");
  });
  expect(header.style.paddingRight).toContain(", 0px)");

  root.classList.remove("mc-fullscreen");
  resizeTo(window.innerWidth, 48);
  expect(header.style.paddingRight).toContain(", 0px)");
});
