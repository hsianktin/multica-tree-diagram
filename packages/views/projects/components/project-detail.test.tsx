import React, { useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Project } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { ProjectDetail } from "./project-detail";

const mocks = vi.hoisted(() => ({
  role: "admin",
  mode: "research",
  copyText: vi.fn(),
  deleteProject: vi.fn(),
  previewMode: vi.fn(),
  updateProject: vi.fn(),
  getShareableUrl: vi.fn((path: string) => `https://app.example${path}`),
  push: vi.fn(),
  replace: vi.fn(),
  recordVisit: vi.fn(),
  toastSuccess: vi.fn(),
}));

vi.mock("@multica/ui/lib/clipboard", () => ({
  copyText: mocks.copyText,
}));

vi.mock("@tanstack/react-query", () => ({
  queryOptions: (options: unknown) => options,
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    switch (options.queryKey?.[0]) {
      case "project-detail":
        return { data: { ...PROJECT, mode: mocks.mode }, isLoading: false };
      case "project-telemetry-billing":
        return { data: undefined, isPending: true };
      case "members":
        return {
          data: [{ user_id: "user-1", name: "User One", role: mocks.role }],
          isLoading: false,
        };
      case "agents":
      case "pins":
        return { data: [], isLoading: false };
      default:
        return { data: undefined, isLoading: false };
    }
  },
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectTreeOptions: () => ({ queryKey: ["project-tree"] }),
  projectSwimlanesOptions: () => ({ queryKey: ["project-swimlanes"] }),
  projectDetailOptions: () => ({ queryKey: ["project-detail"] }),
  projectManagerMemoryOptions: () => ({ queryKey: ["manager-memory"] }),
  projectManagerRevisionsOptions: () => ({ queryKey: ["manager-revisions"] }),
}));

// The view has its own suite in coordination/. This one checks the route.
vi.mock("./coordination/view", () => ({
  CoordinationView: ({ state, onState }: { state: { view: string; selection: object }; onState: (s: object) => void }) => (
    <button onClick={() => onState({ view: "timeline", selection: { conversation: "i2" } })}>{JSON.stringify(state)}</button>
  ),
}));

vi.mock("@multica/core/projects/telemetry-billing", () => ({
  projectTelemetryBillingOptions: () => ({ queryKey: ["project-telemetry-billing"] }),
}));

vi.mock("@multica/core/projects/mutations", () => ({
  useUpdateProject: () => ({ mutate: mocks.updateProject }),
  usePreviewProjectMode: () => ({ mutate: mocks.previewMode }),
  useDeleteProject: () => ({ mutate: mocks.deleteProject }),
  // Behaviour lives in project-manager-section.test.tsx; this suite only
  // checks the section is mounted beside the lead.
  useSetProjectManager: () => ({ mutate: vi.fn(), isPending: false }),
  useSaveProjectManagerMemory: () => ({ mutate: vi.fn(), isPending: false }),
}));

vi.mock("@multica/core/pins", () => ({
  pinListOptions: () => ({ queryKey: ["pins"] }),
  useCreatePin: () => ({ mutate: vi.fn() }),
  useDeletePin: () => ({ mutate: vi.fn() }),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
  agentListOptions: () => ({ queryKey: ["agents"] }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("@multica/core/chat", () => ({
  useRecentContextStore: (
    selector: (state: { recordVisit: typeof mocks.recordVisit }) => unknown,
  ) => selector({ recordVisit: mocks.recordVisit }),
}));

// The Tree tab joins the project's realtime scope; no WSProvider here.
vi.mock("@multica/core/realtime", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/realtime")>()),
  useWSScope: vi.fn(),
  useProjectTreeScope: vi.fn(),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    projects: () => "/test-workspace/projects",
    projectDetail: (id: string) => `/test-workspace/projects/${id}`,
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => id === "manager-1" ? "Coordinator" : "User One" }),
}));

vi.mock("sonner", () => ({
  toast: { success: mocks.toastSuccess },
}));

vi.mock("react-resizable-panels", () => ({
  useDefaultLayout: () => ({
    defaultLayout: undefined,
    onLayoutChanged: vi.fn(),
  }),
  usePanelRef: () => ({
    current: {
      isCollapsed: () => false,
      expand: vi.fn(),
      collapse: vi.fn(),
    },
  }),
}));

vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
}));

vi.mock("@multica/ui/components/common/emoji-picker", () => ({
  EmojiPicker: () => null,
}));

