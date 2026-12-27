import { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { parseProjectCoordination, type CoordinationConversation } from "@multica/core/projects/coordination";
import type { PropositionTree } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../../test/i18n";
import { ago, conversation, exchange, response } from "./fixtures";
import { CoordinationSection } from "./section";
import { CoordinationView, type CoordinationState } from "./view";
import { placeOnTree, treeAround } from "./tree-topology";

// Which exchanges are open, and what gets drawn, is tested in core/projects/coordination.test.ts.
// Geometry is tested in layout.test.ts.
const load = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", () => ({ api: { getProjectCoordination: load } }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (s: { user: { id: string } }) => unknown) => select({ user: { id: "me" } }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/ws/issues/${id}`, projectDetail: (id: string) => `/ws/projects/${id}` }),
}));
vi.mock("../../../navigation", () => ({ AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a> }));

const answer = (raw: object) => load.mockImplementation(async () => parseProjectCoordination(raw));
let project = 0;
let pageWidth = 1200;
beforeEach(() => {
  load.mockReset();
  project++;
  pageWidth = 1200;
  Object.defineProperty(HTMLElement.prototype, "clientWidth", { configurable: true, get: () => pageWidth });
});

function Harness({ initial }: { initial: CoordinationState }) {
  const [state, setState] = useState(initial);
  return (
    <>
      <output data-testid="state">{JSON.stringify(state)}</output>
      <CoordinationView wsId="ws" projectId={`p${project}`} state={state} onState={setState} onBack={vi.fn()} />
    </>
  );
}
const show = (ui: React.ReactNode) =>
  renderWithI18n(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retryDelay: 1 } } })}>{ui}</QueryClientProvider>);
const view = (state: Partial<CoordinationState> = {}) => show(<Harness initial={{ view: "timeline", selection: {}, ...state }} />);
const line = (id: string) => document.querySelector<SVGElement>(`[data-exchange="${id}"]`)!;
const state = () => JSON.parse(screen.getByTestId("state").textContent!) as CoordinationState;

describe("Project Home section", () => {
  const section = (onOpen = vi.fn()) => show(<CoordinationSection wsId="ws" projectId="p" onOpen={onOpen} />);

  it("lists at most three stops and opens the chosen one", async () => {
    answer(response({ exchanges: [1, 2, 3, 4, 5].map((i) => exchange(`s${i}`, "a", "pm", "undelivered", 100 - i)) }));
    const onOpen = vi.fn();
    section(onOpen);
    expect(await screen.findByRole("heading", { name: "5 stopped" })).toBeInTheDocument();
    const rows = document.querySelectorAll("[data-open-exchange]");
    expect(rows).toHaveLength(3);
    await userEvent.click(rows[0]!);
    expect(onOpen).toHaveBeenCalledWith({ exchange: "s1" });
  });

  it("is absent only when the records prove the project is quiet", async () => {
    answer(response({ exchanges: [exchange("ok", "a", "pm", "answered", 9)] }));
    const { container } = section();
    await waitFor(() => expect(load).toHaveBeenCalled());
    await act(async () => {});
    expect(container.querySelector("[data-coordination-home]")).toBeNull();
  });

  it.each([["truncated", { truncated: true }], ["restricted", { restricted: true }]])("does not claim all clear when %s", async (_name, flags) => {
    answer(response({ exchanges: [], ...flags }));
    section();
    expect(await screen.findByRole("status")).toHaveTextContent("Some records are missing");
    expect(screen.queryByText("Nothing stopped")).not.toBeInTheDocument();
  });

  it("shows a failure and recovers on retry", async () => {
    load.mockRejectedValue(new Error("down"));
    section();
    expect(await screen.findByText(/can't be read/)).toBeInTheDocument();
    answer(response());
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "2 stopped" })).toBeInTheDocument();
  });
});

