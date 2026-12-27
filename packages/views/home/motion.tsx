import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { cn } from "@multica/ui/lib/utils";

const reduced = () =>
  typeof matchMedia !== "function" || matchMedia("(prefers-reduced-motion: reduce)").matches;

// Animates to the height of its content, so a list keeps growing while a row inside it opens.
// (Collapsible pins a measured pixel height, which clips nested lists.) A CSS transition turns
// back from the height on screen, and closed content is unmounted once it has gone.
export function Fold({ open, children }: { open: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [mounted, setMounted] = useState(open);
  const [tall, setTall] = useState(open);
  if (open && !mounted) setMounted(true);
  useLayoutEffect(() => {
    // Commit the closed height first, or newly mounted content would open without a transition.
    if (open) void ref.current?.offsetHeight;
    setTall(open);
  }, [open]);
  useEffect(() => {
    if (!open && !tall && !ref.current?.getAnimations?.().length) setMounted(false);
  }, [open, tall]);
  return (
    <div
      ref={ref}
      data-home-fold
      inert={!open}
      className={cn(
        "grid grid-cols-[minmax(0,1fr)] motion-safe:transition-[grid-template-rows,opacity] motion-safe:duration-240 motion-safe:ease-[cubic-bezier(.22,1,.36,1)]",
        tall ? "grid-rows-[1fr]" : "grid-rows-[0fr] opacity-0",
      )}
      onTransitionEnd={(e) => {
        if (e.target === e.currentTarget && !open) setMounted(false);
      }}
    >
      {mounted && <div className="min-h-0 overflow-clip [overflow-clip-margin:3px]">{children}</div>}
    </div>
  );
}

// Keep the pressed control under the pointer while content next to it closes. At the end of the
// page the browser would otherwise clamp the scroll position and pull everything down.
export function useSteadyScroll(root: RefObject<HTMLElement | null>, body: RefObject<HTMLElement | null>) {
  const stop = useRef<() => void>(() => {});
  useEffect(() => () => stop.current(), []);
  const release = useCallback(() => {
    const el = root.current;
    const inner = body.current;
    if (!el || !inner?.style.minHeight) return;
    const needed = el.scrollTop + el.clientHeight;
    if (needed < parseFloat(inner.style.minHeight)) inner.style.minHeight = needed + "px";
  }, [root, body]);
  const hold = useCallback(
    (anchor: HTMLElement) => {
      stop.current();
      const el = root.current;
      const inner = body.current;
      if (!el || !inner) return;
      const top = anchor.getBoundingClientRect().top;
      const until = performance.now() + 400;
      let frame = 0;
      const end = () => {
        cancelAnimationFrame(frame);
        for (const type of ["wheel", "touchstart", "keydown"]) el.removeEventListener(type, end);
      };
      const step = () => {
        inner.style.minHeight = el.scrollTop + el.clientHeight + "px";
        const drift = anchor.getBoundingClientRect().top - top;
        if (Math.abs(drift) >= 1) el.scrollTop += drift;
        if (performance.now() < until) frame = requestAnimationFrame(step);
        else end();
      };
      for (const type of ["wheel", "touchstart", "keydown"])
        el.addEventListener(type, end, { passive: true });
      stop.current = end;
      inner.style.minHeight = el.scrollTop + el.clientHeight + "px";
      frame = requestAnimationFrame(step);
    },
    [root, body],
  );
  return { hold, release };
}

// Measure both levels, but move a section as a unit so its rows never slide twice.
function positions(root: HTMLElement) {
  const items = new Map<string, { el: HTMLElement; top: number; parent?: string }>();
  for (const section of root.querySelectorAll<HTMLElement>("[data-home-section]")) {
    const key = "project:" + section.dataset.homeSection;
    items.set(key, { el: section, top: section.getBoundingClientRect().top });
    for (const el of section.querySelectorAll<HTMLElement>("[data-work-id]")) {
      items.set("row:" + el.dataset.workId, { el, top: el.getBoundingClientRect().top, parent: key });
    }
  }
  return items;
}

export function useReorder(root: RefObject<HTMLElement | null>, order: unknown) {
  const before = useRef<ReturnType<typeof positions> | null>(null);
  const animations = useRef<Animation[]>([]);
  const capture = useCallback(() => {
    before.current = root.current && !reduced() ? positions(root.current) : null;
    // Read interrupted moves at their current visual position before cancelling.
    for (const animation of animations.current) animation.cancel();
    animations.current = [];
  }, [root]);
  useLayoutEffect(() => {
    const from = before.current;
    before.current = null;
    if (!from || !root.current || reduced()) return;
    const limit = root.current.clientHeight;
    const moving = new Set<string>();
    for (const [key, { el, top, parent }] of positions(root.current)) {
      if (parent && moving.has(parent)) continue;
      const old = from.get(key);
      if (!old) continue;
      const by = Math.max(-limit, Math.min(limit, old.top - top));
      if (Math.abs(by) < 1) continue;
      moving.add(key);
      animations.current.push(el.animate(
        [{ transform: `translateY(${by}px)` }, { transform: "none" }],
        { id: "home-order", duration: 280, easing: "cubic-bezier(.22,1,.36,1)" },
      ));
    }
  }, [order, root]);
  return capture;
}

// Mark a row whose state changed in place. Nothing plays on first render.
export function useChangeCue(ref: RefObject<HTMLElement | null>, state: string) {
  const last = useRef(state);
  useEffect(() => {
    if (last.current === state) return;
    last.current = state;
    const el = ref.current;
    if (!el || reduced()) return;
    el.animate(
      [{ backgroundColor: "color-mix(in oklab, var(--info) 14%, transparent)" }, { backgroundColor: "transparent" }],
      { duration: 1100, easing: "ease-out" },
    );
    el.querySelector("[data-home-state]")?.animate(
      [{ transform: "scale(.5)", opacity: 0 }, { transform: "none", opacity: 1 }],
      { duration: 240, easing: "cubic-bezier(.22,1,.36,1)" },
    );
  }, [ref, state]);
}
