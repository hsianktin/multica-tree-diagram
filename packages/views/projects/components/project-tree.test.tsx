import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PropositionTreeSchema, type PinConversation } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../test/i18n";
import { ProjectTree } from "./project-tree";

vi.mock("@multica/core/realtime", () => ({ useProjectTreeScope: vi.fn() }));
vi.mock("@multica/core/issue-statuses/hooks", () => ({
  useIssueStatuses: () => ({ categoryOf: (status: string) => status }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: async () => [{ id: "a", name: "Analyst" }] }),
}));
const pinOptions = vi.hoisted(() => vi.fn((wsId: string, target: PinConversation, projectId?: string | null) => ({
  queryKey: ["conversation-pins", wsId, target.kind, target.id, projectId ?? null], queryFn: async () => [], enabled: !!target.id,
})));
vi.mock("@multica/core/projects/queries", () => ({
  projectTreeOptions: () => ({ queryKey: ["tree"], queryFn: async () => tree }),
  conversationFilePinsOptions: pinOptions,
}));
vi.mock("react-resizable-panels", () => ({ useDefaultLayout: () => ({}) }));
vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({ children, orientation, className }: { children: ReactNode; orientation: string; className?: string }) =>
    <div data-panel-group={orientation} className={className}>{children}</div>,
  ResizablePanel: ({ children }: { children: ReactNode }) => children,
  ResizableHandle: () => null,
}));
const mobile = vi.hoisted(() => ({ value: false }));
vi.mock("@multica/ui/hooks/use-mobile", () => ({ useIsMobile: () => mobile.value }));
afterEach(() => {
  mobile.value = false;
});
vi.mock("./project-branch-dialog", () => ({ ProjectBranchDialog: () => null }));
vi.mock("./project-tree-conversation", () => ({
  ProjectTreeConversation: ({ node, managerIssueId, nodeUnavailable, targetSwitch, onReorganize }: {
    node: { id: string; title: string; issue_id: string | null } | null;
    managerIssueId?: string | null;
    nodeUnavailable: boolean;
    targetSwitch?: ReactNode;
    onReorganize: (id: string) => void;
  }) => nodeUnavailable ? <p>Unavailable node</p> : (
    <section aria-label="Conversation">
      <p>Chat {node ? node.issue_id ?? node.id : managerIssueId}</p>
      {node && <button onClick={() => onReorganize(node.id)}>Reorganize {node.title}</button>}
      {targetSwitch}
    </section>
  ),
}));
vi.mock("./project-tree-reorganize-dialog", () => ({
  ProjectTreeReorganizeDialog: ({ node, onDone }: { node: { title: string }; onDone: (id: string) => void }) =>
    <div role="dialog" aria-label={`Reorganize ${node.title}`}><button onClick={() => onDone("first")}>Finish</button></div>,
}));
vi.mock("../../issues/components/issue-graph-view", () => ({
  IssueGraphView: ({ selectedId, focusId, onSelectNode, onFocusNode }: {
    selectedId: string | null; focusId?: string | null; onSelectNode: (id: string) => void;
    onFocusNode: (id: string) => void;
  }) => <>
    <button onClick={() => onFocusNode("first")}>Front marker</button>
    <button data-selected={selectedId} data-focus={focusId} onClick={() => onSelectNode("second")}>Select second</button>
  </>,
}));

const time = "2026-12-14T00:00:00Z";
const tree = PropositionTreeSchema.parse({
  nodes: ["first", "second", "unlinked"].map((id) => ({
    id, project_id: "p", workspace_id: "ws", title: id, issue_id: id === "unlinked" ? null : id,
    status: "proved", relation_type: "SUBSET", created_at: time, updated_at: time,
  })),
  redirects: [{ node_id: "retired", resolved_id: "second" }],
  issue_activity: [{
    node_id: "first", issue_id: "first", binding: "direct", identifier: "R-1", title: "Estimate",
    status: "done", last_activity_at: time, run_count: 1, comment_count: 0, assignee_type: "agent", assignee_id: "a",
  }],
});

it("shows the selected node's direct issue, with an explicit switch to the project manager", async () => {
  const client = new QueryClient();
  function view(node: string, managerRequest = 0, managerIssueId: string | null = "main") {
    return (
      <QueryClientProvider client={client}>
        <ProjectTree wsId="ws" projectId="p" managerIssueId={managerIssueId} managerRequest={managerRequest}
          focusNodeId={node} onSelectNode={vi.fn()} onOpenConsensus={vi.fn()} />
      </QueryClientProvider>
    );
  }
  const { rerender } = renderWithI18n(view("first"));
  expect(await screen.findByText("Chat first")).toBeVisible();
  expect(pinOptions).toHaveBeenLastCalledWith("ws", { kind: "issue", id: "first" }, "p");
  fireEvent.click(screen.getByRole("button", { name: "Main Agent" }));
  expect(screen.getByText("Chat main")).toBeVisible();
  expect(pinOptions).toHaveBeenLastCalledWith("ws", { kind: "issue", id: "main" }, "p");
  expect(screen.queryByText("Chat first")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Node conversation" }));
  expect(screen.getByText("Chat first")).toBeVisible();
  rerender(view("first", 1));
  expect(screen.getByText("Chat main")).toBeVisible();
  fireEvent.click(screen.getByText("Select second"));
  expect(screen.getByText("Chat second")).toBeVisible();
  rerender(view("missing", 1));
  expect(screen.getByText("Unavailable node")).toBeVisible();
  expect(screen.getByText("Select second")).not.toHaveAttribute("data-selected");
  rerender(view("unlinked", 1));
  expect(screen.getByText("Select second")).toHaveAttribute("data-selected", "unlinked");
  expect(screen.getByText("Chat unlinked")).toBeVisible();
  expect(pinOptions).toHaveBeenLastCalledWith("ws", { kind: "issue", id: "" }, "p");
  rerender(view("retired", 1, null));
  expect(screen.getByText("Select second")).toHaveAttribute("data-selected", "second");
  expect(screen.getByText("Select second")).toHaveAttribute("data-focus", "second");
  expect(screen.getByText("Chat second")).toBeVisible();
});

it("keeps Front marker selection in the route and starts compact Tree on chat", async () => {
  const select = vi.fn();
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <ProjectTree wsId="ws" projectId="p" managerIssueId="main" onSelectNode={select} onOpenConsensus={vi.fn()} />
    </QueryClientProvider>,
  );
  expect(await screen.findByText("Chat main")).toBeVisible();
  fireEvent.click(screen.getByText("Front marker"));
  expect(select).toHaveBeenCalledWith("first");
  expect(screen.getByText("Chat first")).toBeVisible();
});

