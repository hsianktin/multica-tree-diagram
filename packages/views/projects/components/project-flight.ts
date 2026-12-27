// Animates a project cover from Home back to its capsule in Projects.

const FLIGHT_MS = 640;
const EASE = "cubic-bezier(0.2, 0.8, 0.2, 1)";
// Above the page and the app's overlays, below the desktop client's window
// buttons (2147483000) and dialogs opened later.
const PLANE_Z = "2147482990";

export interface FlightRect {
  left: number;
  top: number;
  width: number;
  height: number;
  radius: number;
}

export function rectOf(el: Element, radius: number): FlightRect {
  const r = el.getBoundingClientRect();
  return { left: r.left, top: r.top, width: r.width, height: r.height, radius };
}

function reducedMotion() {
  return typeof window !== "undefined" && !!window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
}

/** A gallery capsule (see ProjectGallery). */
function capsuleSelector(projectId: string) {
  return `[data-project-capsule="${projectId}"]`;
}

/**
 * Resolve once `selector` has painted (images decoded) and the page has
 * stopped rendering around it, or null after `timeout`. Flying while the new
 * page is still mounting makes the picture stutter; waiting a beat for an
 * idle main thread keeps the motion on clean frames.
 */
function whenPainted(selector: string, timeout: number): Promise<HTMLElement | null> {
  const start = performance.now();
  return new Promise((resolve) => {
    const tick = () => {
      const el = document.querySelector<HTMLElement>(selector);
      const img = el?.querySelector("img");
      if (el && el.getBoundingClientRect().height > 0 && (!img || img.complete)) {
        const settle = window.requestIdleCallback ?? ((cb: () => void) => window.setTimeout(cb, 120));
        return settle(() => requestAnimationFrame(() => resolve(el)), { timeout: 400 });
      }
      if (performance.now() - start > timeout) return resolve(null);
      requestAnimationFrame(tick);
    };
    tick();
  });
}

function frame(r: FlightRect) {
  return { left: `${r.left}px`, top: `${r.top}px`, width: `${r.width}px`, height: `${r.height}px`, borderRadius: `${r.radius}px` };
}

/** Put the picture up at `at`; it stays there until it is flown. */
function lift(src: string | null, at: FlightRect) {
  const plane = document.createElement("div");
  plane.setAttribute("aria-hidden", "true");
  Object.assign(plane.style, {
    position: "fixed",
    zIndex: PLANE_Z,
    overflow: "hidden",
    pointerEvents: "none",
    background: "var(--muted, #1a1d25)",
    boxShadow: "0 24px 60px -20px rgba(0,0,0,0.45)",
    ...frame(at),
  });
  if (src) {
    const img = document.createElement("img");
    img.src = src;
    img.alt = "";
    img.decoding = "async";
    Object.assign(img.style, { width: "100%", height: "100%", objectFit: "cover", display: "block" });
    plane.appendChild(img);
  }
  document.body.appendChild(plane);
  return plane;
}

/** Fly `plane` from where it is to `to`, then let the page's own copy take over. */
async function land(plane: HTMLElement, from: FlightRect, to: FlightRect) {
  Object.assign(plane.style, frame(to));
  if (!reducedMotion()) {
    await plane.animate([frame(from), frame(to)], { duration: FLIGHT_MS, easing: EASE }).finished;
    await plane.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 140 }).finished;
  }
  plane.remove();
}

async function dissolve(plane: HTMLElement) {
  if (!reducedMotion()) await plane.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 200 }).finished;
  plane.remove();
}

/** Banner → capsule. Call it, then navigate to the Projects gallery. */
export function flyToCapsule(projectId: string, banner: Element, cover: string | null) {
  if (!cover) return;
  const from = rectOf(banner, 0);
  const plane = lift(cover, from);
  void whenPainted(capsuleSelector(projectId), 3000).then((capsule) => {
    if (!capsule) return dissolve(plane);
    capsule.scrollIntoView({ inline: "center", block: "nearest" });
    return land(plane, from, rectOf(capsule, 14));
  });
}