vi.mock("@multica/ui/components/ui/resizable", () => ({
  ResizablePanelGroup: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  ResizablePanel: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  ResizableHandle: () => null,
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  DropdownMenuItem: ({
    children,
    onClick,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
  }) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
  DropdownMenuSeparator: () => <hr />,
}));

vi.mock("@multica/ui/components/ui/popover", () => ({
  Popover: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  PopoverTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  PopoverContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
}));

vi.mock("@multica/ui/components/ui/sheet", () => ({
  Sheet: ({ children, open }: { children: React.ReactNode; open: boolean }) => open ? <div role="dialog">{children}</div> : null,
  SheetContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  SheetHeader: ({ children }: { children: React.ReactNode }) => <header>{children}</header>,
  SheetTitle: ({ children }: { children: React.ReactNode }) => <h2>{children}</h2>,
  SheetDescription: ({ children }: { children: React.ReactNode }) => <p>{children}</p>,
}));

vi.mock("@multica/ui/components/ui/alert-dialog", () => ({
  AlertDialog: ({
    open,
    children,
  }: {
    open: boolean;
    children: React.ReactNode;
  }) => (open ? <div role="alertdialog">{children}</div> : null),
  AlertDialogContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  AlertDialogHeader: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  AlertDialogTitle: ({ children }: { children: React.ReactNode }) => (
    <h2>{children}</h2>
  ),
  AlertDialogDescription: ({ children }: { children: React.ReactNode }) => (
    <p>{children}</p>
  ),
  AlertDialogFooter: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  AlertDialogCancel: ({ children }: { children: React.ReactNode }) => (
    <button type="button">{children}</button>
  ),
  AlertDialogAction: ({
    children,
    onClick,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
  }) => (
    <button type="button" onClick={onClick}>
      {children}
    </button>
  ),
}));

