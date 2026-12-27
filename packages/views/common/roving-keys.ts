import type { KeyboardEvent } from "react";

/** One tab stop for a set of drawn lines. The arrow keys walk through them, Enter opens one. */
export function rovingKeys(ids: string[], onOpen: (id: string) => void) {
  return (event: KeyboardEvent<Element>) => {
    const id = (event.target as Element).closest<SVGElement>("[data-exchange]")?.dataset.exchange;
    if (!id) return;
    const step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[event.key];
    if (step) {
      const next = ids[ids.indexOf(id) + step];
      if (next) event.currentTarget.querySelector<SVGElement>(`[data-exchange="${CSS.escape(next)}"]`)?.focus();
    } else if (event.key === "Enter" || event.key === " ") onOpen(id);
    else return;
    event.preventDefault();
    event.stopPropagation();
  };
}
