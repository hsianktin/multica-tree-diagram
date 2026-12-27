import React from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Issue, Project } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { ProjectHome } from "./project-home";

const mocks = vi.hoisted(() => ({
  copyText: vi.fn(),
  openModal: vi.fn(),
  settings: {} as Record<string, unknown>,
  issues: [] as Issue[],
  runByAgent: [] as { agent_id: string; total_seconds: number; task_count: number; failed_count: number; cancelled_count: number }[],
}));

vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: mocks.copyText }));
vi.mock("sonner", () => ({ toast: { success: vi.fn() } }));

vi.mock("@tanstack/react-query", () => ({
  queryOptions: (options: unknown) => options,
  useQuery: (options: { queryKey?: readonly unknown[] }) => {
    switch (options.queryKey?.[0]) {
      case "home-issues":
        return { data: mocks.issues, isLoading: false };
      case "run-by-agent":
        return { data: mocks.runByAgent, isLoading: false };
      default:
        return { data: undefined, isLoading: false };
    }
  },
}));

vi.mock("@multica/core/issues/queries", () => ({
  projectHomeIssuesOptions: () => ({ queryKey: ["home-issues"] }),
}));
vi.mock("@multica/core/dashboard", () => ({
  dashboardRunTimeDailyOptions: () => ({ queryKey: ["run-daily"] }),
  dashboardAgentRunTimeOptions: () => ({ queryKey: ["run-by-agent"] }),
}));
// The section has its own suite in coordination/coordination.test.tsx.
vi.mock("./coordination/section", () => ({ CoordinationSection: () => null }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ issueDetail: (id: string) => `/ws/issues/${id}` }),
  useCurrentWorkspace: () => ({ id: "workspace-1", settings: mocks.settings }),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: mocks.openModal }) },
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => `name:${id}` }),
}));
vi.mock("../../issues/utils/status-label", () => ({
  useStatusLabel: () => (key: string) => `status:${key}`,
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../editor", () => ({
  ContentEditor: ({ value }: { value: string }) => <div data-testid="brief">{value}</div>,
  ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div>,
}));
vi.mock("@multica/core/projects/mutations", () => ({
  useUpdateProject: () => ({ mutate: vi.fn() }),
}));
vi.mock("./project-resources-section", () => ({ ProjectResourcesSection: () => null }));
vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  DropdownMenuItem: ({ children, onClick, disabled }: { children: React.ReactNode; onClick?: () => void; disabled?: boolean }) => (
    <button type="button" onClick={onClick} disabled={disabled}>
      {children}
    </button>
  ),
}));
vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: () => null,
}));

const PROJECT: Project = {
  id: "project-1",
  workspace_id: "workspace-1",
  title: "Launch Plan",
  description: "Ship the launch.\n\nSecond paragraph.",
  icon: "🚀",
  status: "in_progress",
  priority: "high",
  lead_type: null,
  lead_id: null,
  start_date: null,
  due_date: null,
  created_at: "2026-06-01T00:00:00Z",
  updated_at: "2026-06-01T00:00:00Z",
  issue_count: 4,
  done_count: 1,
  resource_count: 0,
};

let seq = 0;
function issue(status: Issue["status"], patch: Partial<Issue> = {}): Issue {
  seq += 1;
  return {
    id: `issue-${seq}`,
    workspace_id: "workspace-1",
    number: seq,
    identifier: `LP-${seq}`,
    title: `Issue ${seq}`,
    description: null,
    status,
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: PROJECT.id,
    position: seq,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-06-01T00:00:00Z",
    updated_at: "2026-06-02T00:00:00Z",
    ...patch,
  } as Issue;
}

function renderHome(onOpenIssues = vi.fn()) {
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/ws/projects/project-1",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path: string) => path,
  };
  renderWithI18n(
    <NavigationProvider value={adapter}>
      <ProjectHome project={PROJECT} onOpenIssues={onOpenIssues} />
    </NavigationProvider>,
  );
  return onOpenIssues;
}

globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

beforeEach(() => {
  seq = 0;
  mocks.copyText.mockReset().mockResolvedValue(true);
  mocks.runByAgent = [];
  mocks.settings = {};
  mocks.openModal.mockReset();
});

