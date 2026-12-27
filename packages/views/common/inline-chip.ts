// One size and baseline for text links, issue names and project names.
// The content cap keeps a long reference from dominating a line of prose.
// Reserve both mx-0.5 margins within the container, even in narrow bubbles.
export const INLINE_CHIP =
  "inline-flex min-w-0 max-w-[min(18rem,100%_-_0.25rem)] items-center gap-1.5 rounded-md border mx-0.5 px-2 py-0.5 text-caption";

export const INLINE_REFERENCE = `${INLINE_CHIP} inline-reference align-middle hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring`;
