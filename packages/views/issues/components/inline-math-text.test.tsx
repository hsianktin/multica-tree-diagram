import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { InlineMathText, splitInlineMath } from "./inline-math-text";

describe("InlineMathText", () => {
  it("renders single- and double-dollar title math with KaTeX", () => {
    const { container } = render(
      <span>
        <InlineMathText>{String.raw`Free energy $\Delta F$ and $$t_1$$`}</InlineMathText>
      </span>,
    );

    expect(container.querySelectorAll(".katex")).toHaveLength(2);
    expect(screen.getByText("Free energy", { exact: false })).toBeInTheDocument();
  });

  it("leaves non-math markdown and unmatched delimiters as plain text", () => {
    const value = String.raw`**plain** price \$5 and unmatched $F`;
    expect(splitInlineMath(value)).toEqual([{ kind: "text", value }]);

    const { container } = render(
      <span>
        <InlineMathText>{value}</InlineMathText>
      </span>,
    );
    expect(container.querySelector("strong")).toBeNull();
    expect(container.querySelector(".katex")).toBeNull();
    expect(container.textContent).toBe(value);
  });
});