describe("Coordination view", () => {
  it("draws open exchanges first and the rest on request", async () => {
    answer(response());
    view();
    await waitFor(() => expect(line("d1")).toBeInTheDocument());
    expect(line("done")).toBeNull();
    // A record is solid. An inference is dashed.
    expect(line("d1").dataset.basis).toBe("recorded");
    expect(line("d1").querySelector("[stroke-dasharray]")).toBeNull();
    expect(line("quiet").querySelector("[stroke-dasharray]")).not.toBeNull();
    expect(line("quiet")).toHaveAccessibleName(/Title a1 to Manager, Review request, No recorded response/);
    await userEvent.click(screen.getByRole("button", { name: "All exchanges" }));
    expect(line("done")).toBeInTheDocument();
  });

  it("explains a stop, its cause and its way back to the message", async () => {
    answer(response());
    view({ selection: { exchange: "d1" } });
    const panel = within(await screen.findByRole("complementary", { name: "Details" }));
    expect(panel.getByText(/no run started after it/)).toBeInTheDocument();
    expect(panel.getByText("Rerun the pilot")).toBeInTheDocument();
    expect(panel.getByRole("link", { name: "Open message" })).toHaveAttribute("href", "/ws/issues/a#comment-c9");
    await userEvent.click(panel.getByRole("button", { name: "Previous step" }));
    expect(state().selection).toEqual({ exchange: "n1" });
    fireEvent.keyDown(screen.getByRole("heading", { level: 1 }), { key: "Escape" });
    expect(state().selection).toEqual({});
  });

  it("marks an inference as one", async () => {
    answer(response());
    view({ selection: { exchange: "quiet" } });
    expect(await screen.findByText(/^Inferred:/)).toBeInTheDocument();
  });

  it("keeps the selection between the two views and walks lines by keyboard", async () => {
    answer(response());
    view({ selection: { exchange: "d1" } });
    await waitFor(() => expect(line("d1")).toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Topology" }));
    expect(state()).toEqual({ view: "topology", selection: { exchange: "d1" } });
    expect(line("d1")).toHaveAttribute("aria-pressed", "true");
    expect(document.querySelectorAll("[data-stage=topology] [data-exchange][tabindex='0']")).toHaveLength(1);
    line("d1").focus();
    fireEvent.keyDown(line("d1"), { key: "ArrowRight" });
    expect(document.activeElement).not.toBe(line("d1"));
    fireEvent.keyDown(document.activeElement!, { key: "Enter" });
    expect(state().selection.exchange).not.toBe("d1");
  });

  it("shows recent completed exchanges when entering topology directly", async () => {
    answer(response({ exchanges: [exchange("settled", "a", "pm", "answered", 9)] }));
    view({ view: "topology" });
    await waitFor(() => expect(line("settled")).toBeInTheDocument());
    expect(screen.getByRole("button", { name: "All exchanges" })).toHaveAttribute("aria-pressed", "true");
    await userEvent.click(screen.getByRole("button", { name: "All exchanges" }));
    expect(line("settled")).toBeNull();
  });

  it("shows dependencies as structure, only for the chosen conversation", async () => {
    answer(response());
    view({ view: "topology" });
    await waitFor(() => expect(line("d1")).toBeInTheDocument());
    expect(document.querySelector("[data-structure=depends]")).toBeNull();
    await act(async () => fireEvent.click(document.querySelector("[data-conversation=a]")!));
    expect(state().selection).toEqual({ conversation: "a" });
    expect(screen.getByRole("button", { name: "All exchanges" })).toHaveAttribute("aria-pressed", "true");
    expect(document.querySelectorAll("[data-structure=depends]")).toHaveLength(1);
  });

  it("asks for older records when a link points at one, then says so if it is gone", async () => {
    load.mockImplementation(async (_ws: string, _id: string, window: string) =>
      parseProjectCoordination(response(window === "7d" ? { exchanges: [exchange("old", "a", "pm", "answered", 5000)] } : {})));
    const { unmount } = view({ selection: { exchange: "old" } });
    expect(await screen.findByRole("heading", { level: 2, name: /Title a.*Manager/ })).toBeInTheDocument();
    unmount();
    project++;
    view({ selection: { exchange: "never" } });
    await waitFor(() => expect(load).toHaveBeenLastCalledWith("ws", `p${project}`, "7d", expect.anything()));
    expect(await screen.findByText("This exchange is not in the loaded period.")).toBeInTheDocument();
  });

  it("keeps focus on a line that is chosen by keyboard, so Escape still works", async () => {
    answer(response());
    view({ selection: { exchange: "d1" } });
    await waitFor(() => expect(line("n1")).toBeInTheDocument());
    const settled = line("n1");
    act(() => settled.focus());
    fireEvent.keyDown(settled, { key: "Enter" });
    expect(state().selection).toEqual({ exchange: "n1" });
    expect(document.activeElement).toBe(settled);
    fireEvent.keyDown(settled, { key: "Escape" });
    expect(state().selection).toEqual({});
  });

  it("moves the period to a settled exchange chosen outside it", async () => {
    answer(response({ exchanges: [exchange("old", "a", "pm", "answered", 5000)] }));
    view({ selection: { exchange: "old" } });
    await waitFor(() => expect(line("old")).toBeInTheDocument());
    await waitFor(() => expect(screen.getByRole("button", { name: "24 hours" })).toHaveAttribute("aria-pressed", "false"));
  });

  it("returns to the same period and filter after a visit elsewhere", async () => {
    answer(response());
    vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
    const first = view();
    await userEvent.click(await screen.findByRole("button", { name: "3 days" }));
    await userEvent.click(screen.getByRole("button", { name: "All exchanges" }));
    first.unmount();
    view();
    expect(await screen.findByRole("button", { name: "3 days" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("button", { name: "All exchanges" })).toHaveAttribute("aria-pressed", "true");
    vi.restoreAllMocks();
  });

  it("uses a sheet and a list with arcs on a phone, in research too", async () => {
    pageWidth = 358;
    answer(response({ mode: "research" }));
    view({ view: "topology", selection: { exchange: "d1" } });
    await waitFor(() => expect(line("d1")).toBeInTheDocument());
    expect(document.querySelector("[data-sheet]")).toBeInTheDocument();
    expect(document.querySelector("[data-stage=topology]")).toBeInTheDocument();
  });
});

describe("Research tree", () => {
  const parsed = (rows: object[]) => new Map(parseProjectCoordination(response({ conversations: rows, exchanges: [] })).conversations.map((c): [string, CoordinationConversation] => [c.id, c]));
  const node = (id: string, parent: string | null) => ({ id, parent_node_id: parent, title: id }) as PropositionTree["nodes"][number];

  it("places work on its node and leaves people and outside work off the tree", () => {
    const place = placeOnTree(parsed([
      conversation("pm", { kind: "manager" }), conversation("n", { kind: "node", node_id: "N" }), conversation("w", { parent_id: "n" }),
      conversation("stray", { parent_id: "pm" }), conversation("gone", { kind: "node", node_id: "deleted" }), conversation("me", { kind: "member" }),
    ]), new Set(["N"]));
    expect(["pm", "n", "w", "stray", "gone", "me", "missing"].map(place)).toEqual(["", "N", "N", null, null, null, null]);
  });

  it("keeps involved nodes with their ancestors, or the whole tree", () => {
    const tree = { nodes: [node("root", null), node("a", "root"), node("b", "root"), node("a1", "a")], front_node_ids: ["b"], references: [{}] } as unknown as PropositionTree;
    expect(treeAround(tree, ["a1"], false).nodes.map((n) => n.id)).toEqual(["root", "a", "a1"]);
    expect(treeAround(tree, [], true).nodes).toHaveLength(4);
    expect(treeAround(tree, ["b"], false).front_node_ids).toEqual([]);
  });
});

it("formats the ledger start when it falls inside the period", async () => {
  answer(response({ ledger_since: ago(300) }));
  view();
  expect(await screen.findByText(/Requests are recorded from/)).toBeInTheDocument();
  expect(document.querySelector("[data-before-ledger]")).toBeInTheDocument();
});