it.each(["first", "second"])("focuses the survivor once after reorganizing %s", async (source) => {
  const onSelectNode = vi.fn();
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <ProjectTree wsId="ws" projectId="p" focusNodeId={source} onSelectNode={onSelectNode} onOpenConsensus={vi.fn()} />
    </QueryClientProvider>,
  );
  fireEvent.click(await screen.findByRole("button", { name: `Reorganize ${source}` }));
  fireEvent.click(within(screen.getByRole("dialog", { name: `Reorganize ${source}` })).getByRole("button", { name: "Finish" }));
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(onSelectNode).toHaveBeenCalledTimes(1);
  expect(onSelectNode).toHaveBeenCalledWith("first");
  expect(screen.getByRole("button", { name: "Reorganize first" })).toBeVisible();
});

it("shows one pane at a time on phones and opens a tapped node's conversation", async () => {
  mobile.value = true;
  const { container } = renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <ProjectTree wsId="ws" projectId="p" managerIssueId="main" onSelectNode={vi.fn()} onOpenConsensus={vi.fn()} />
    </QueryClientProvider>,
  );
  const tree = await screen.findByRole("button", { name: "Tree" });
  const canvas = () => container.querySelector("[data-panel-group=vertical]")!.className;
  // Without a focused node the phone opens on the full-height canvas.
  expect(tree).toHaveAttribute("aria-pressed", "true");
  expect(canvas()).toContain("[&>[data-panel]:last-child]:hidden!");
  fireEvent.click(screen.getByText("Select second"));
  expect(tree).toHaveAttribute("aria-pressed", "false");
  expect(screen.getByText("Chat second")).toBeVisible();
  expect(canvas()).toContain("[&>[data-panel]:first-child]:hidden!");
  fireEvent.click(screen.getByRole("button", { name: "Main Agent" }));
  expect(screen.getByText("Chat main")).toBeVisible();
  fireEvent.click(tree);
  expect(canvas()).toContain("[&>[data-panel]:last-child]:hidden!");
});

it("switches a narrow Inbox pane between Tree and Chat and splits a wide pane", async () => {
  const width = vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(600);
  try {
    const client = new QueryClient();
    const view = (adaptive: boolean, focusRequest = 0) => (
      <QueryClientProvider client={client}>
        <ProjectTree adaptive={adaptive} wsId="ws" projectId="p" managerIssueId="m" focusMainChat focusRequest={focusRequest}
          onOpenConsensus={vi.fn()} onSelectNode={vi.fn()} />
      </QueryClientProvider>
    );
    const narrow = renderWithI18n(view(true));
    expect(await screen.findByText("Chat m")).toBeInTheDocument();
    const group = () => document.querySelector("[data-panel-group]")!;
    const tree = screen.getByRole("button", { name: "Tree" });
    const chat = screen.getByRole("button", { name: "Chat" });
    expect(chat).toHaveAttribute("aria-pressed", "true");
    expect(group().className).toContain("[data-panel]:first-child]:hidden!");
    fireEvent.click(tree);
    expect(tree).toHaveAttribute("aria-pressed", "true");
    expect(group().className).toContain("[data-panel]:last-child]:hidden!");
    fireEvent.click(screen.getByText("Select second"));
    expect(chat).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("Chat second")).toBeVisible();

    // Reopening the notification returns to the main conversation.
    fireEvent.click(tree);
    narrow.rerender(view(true, 1));
    expect(chat).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByText("Chat m")).toBeVisible();
    narrow.unmount();

    width.mockReturnValue(1000);
    const wide = renderWithI18n(view(true));
    await screen.findByText("Chat m");
    expect(group()).toHaveAttribute("data-panel-group", "horizontal");
    expect(group().className).not.toContain("hidden");
    expect(document.querySelector("[data-tree-mobile-panes]")).toBeNull();
    wide.unmount();

    // The project page follows the window, as before.
    width.mockReturnValue(600);
    renderWithI18n(view(false));
    await screen.findByText("Chat m");
    expect(group()).toHaveAttribute("data-panel-group", "horizontal");
  } finally {
    width.mockRestore();
  }
});
