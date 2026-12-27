import { fireEvent, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { IssueGraphView } from "./issue-graph-view";

const navigate = vi.hoisted(() => vi.fn());
vi.mock("../../navigation", () => ({
  AppLink: ({ newTabTitle: _newTabTitle, ...props }: React.ComponentProps<"a"> & {
    newTabTitle?: string;
  }) => <a {...props} />,
  resolveClickIntent: () => "current",
  useIntentNavigate: () => navigate,
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/workspace/issues/${id}` }),
}));

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("pans when dragging across a node and opens the issue on a click", () => {
  // The graph model suite owns coordinate ordering. One node is centered to
  // exercise the canvas hit target and pointer handling through the view.
  const issue = {
    id: "an-issue",
    identifier: "MUL-1",
    title: "Work item",
    number: 1,
    status: "todo",
    metadata: {},
    created_at: "2026-01-01T00:00:00Z",
  } as Issue;
  vi.stubGlobal("PointerEvent", MouseEvent);
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect")
    .mockReturnValue(new DOMRect(0, 0, 800, 600));
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(null);

  const { container } = renderWithI18n(<IssueGraphView issues={[issue]} layout="chronological" />);
  const viewport = container.querySelector("canvas")!.parentElement!;
  viewport.setPointerCapture = vi.fn();
  expect(screen.getByRole("link", { name: "MUL-1: Work item" })).toHaveAttribute("href", "/workspace/issues/an-issue");

  fireEvent.pointerDown(viewport, { button: 0, clientX: 400, clientY: 300 });
  fireEvent.pointerMove(viewport, { button: 0, clientX: 440, clientY: 310 });
  fireEvent.pointerUp(viewport, { button: 0, clientX: 440, clientY: 310 });
  expect(navigate).not.toHaveBeenCalled();

  fireEvent.pointerDown(viewport, { button: 0, clientX: 440, clientY: 310 });
  fireEvent.pointerUp(viewport, { button: 0, clientX: 440, clientY: 310 });
  expect(navigate).toHaveBeenCalledWith("/workspace/issues/an-issue", "current", "MUL-1");
});
