import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen } from "@testing-library/react";

vi.mock("../i18n", async () => {
  const editor = (await import("../locales/en/editor.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof editor) => string) => select(editor),
    }),
  };
});

vi.mock("./code-block-static", () => ({
  CodeBlockStatic: ({ body }: { body: string }) => (
    <pre data-testid="code-block-static">{body}</pre>
  ),
}));

import { VizBlock } from "./viz-block";
import { VIZ_HEIGHT_MESSAGE, VIZ_MAX_HEIGHT_PX, VIZ_THEME_MESSAGE } from "./viz-document";

// Parsing, clamping and the stylesheet live in viz-document.test.ts; this
// suite covers the wiring: sandbox, height bridge, theme push, source toggle.

afterEach(() => {
  document.documentElement.classList.remove("dark");
  vi.restoreAllMocks();
});

function frame(): HTMLIFrameElement {
  const el = document.querySelector("iframe");
  if (!el) throw new Error("no iframe");
  return el;
}

function postFrom(source: Window | null, data: unknown) {
  act(() => {
    window.dispatchEvent(new MessageEvent("message", { data, source }));
  });
}

describe("VizBlock", () => {
  it("renders a sandboxed, borderless frame with the themed document", () => {
    render(<VizBlock source='<div class="card">cells</div>' language="viz" />);
    const el = frame();
    expect(el.getAttribute("sandbox")).toBe("allow-scripts");
    expect(el.getAttribute("title")).toBe("Visual block");
    const srcdoc = el.getAttribute("srcdoc") ?? "";
    expect(srcdoc).toContain('<div class="card">cells</div>');
    expect(srcdoc).toContain('<html data-theme="light">');
  });

  it("builds a dark document under a dark host", () => {
    document.documentElement.classList.add("dark");
    render(<VizBlock source="<svg></svg>" language="svg" />);
    expect(frame().getAttribute("srcdoc")).toContain('<html data-theme="dark">');
    expect(frame().style.colorScheme).toBe("dark");
  });

  it("follows height messages from its own frame only", () => {
    render(<VizBlock source="<p>a</p>" language="viz" />);
    const el = frame();
    postFrom(el.contentWindow, { type: VIZ_HEIGHT_MESSAGE, height: 333 });
    expect(el.style.height).toBe("333px");

    // Another window posting the same shape is ignored.
    postFrom(window, { type: VIZ_HEIGHT_MESSAGE, height: 999 });
    expect(el.style.height).toBe("333px");

    postFrom(el.contentWindow, { type: VIZ_HEIGHT_MESSAGE, height: 1e9 });
    expect(el.style.height).toBe(`${VIZ_MAX_HEIGHT_PX}px`);
  });

  it("pushes a theme switch to the mounted frame without rebuilding it", async () => {
    render(<VizBlock source="<p>b</p>" language="viz" />);
    const el = frame();
    const before = el.getAttribute("srcdoc");
    const post = vi.fn();
    Object.defineProperty(el, "contentWindow", { value: { postMessage: post }, configurable: true });

    await act(async () => {
      document.documentElement.classList.add("dark");
      await Promise.resolve();
    });

    expect(post).toHaveBeenCalled();
    const [message] = post.mock.calls.at(-1)!;
    expect(message).toMatchObject({ type: VIZ_THEME_MESSAGE, dark: true });
    expect(frame().getAttribute("srcdoc")).toBe(before);
    expect(frame().style.colorScheme).toBe("dark");
  });

  it("toggles to source and back", () => {
    render(<VizBlock source="<p>src</p>" language="viz" />);
    fireEvent.click(screen.getByTitle("Show source"));
    expect(screen.getByTestId("code-block-static").textContent).toBe("<p>src</p>");
    expect(document.querySelector("iframe")).toBeNull();
    fireEvent.click(screen.getByTitle("Show preview"));
    expect(document.querySelector("iframe")).toBeTruthy();
  });
});
