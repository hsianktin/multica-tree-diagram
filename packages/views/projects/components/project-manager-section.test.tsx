import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Project, ProjectManagerMemory } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ProjectManagerMemoryButton, ProjectManagerProperty } from "./project-manager-section";

const mocks = vi.hoisted(() => ({
  role: "admin",
  memory: null as ProjectManagerMemory | null,
  revisions: { revisions: [] as unknown[], has_more: false },
  setManager: vi.fn(),
  saveMemory: vi.fn(),
  openPanel: vi.fn(),

}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: readonly unknown[]; enabled?: boolean }) => {
    switch (options.queryKey?.[0]) {
      case "members":
        return { data: [{ user_id: "user-1", name: "User One", role: mocks.role }] };
      case "agents":
        return { data: [{ id: "agent-1", name: "Coordinator", archived_at: null }, { id: "agent-2", name: "Old", archived_at: "2026-01-01" }] };
      case "manager-memory":
        return { data: mocks.memory, refetch: vi.fn(async () => ({ data: mocks.memory })) };
      case "manager-revisions":
        return { data: mocks.revisions };
      default:
        return { data: undefined };
    }
  },
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
  agentListOptions: () => ({ queryKey: ["agents"] }),
}));
vi.mock("@multica/core/projects/queries", () => ({
  projectManagerMemoryOptions: () => ({ queryKey: ["manager-memory"] }),
  projectManagerRevisionsOptions: () => ({ queryKey: ["manager-revisions"] }),
}));
vi.mock("@multica/core/projects/mutations", () => ({
  useSetProjectManager: () => ({ mutate: mocks.setManager, isPending: false }),
  useSaveProjectManagerMemory: () => ({ mutate: mocks.saveMemory, isPending: false }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (state: { user: { id: string } }) => unknown) => selector({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (type: string, id: string) => `${type}:${id}` }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../editor", () => ({ ReadonlyContent: ({ content }: { content: string }) => <div>{content}</div> }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

function project(managerId: string | null): Project {
  return {
    id: "p1", workspace_id: "ws", title: "Energy bound", description: null, icon: null,
    status: "in_progress", priority: "none", lead_type: null, lead_id: null,
    manager_agent_id: managerId, manager_issue_id: managerId ? "manager-issue-1" : null, start_date: null, due_date: null,
    created_at: "", updated_at: "", issue_count: 0, done_count: 0, resource_count: 0,
  } as Project;
}

// The Manager row in Properties, the same place and interaction as Lead.
function renderProperty(managerId: string | null) {
  return renderWithI18n(<ProjectManagerProperty wsId="ws" project={project(managerId)} onOpenManager={mocks.openPanel} />);
}

beforeEach(() => {
  mocks.role = "admin";
  mocks.memory = { project_id: "p1", revision: 3, body: "## Verified\n- Lemma B", editor_type: "agent", editor_id: "agent-1", note: "reconciled", created_at: "2026-11-17T00:00:00Z" };
  mocks.revisions = { revisions: [], has_more: false };
  for (const fn of [mocks.setManager, mocks.saveMemory, mocks.openPanel]) fn.mockReset();
});

describe("ProjectManagerProperty", () => {
  it("shows the manager and log shortcut without giving members an assignment control", async () => {
    mocks.role = "member";
    renderProperty("agent-1");
    expect(screen.getByText("agent:agent-1")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Change project manager" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Open manager log" }));
    expect(mocks.openPanel).toHaveBeenCalledOnce();
  });

  it("lets an admin assign a manager from the property row, active agents only", async () => {
    const user = userEvent.setup();
    renderProperty(null);
    await user.click(screen.getByRole("button", { name: "Change project manager" }));
    expect(screen.queryByText("Old")).not.toBeInTheDocument();
    await user.click(screen.getByText("Coordinator"));
    expect(mocks.setManager).toHaveBeenCalledWith({ projectId: "p1", managerAgentId: "agent-1" }, expect.anything());
  });

  it("lets an admin replace or remove the manager from the property row", async () => {
    const user = userEvent.setup();
    renderProperty("agent-1");
    await user.click(screen.getByRole("button", { name: "Change project manager" }));
    await user.click(screen.getByText("Remove manager"));
    expect(mocks.setManager).toHaveBeenCalledWith({ projectId: "p1", managerAgentId: null }, expect.anything());
  });

});

describe("ProjectManagerMemoryButton", () => {
  it("is available to owners and admins", () => {
    mocks.role = "member";
    const { container } = renderWithI18n(<ProjectManagerMemoryButton wsId="ws" projectId="p1" />);
    expect(container).toBeEmptyDOMElement();
  });

  it("saves an edit against the revision it started from and surfaces a conflict", async () => {
    const user = userEvent.setup();
    const { ApiError } = await import("@multica/core/api");
    mocks.saveMemory.mockImplementation((_vars: unknown, opts: { onError: (e: unknown) => void }) =>
      opts.onError(new ApiError("conflict", 409, "Conflict")),
    );
    renderWithI18n(<ProjectManagerMemoryButton wsId="ws" projectId="p1" />);
    await user.click(screen.getByText("Manager memory"));
    expect(await screen.findByText(/Lemma B/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Edit" }));
    const editor = screen.getByRole("textbox", { name: "Manager memory" });
    await user.type(editor, "\n- Lemma A");
    await user.type(screen.getByPlaceholderText("What changed and why (optional)"), "added A");
    await user.click(screen.getByRole("button", { name: "Save revision" }));
    expect(mocks.saveMemory).toHaveBeenCalledWith(
      { projectId: "p1", expected_revision: 3, body: "## Verified\n- Lemma B\n- Lemma A", note: "added A" },
      expect.anything(),
    );
    await waitFor(() => expect(screen.getByText(/saved a newer revision/)).toBeInTheDocument());
    // The draft survives the conflict.
    expect(screen.getByRole("textbox", { name: "Manager memory" })).toHaveValue("## Verified\n- Lemma B\n- Lemma A");
  });
});