vi.mock("../../editor", () => ({
  TitleEditor: ({ defaultValue }: { defaultValue: string }) => (
    <div>{defaultValue}</div>
  ),
  ContentEditor: () => null,
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("../../issues/components/priority-icon", () => ({
  PriorityIcon: () => null,
}));

vi.mock("../../issues/components", () => ({
  IssueDetail: ({ issueId }: { issueId: string }) => <div data-testid="manager-issue-detail">{issueId}</div>,
}));

vi.mock("./project-resources-section", () => ({
  ProjectResourcesSection: () => null,
}));

vi.mock("./project-start-date-picker", () => ({
  ProjectStartDatePicker: () => null,
}));

vi.mock("./project-due-date-picker", () => ({
  ProjectDueDatePicker: () => null,
}));

vi.mock("../../issues/surface/issue-surface", () => ({
  IssueSurface: () => <div data-testid="issues-panel" />,
}));

// The compute popover has its own suite (compute/compute-page.test.tsx).
vi.mock("../../compute/compute-popover", () => ({
  ComputePopover: () => null,
}));

vi.mock("./project-files", () => ({
  ProjectFiles: () => <div data-testid="files-panel" />,
}));

vi.mock("./project-home", () => ({
  ProjectHome: ({ onOpenCoordination }: { onOpenCoordination: (s: object) => void }) => (
    <div data-testid="home-panel"><button onClick={() => onOpenCoordination({ exchange: "request:1" })}>coordination section</button></div>
  ),
}));

vi.mock("./project-home-customize", () => ({
  ProjectHomeCustomize: () => null,
}));

vi.mock("./project-tree", () => ({
  ProjectTree: ({ projectId, focusNodeId, chatOnly }: { projectId: string; focusNodeId: string | null; chatOnly: boolean }) => (
    <div data-testid="tree-panel" data-chat={chatOnly} data-project={projectId} data-node={focusNodeId} />
  ),
}));

vi.mock("./project-consensus-graph", () => ({
  ProjectConsensusGraph: () => <div data-testid="consensus-panel" />,
}));

vi.mock("../../layout/breadcrumb-header", () => ({
  BreadcrumbHeader: ({ actions, leaf }: { actions: React.ReactNode; leaf: React.ReactNode }) => (
    <header>{leaf}{actions}</header>
  ),
}));

vi.mock("../../layout/animated-right-sidebar", () => ({
  AnimatedRightSidebar: ({ children }: { children: React.ReactNode }) => (
    <aside>{children}</aside>
  ),
  getAnimatedRightSidebarInitialOpen: () => true,
  rightSidebarPanelMotionProps: {},
  useRightSidebarShortcut: vi.fn(),
  useAnimatedRightSidebarState: () => ({
    open: true,
    visualOpen: true,
    motionEnabled: false,
    beginToggle: vi.fn(),
    handleResize: vi.fn(),
  }),
}));

const PROJECT: Project = {
  mode: "research",
  id: "project-1",
  workspace_id: "workspace-1",
  title: "Launch Plan",
  description: null,
  icon: null,
  status: "in_progress",
  priority: "high",
  lead_type: null,
  lead_id: null,
  manager_agent_id: "manager-1",
  manager_issue_id: "manager-issue-1",
  start_date: null,
  due_date: null,
  created_at: "2026-06-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
  issue_count: 3,
  done_count: 1,
  resource_count: 0,
};

function ProjectDetailHarness({ initialView, node, pendingChat, extra }: {
  extra?: Record<string, string>;
  initialView?: string;
  node?: string;
  pendingChat?: Promise<void>;
}) {
  const [searchParams, setSearchParams] = useState(() => new URLSearchParams({
    ...(initialView && { view: initialView }), ...(node !== undefined && { node }), ...extra,
  }));
  if (pendingChat && searchParams.get("view") === "chat") throw pendingChat;
  const adapter: NavigationAdapter = {
    push: mocks.push,
    replace: (href: string) => {
      mocks.replace(href);
      setSearchParams(new URL(href, "https://app.example").searchParams);
    },
    back: vi.fn(),
    pathname: "/test-workspace/projects/project-1",
    searchParams,
    hash: "",
    getShareableUrl: mocks.getShareableUrl,
  };
  return (
    <NavigationProvider value={adapter}>
      <ProjectDetail projectId={PROJECT.id} />
    </NavigationProvider>
  );
}

function renderProjectDetail(initialView?: string) {
  renderWithI18n(<ProjectDetailHarness initialView={initialView} />);
}

beforeEach(() => {
  mocks.mode = "research";
  mocks.role = "admin";
  mocks.copyText.mockReset().mockResolvedValue(true);
  mocks.deleteProject.mockReset();
  mocks.previewMode.mockReset();
  mocks.updateProject.mockReset();
  mocks.getShareableUrl.mockClear();
  mocks.push.mockReset();
  mocks.replace.mockReset();
  mocks.recordVisit.mockReset();
  mocks.toastSuccess.mockReset();
});

it("shows the project manager as a property row beside the lead", async () => {
  renderProjectDetail();
  await userEvent.click(screen.getByRole("button", { name: "Toggle right sidebar" }));
  expect(screen.getByRole("button", { name: "Change project manager" })).toBeInTheDocument();
  expect(screen.getByText("Coordinator")).toBeInTheDocument();
});

it.each(["Manager", "Open manager log"])("opens the same development issue panel from %s", async (label) => {
  mocks.mode = "development";
  renderProjectDetail("home");
  expect(screen.queryByTestId("manager-issue-detail")).not.toBeInTheDocument();

  if (label === "Open manager log") {
    await userEvent.click(screen.getByRole("button", { name: "Toggle right sidebar" }));
  }
  await userEvent.click(screen.getByRole("button", { name: label }));

  expect(screen.getByRole("dialog")).toBeInTheDocument();
  expect(screen.getByTestId("manager-issue-detail")).toHaveTextContent(PROJECT.manager_issue_id!);
  expect(screen.getByRole("button", { name: "Manager memory" })).toBeInTheDocument();
  expect(mocks.push).not.toHaveBeenCalled();
});

it("keeps the coordination view and its selection in the address, and drops them with the tab", async () => {
  mocks.mode = "development";
  renderProjectDetail("home");
  await userEvent.click(screen.getByRole("button", { name: "coordination section" }));
  // Pushed, so Back returns to Home.
  const href: string = mocks.push.mock.calls[0]![0];
  expect(href).toBe("/test-workspace/projects/project-1?view=home&coordination=timeline&event=request%3A1");
});

it("restores a coordination link and changes its selection in place", async () => {
  mocks.mode = "development";
  renderWithI18n(<ProjectDetailHarness initialView="home" extra={{ coordination: "topology", event: "request:1" }} />);
  await userEvent.click(screen.getByRole("button", { name: '{"view":"topology","selection":{"exchange":"request:1"}}' }));
  expect(mocks.replace).toHaveBeenLastCalledWith("/test-workspace/projects/project-1?view=home&coordination=timeline&with=i2");
  await userEvent.click(screen.getByRole("tab", { name: "Files" }));
  expect(mocks.replace).toHaveBeenLastCalledWith("/test-workspace/projects/project-1?view=files");
});

it.each(["development", "research"] as const)("offers a direct coordination topology tab in %s", async (mode) => {
  mocks.mode = mode;
  renderProjectDetail(mode === "research" ? "tree" : "home");
  const coordination = screen.getByRole("tab", { name: "Coordination" });
  await userEvent.click(coordination);
  expect(mocks.replace).toHaveBeenLastCalledWith("/test-workspace/projects/project-1?view=home&coordination=topology");
  expect(coordination).toHaveAttribute("aria-selected", "true");
  await userEvent.click(screen.getByRole("tab", { name: "Home" }));
  expect(mocks.replace).toHaveBeenLastCalledWith("/test-workspace/projects/project-1?view=home");
});

describe("ProjectDetail view tabs", () => {
  it("routes the research manager to Chat from Home", async () => {
    renderProjectDetail("home");
    await userEvent.click(screen.getByRole("button", { name: "Manager" }));
    expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects/project-1?view=chat");
  });

  it("selects Chat immediately and lets Files interrupt a pending Chat route", async () => {
    const user = userEvent.setup();
    renderWithI18n(
      <React.Suspense fallback={null}>
        <ProjectDetailHarness initialView="tree" node="selected" pendingChat={new Promise<void>(() => {})} />
      </React.Suspense>,
    );
    const tree = screen.getByRole("tab", { name: "Tree" });
    const chat = screen.getByRole("tab", { name: "Chat" });
    const files = screen.getByRole("tab", { name: "Files" });

    await user.click(tree);
    await user.keyboard("{ArrowRight}");
    expect(chat).toHaveFocus();
    expect(tree).toHaveAttribute("aria-selected", "true");
    expect(mocks.replace).not.toHaveBeenCalled();
    await user.keyboard("{Enter}");
    expect(chat).toHaveFocus();
    expect(chat).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("tree-panel")).toBeVisible();

    await user.keyboard("{End}{ArrowLeft} ");
    expect(files).toHaveFocus();
    expect(files).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("files-panel")).toBeVisible();
    expect(mocks.replace.mock.calls).toEqual([
      ["/test-workspace/projects/project-1?view=chat&node=selected"],
      ["/test-workspace/projects/project-1?view=files"],
    ]);
    await user.keyboard("{Home}");
    expect(tree).toHaveFocus();
    expect(files).toHaveAttribute("aria-selected", "true");
  });

  it("keeps one indicator across translated project tabs", async () => {
    const user = userEvent.setup();
    renderWithI18n(<ProjectDetailHarness />, { locale: "zh-Hans" });
    const list = screen.getByRole("tablist");
    const indicator = list.querySelector('[role="presentation"]');
    expect(indicator).toBeInTheDocument();
    for (const name of ["命题树", "对话", "文件"]) {
      const tab = screen.getByRole("tab", { name });
      await user.click(tab);
      expect(tab).toHaveAttribute("aria-selected", "true");
      expect(tab).toHaveFocus();
      expect([...list.querySelectorAll('[role="presentation"]')]).toEqual([indicator]);
    }
  });

  it("keeps the selected node between Tree and Chat and offers Issues in the menu", async () => {
    renderWithI18n(<ProjectDetailHarness initialView="tree" node="selected" />);
    expect(screen.queryByRole("tab", { name: "Issues" })).toBeNull();
    const panel = screen.getByTestId("tree-panel");
    await userEvent.click(screen.getByRole("tab", { name: "Chat" }));
    expect(panel).toHaveAttribute("data-chat", "true");
    expect(panel).toHaveAttribute("data-node", "selected");
    expect(mocks.replace).toHaveBeenLastCalledWith("/test-workspace/projects/project-1?view=chat&node=selected");
    await userEvent.click(screen.getByRole("tab", { name: "Tree" }));
    expect(panel).toHaveAttribute("data-chat", "false");
    expect(panel).toHaveAttribute("data-node", "selected");
    await userEvent.click(screen.getByRole("button", { name: "Issues" }));
    expect(screen.getByTestId("issues-panel")).toBeVisible();
    expect(screen.getByRole("tab", { name: "Issues" })).toHaveAttribute("aria-selected", "true");
  });

  it("keeps Issues in Development and ignores Research chat routes", async () => {
    mocks.mode = "development";
    renderProjectDetail("chat");
    expect(screen.getByTestId("home-panel")).toBeVisible();
    expect(screen.queryByRole("tab", { name: "Chat" })).toBeNull();
    await userEvent.click(screen.getByRole("tab", { name: "Issues" }));
    expect(screen.getByTestId("issues-panel")).toBeVisible();
  });

  it("keeps project health in the Tree run time drawer and opens billing in Swimlanes", async () => {
    renderProjectDetail();
    expect(screen.queryByLabelText("Project health")).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: /Expand/ }));
    expect(screen.getByLabelText("Project health")).toBeInTheDocument();
    expect(screen.queryByText("Loading usage…")).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("tab", { name: /Swimlanes/ }));
    expect(screen.getByLabelText("Project health")).toBeInTheDocument();
    expect(screen.getByText("Loading usage…")).toBeInTheDocument();
  });

  it.each([undefined, "consensus"])("keeps tab, route, and panel aligned from %s", async (initialView) => {
    const user = userEvent.setup();
    renderProjectDetail(initialView);

    for (const [label, view, panel] of [
      ["Home", "home", "home-panel"],
      ["Chat", "chat", "tree-panel"],
      ["Tree", "tree", "tree-panel"],
    ] as const) {
      await user.click(screen.getByRole("tab", { name: label }));
      expect(screen.getByRole("tab", { name: label })).toHaveAttribute("aria-selected", "true");
      expect(screen.getByTestId(panel)).toBeInTheDocument();
      expect(mocks.replace).toHaveBeenLastCalledWith(`/test-workspace/projects/project-1?view=${view}`);
    }
  });
});

