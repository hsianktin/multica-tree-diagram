import { fireEvent, screen } from "@testing-library/react";
import type { ChatTimelineItem } from "@multica/core/chat";
import { expect, it } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { ChatProcessSteps } from "./chat-process-steps";

const call = (index: number): ChatTimelineItem[] => [
  { seq: index * 2, type: "tool_use", tool: "Bash", input: { command: `command-${index}` } },
  { seq: index * 2 + 1, type: "tool_result", tool: "Bash", output: `output-${index}` },
];

it("shows the ten latest steps and opens the earlier ones on request", () => {
  const items = Array.from({ length: 40 }, (_, index) => call(index)).flat();
  const { rerender } = renderWithI18n(<ChatProcessSteps items={items} isStreaming />);
  expect(screen.getByText("40 steps")).toBeInTheDocument();
  expect(screen.getAllByText(/^command-/)).toHaveLength(10);
  expect(screen.getByText("command-39")).toBeInTheDocument();
  expect(screen.queryByText("command-29")).not.toBeInTheDocument();

  // The window follows the run.
  rerender(<ChatProcessSteps items={[...items, ...call(40)]} isStreaming />);
  expect(screen.getByText("command-40")).toBeInTheDocument();
  expect(screen.getAllByText(/^command-/)).toHaveLength(10);

  fireEvent.click(screen.getByRole("button", { name: "Show 31 earlier steps" }));
  expect(screen.getAllByText(/^command-/)).toHaveLength(41);
  fireEvent.click(screen.getByRole("button", { name: "Show only the latest steps" }));
  expect(screen.getAllByText(/^command-/)).toHaveLength(10);
});

it("offers no expander for ten steps or fewer", () => {
  renderWithI18n(<ChatProcessSteps items={Array.from({ length: 10 }, (_, index) => call(index)).flat()} isStreaming />);
  expect(screen.getAllByText(/^command-/)).toHaveLength(10);
  expect(screen.queryByRole("button", { name: /earlier/ })).not.toBeInTheDocument();
});
