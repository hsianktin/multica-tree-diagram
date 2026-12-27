import { describe, expect, it } from "vitest";
import { render } from "@testing-library/react";
import { Markdown } from "@multica/ui/markdown";
import { ReadonlyContent } from "./readonly-content";

const INLINE_MATH = "The area is $A = \\pi r^2$ and the radius is $r$.";

describe("dollar-delimited math in markdown", () => {
  it("Markdown renders $...$ as inline math", () => {
    const { container } = render(<Markdown>{INLINE_MATH}</Markdown>);
    expect(container.querySelectorAll(".katex")).toHaveLength(2);
    expect(container.querySelector(".katex-display")).toBeNull();
  });

  it("ReadonlyContent renders $...$ as inline math", () => {
    const { container } = render(<ReadonlyContent content={INLINE_MATH} />);
    expect(container.querySelectorAll(".katex")).toHaveLength(2);
    expect(container.querySelector(".katex-display")).toBeNull();
  });

  it("still renders explicit $$ display math", () => {
    const { container } = render(<Markdown>{"$$\nE = mc^2\n$$"}</Markdown>);
    expect(container.querySelector(".katex")).not.toBeNull();
  });
});
