/**
 * Keeps a top bar clear of the desktop client's window buttons.
 *
 * The demo1 Electron wrapper publishes the widths of its overlaid window
 * controls and menu on the root. Its title-bar probe can miss a bar that moves
 * into that area without a DOM change: a sidebar transition, a preview sliding
 * in. Each bar measures itself instead. Pass the result as a ref; `gutter` is
 * the bar's own right padding.
 */
export function clearWindowControls(gutter: string) {
  return (header: HTMLElement | null) => {
    if (!header) return;
    const root = document.documentElement;
    const applyInset = () => {
      const controls = root.style.getPropertyValue("--mc-controls");
      if (!controls) return;

      const menu = root.style.getPropertyValue("--mc-button");
      const frameWidth = (parseFloat(controls) || 0) + (parseFloat(menu) || 0);
      const reserved = frameWidth + 8;
      const { right, top } = header.getBoundingClientRect();
      // A bar measured mid-slide is still past the window edge, so cap the inset
      // at what it needs once it rests against that edge.
      const inset = top < 48 && frameWidth > 0 && !root.classList.contains("mc-fullscreen")
        ? Math.min(reserved, Math.max(0, Math.ceil(right - (window.innerWidth - reserved))))
        : 0;
      // Override the wrapper's probe-based padding, which is also important.
      header.style.setProperty("padding-right", `max(${gutter}, ${inset}px)`, "important");
    };

    const resize = new ResizeObserver(applyInset);
    const frame = new MutationObserver(applyInset);
    resize.observe(header, { box: "border-box" });
    frame.observe(root, { attributes: true, attributeFilter: ["class", "style"] });
    window.addEventListener("resize", applyInset);
    applyInset();
    return () => {
      resize.disconnect();
      frame.disconnect();
      window.removeEventListener("resize", applyInset);
      header.style.removeProperty("padding-right");
    };
  };
}
