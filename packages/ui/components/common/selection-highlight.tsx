import type { Ref } from "react";

/** Place inside the current relative row in an isolated data-highlight-viewport. */
export function SelectionHighlight({ ref, sidebar = false }: {
  ref?: Ref<HTMLSpanElement>;
  sidebar?: boolean;
}) {
  return (
    <span
      ref={ref}
      aria-hidden="true"
      data-selection-highlight=""
      data-sidebar-highlight={sidebar ? "" : undefined}
      className={`pointer-events-none absolute inset-0 -z-10 rounded-md motion-reduce:transform-none! ${sidebar ? "bg-sidebar-accent" : "bg-accent"}`}
    />
  );
}