describe("ProjectHome", () => {
  it("shows progress the way the server counts it: cancelled is closed", () => {
    mocks.issues = [
      issue("in_progress", { title: "Build it", assignee_type: "agent", assignee_id: "agent-1" }),
      issue("todo"),
      issue("done"),
      issue("cancelled"),
    ];
    renderHome();

    expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("Launch Plan");
    expect(screen.getByText("Ship the launch.")).toBeInTheDocument();
    expect(screen.getByText("2/4")).toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "status:in_progress" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { level: 2, name: "status:blocked" })).not.toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Build it/ })).toHaveAttribute("href", "/ws/issues/issue-1");
  });

  it("puts blocked work first, orders what is next by priority, and links to the rest", async () => {
    mocks.issues = [
      issue("todo", { title: "Low one", priority: "low" }),
      issue("blocked", { title: "Stuck" }),
      issue("todo", { title: "Urgent one", priority: "urgent" }),
      ...Array.from({ length: 6 }, () => issue("todo", { priority: "medium" })),
    ];
    const onOpenIssues = renderHome();

    const headings = screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent);
    expect(headings.indexOf("status:blocked")).toBeLessThan(headings.indexOf("Up next"));
    const links = screen.getAllByRole("link").map((a) => a.textContent ?? "");
    expect(links.findIndex((l) => l.includes("Urgent one"))).toBeLessThan(links.findIndex((l) => l.includes("Issue 4")));
    expect(links.some((l) => l.includes("Low one"))).toBe(false);

    await userEvent.click(screen.getByRole("button", { name: "Show all 8" }));
    expect(onOpenIssues).toHaveBeenCalled();
  });

  it("renders dollar-delimited math in Project Home issue rows", () => {
    mocks.issues = [
      issue("todo", {
        title: String.raw`Free energy change $\Delta F$ vs. force $F$`,
      }),
    ];

    renderHome();

    const row = document.querySelector('a[href="/ws/issues/issue-1"]');
    expect(row).not.toBeNull();
    expect(row?.querySelectorAll(".katex")).toHaveLength(2);
    expect(row?.textContent).toContain("Free energy change");
  });

  it("merges agent run time into the crew and the activity total", () => {
    mocks.issues = [issue("done", { assignee_type: "agent", assignee_id: "agent-1" })];
    mocks.runByAgent = [{ agent_id: "agent-1", total_seconds: 5400, task_count: 3, failed_count: 0, cancelled_count: 0 }];
    renderHome();

    expect(screen.getByText("name:agent-1")).toBeInTheDocument();
    expect(screen.getAllByText("1.5h").length).toBeGreaterThan(0);
  });

  it("copies a Markdown digest an agent can read from the overflow menu", async () => {
    mocks.issues = [issue("in_progress", { title: "Build it", assignee_type: "agent", assignee_id: "agent-1" }), issue("done")];
    renderHome();

    await userEvent.click(screen.getByRole("button", { name: "Copy as Markdown" }));
    const md = mocks.copyText.mock.calls[0]?.[0] as string;
    expect(md).toContain("# 🚀 Launch Plan");
    expect(md).toContain("progress: 1/2 (50%)");
    expect(md).toContain("- LP-1 Build it [in_progress] — name:agent-1");
    expect(md).toContain("Ship the launch.\n\nSecond paragraph.");
  });

  it("invites the first issue when the project is empty", async () => {
    mocks.issues = [];
    renderHome();
    expect(screen.getByText("No issues yet")).toBeInTheDocument();
    const buttons = screen.getAllByRole("button", { name: "New issue" });
    await userEvent.click(buttons[buttons.length - 1]!);
    expect(mocks.openModal).toHaveBeenCalledWith("create-issue", { project_id: "project-1" });
  });

  it("applies the project's override on top of the shared template", () => {
    mocks.issues = [issue("in_progress")];
    mocks.settings = {
      project_home: {
        root: { sections: [{ type: "hero" }, { type: "lanes" }, { type: "rhythm" }] },
        projects: {
          "project-1": {
            hide: ["rhythm"],
            add: [{ type: "links", id: "downloads", title: "Download", items: [{ label: "Windows", url: "https://x/Setup.exe", note: "x64" }] }],
          },
          other: { hide: ["lanes"] },
        },
      },
    };
    renderHome();

    expect(screen.getByRole("link", { name: /Windows/ })).toHaveAttribute("href", "https://x/Setup.exe");
    expect(screen.getByRole("heading", { level: 2, name: "Download" })).toBeInTheDocument();
    expect(screen.queryByText(/Agent time/)).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { level: 2, name: "status:in_progress" })).toBeInTheDocument();
    // No actions section in this template: no action row.
    expect(screen.queryByRole("button", { name: "New issue" })).not.toBeInTheDocument();
  });
});
