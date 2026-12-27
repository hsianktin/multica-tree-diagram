import { useId } from "react";
import { Bot } from "lucide-react";
import { cn } from "@multica/ui/lib/utils";
import { rovingKeys } from "../../common/roving-keys";
import { branchPath, type Circle } from "./proposition-graph-model";

/** Exchanges between conversations, drawn over the Research Tree. */
export interface TreeCoordination {
  label: string;
  links: {
    id: string;
    /** A node id, or null for the project manager. */
    from: string | null;
    to: string | null;
    state: string;
    group: "stopped" | "waiting" | "active" | "rest";
    dashed: boolean;
    /** The line ends halfway: the message never arrived, or nothing followed. */
    cut: boolean;
    pressed: boolean;
    dimmed: boolean;
    label: string;
  }[];
  manager?: { label: string; pressed: boolean; onSelect: () => void };
  onSelect: (id: string) => void;
}

const MANAGER_RADIUS = 20;
const MANAGER_GAP = 72;
const tones = {
  stopped: ["stroke-destructive", "fill-destructive"],
  waiting: ["stroke-muted-foreground", "fill-muted-foreground"],
  active: ["stroke-info", "fill-info"],
  rest: ["stroke-muted-foreground/60", "fill-muted-foreground/60"],
} as const;

/** The manager is not a node, so it stands above the tree, centered on it. */
export function managerCircle(nodes: Iterable<Circle>): Circle {
  let [left, right, top] = [Infinity, -Infinity, Infinity];
  for (const { x, y, radius } of nodes) {
    left = Math.min(left, x);
    right = Math.max(right, x + 2 * radius);
    top = Math.min(top, y);
  }
  if (top === Infinity) return { x: 0, y: 0, radius: MANAGER_RADIUS };
  return { x: (left + right) / 2 - MANAGER_RADIUS, y: top - MANAGER_GAP - 2 * MANAGER_RADIUS, radius: MANAGER_RADIUS };
}

/** The first part of a quadratic path from `branchPath`. */
export function cutPath(path: string, t: number) {
  const [x0, y0, cx, cy, x1, y1] = path.match(/-?\d+(?:\.\d+)?(?:e-?\d+)?/g)!.map(Number) as [number, number, number, number, number, number];
  const mix = (a: number, b: number) => a + (b - a) * t;
  const [ax, ay, bx, by] = [mix(x0, cx), mix(y0, cy), mix(cx, x1), mix(cy, y1)];
  return `M${x0},${y0} Q${ax},${ay} ${mix(ax, bx)},${mix(ay, by)}`;
}

const linkPath = (from: Circle, to: Circle) => branchPath(from, to, 28);
const CUT = 0.58;

/** Called on every frame of the layout, so the lines follow without a render. */
export function moveCoordination(surface: HTMLElement, circles: ReadonlyMap<string, Circle>) {
  const manager = managerCircle(circles.values());
  surface.querySelectorAll<SVGGElement>("[data-coordination-from]").forEach((group) => {
    const at = (id: string) => (id ? circles.get(id) : manager);
    const [from, to] = [at(group.dataset.coordinationFrom!), at(group.dataset.coordinationTo!)];
    if (!from || !to) return;
    const path = linkPath(from, to);
    group.querySelectorAll<SVGPathElement>("path").forEach((element) =>
      element.setAttribute("d", element.hasAttribute("data-cut") ? cutPath(path, CUT) : path));
  });
  const button = surface.querySelector<HTMLElement>("[data-coordination-manager]");
  if (button) button.style.transform = `translate(${manager.x}px, ${manager.y}px)`;
}

export function CoordinationOverlay({ coordination, circles, width, height }: {
  coordination: TreeCoordination;
  circles: ReadonlyMap<string, Circle>;
  width: number;
  height: number;
}) {
  const id = useId();
  const manager = managerCircle(circles.values());
  const { links } = coordination;
  const stop = links.find((l) => l.pressed) ?? links[0];
  return (
    <>
      <svg role="group" aria-label={coordination.label} onKeyDown={rovingKeys(links.map((l) => l.id), coordination.onSelect)}
        className="pointer-events-none absolute left-0 top-0 overflow-visible" width={width} height={height}>
        <defs>
          {(Object.keys(tones) as (keyof typeof tones)[]).map((group) => (
            <marker key={group} id={`${id}${group}`} markerWidth="10" markerHeight="10" viewBox="0 0 10 10" markerUnits="userSpaceOnUse" refX="9" refY="5" orient="auto">
              <path d="M0 0 L10 5 L0 10 Z" className={tones[group][1]} />
            </marker>
          ))}
          <marker id={`${id}cut`} markerWidth="10" markerHeight="10" viewBox="0 0 10 10" markerUnits="userSpaceOnUse" refX="5" refY="5">
            <circle cx="5" cy="5" r="5" className={tones.stopped[1]} />
          </marker>
        </defs>
        {links.map((link) => {
          const from = link.from ? circles.get(link.from) : manager;
          const to = link.to ? circles.get(link.to) : manager;
          if (!from || !to) return null;
          const path = linkPath(from, to);
          const shown = link.cut ? cutPath(path, CUT) : path;
          return (
            <g key={`${link.from}>${link.to}`} data-exchange={link.id} data-coordination-from={link.from ?? ""} data-coordination-to={link.to ?? ""} data-state={link.state}
              role="button" tabIndex={link === stop ? 0 : -1} aria-label={link.label} aria-pressed={link.pressed}
              onClick={() => coordination.onSelect(link.id)} opacity={link.dimmed ? 0.12 : 1}
              className="group/x pointer-events-auto cursor-pointer fill-none outline-none">
              <title>{link.label}</title>
              <path data-cut={link.cut || undefined} d={shown} strokeWidth={16}
                className={cn("stroke-transparent group-hover/x:stroke-foreground/6 group-focus-visible/x:stroke-ring/50", link.pressed && "stroke-foreground/12")} />
              {link.cut && <path d={path} strokeWidth={1.5} className="stroke-surface-border" />}
              <path data-cut={link.cut || undefined} d={shown} strokeWidth={link.group === "rest" ? 1.5 : 2.5} strokeDasharray={link.dashed ? "6 5" : undefined}
                markerEnd={`url(#${id}${link.cut ? "cut" : link.group})`} className={tones[link.group][0]} />
            </g>
          );
        })}
      </svg>
      {coordination.manager && (
        <button type="button" data-coordination-manager aria-pressed={coordination.manager.pressed} onClick={coordination.manager.onSelect}
          className="absolute left-0 top-0 z-20 grid place-items-center rounded-full bg-foreground text-background outline-none focus-visible:ring-2 focus-visible:ring-ring aria-pressed:ring-2 aria-pressed:ring-primary"
          style={{ width: 2 * MANAGER_RADIUS, height: 2 * MANAGER_RADIUS, transform: `translate(${manager.x}px, ${manager.y}px)` }}>
          <Bot aria-hidden className="size-1/2" />
          <span className="absolute left-full ms-1.5 whitespace-nowrap font-medium text-foreground" style={{ fontSize: "calc(var(--text-caption) * var(--title-scale, 1))" }}>
            {coordination.manager.label}
          </span>
        </button>
      )}
    </>
  );
}