describe("ProjectDetail sharing", () => {
  it("passes a direct Tree link to the requested project and node", () => {
    const node = "f1c71001-0000-4000-8000-000000000001";
    renderWithI18n(<ProjectDetailHarness initialView="tree" node={node} />);
    const tree = screen.getByTestId("tree-panel");
    expect(tree).toHaveAttribute("data-project", PROJECT.id);
    expect(tree).toHaveAttribute("data-node", node);
    expect(mocks.replace).not.toHaveBeenCalled();
  });

  it("copies the platform shareable URL instead of the renderer URL", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Copy link" }));

    expect(mocks.getShareableUrl).toHaveBeenCalledWith(
      "/test-workspace/projects/project-1",
    );
    expect(mocks.copyText).toHaveBeenCalledWith(
      "https://app.example/test-workspace/projects/project-1",
    );
  });
});

describe("ProjectDetail project deletion", () => {
  it("requires confirmation and navigates only after deletion succeeds", async () => {
    const user = userEvent.setup();
    renderProjectDetail();

    await user.click(screen.getByRole("button", { name: "Delete project" }));

    expect(screen.getByRole("alertdialog")).toBeInTheDocument();
    expect(mocks.deleteProject).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Delete" }));

    expect(mocks.deleteProject).toHaveBeenCalledWith(
      PROJECT.id,
      expect.objectContaining({ onSuccess: expect.any(Function) }),
    );
    expect(mocks.push).not.toHaveBeenCalled();

    const options = mocks.deleteProject.mock.calls[0]?.[1] as {
      onSuccess: () => void;
    };
    options.onSuccess();

    expect(mocks.toastSuccess).toHaveBeenCalledWith("Project deleted");
    expect(mocks.push).toHaveBeenCalledWith("/test-workspace/projects");
  });

  it("does not offer project deletion to regular members", () => {
    mocks.role = "member";

    renderProjectDetail();

    expect(
      screen.queryByRole("button", { name: "Delete project" }),
    ).not.toBeInTheDocument();
  });
});

it("previews the project mode mapping before committing the change", async () => {
  const user = userEvent.setup();
  mocks.previewMode.mockImplementation((_input, options) =>
    options.onSuccess({ ...PROJECT, mode: "development", mode_mapping: [{ action: "skip", title: "Unlinked node", reason: "node has no backing issue" }] }),
  );
  renderProjectDetail();
  await user.click(screen.getByRole("button", { name: "Toggle right sidebar" }));
  await user.click(screen.getByRole("button", { name: "Mode" }));
  await user.click(screen.getByRole("button", { name: "Development" }));
  expect(mocks.previewMode).toHaveBeenCalledWith({ id: PROJECT.id, mode: "development" }, expect.any(Object));
  expect(screen.getByRole("alertdialog")).toHaveTextContent("Skipped");
  expect(screen.getByRole("alertdialog")).toHaveTextContent("Node has no backing issue");
  await user.click(screen.getByText("Skipped", { exact: true }));
  expect(screen.getByRole("alertdialog")).toHaveTextContent("Unlinked node");
  expect(mocks.updateProject).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Change mode" }));
  expect(mocks.updateProject).toHaveBeenCalledWith({ id: PROJECT.id, mode: "development" }, expect.any(Object));
});
