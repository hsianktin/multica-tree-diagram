import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../test/i18n";
import {
  ANTIGRAVITY_QUOTA_KEY,
  STEPFUN_QUOTA_KEY,
  quotaAccountKey,
} from "@multica/core/workspace/features";

const mockUpdateWorkspace = vi.hoisted(() => vi.fn());
const mockSetQueryData = vi.hoisted(() => vi.fn());
const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());

const workspaceRef = vi.hoisted(() => ({
  current: {
    id: "workspace-1",
    name: "Acme",
    slug: "acme",
    settings: {} as Record<string, unknown>,
    repos: [],
  },
}));
type MemberRole = "owner" | "admin" | "member";
const membersRef = vi.hoisted(() => ({
  current: [{ user_id: "user-1", role: "owner" as MemberRole }],
}));
const quotaRef = vi.hoisted(() => ({
  current: {
    configured: true,
    fetched_at: null,
    accounts: [
      {
        provider: "codex",
        name: "Codex",
        kind: "subscription",
        plan: "Pro",
        read_at: null,
        windows: [],
      },
    ],
    providers: {},
  } as Record<string, unknown>,
}));
const projectsRef = vi.hoisted(() => ({
  current: [{ id: "p1", title: "Paper One" }],
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: (opts: { queryKey: unknown[] }) => {
    const key = JSON.stringify(opts.queryKey);
    if (key.includes("members")) return { data: membersRef.current };
    if (key.includes("quota")) return { data: quotaRef.current };
    if (key.includes("projects")) return { data: projectsRef.current };
    return { data: undefined };
  },
  useQueryClient: () => ({
    getQueryData: () => [workspaceRef.current],
    setQueryData: mockSetQueryData,
  }),
  queryOptions: <T,>(opts: T) => opts,
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (select: (state: { user: { id: string } }) => unknown) =>
    select({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => workspaceRef.current,
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
  workspaceKeys: { list: () => ["workspaces"] },
}));
vi.mock("@multica/core/agents", async () => {
  const actual = await vi.importActual<typeof import("@multica/core/agents")>("@multica/core/agents");
  return { ...actual, agentQuotaOptions: () => ({ queryKey: ["quota"] }) };
});
vi.mock("@multica/core/projects/queries", () => ({
  projectListOptions: () => ({ queryKey: ["projects"] }),
}));
vi.mock("@multica/core/api", () => ({
  api: { updateWorkspace: mockUpdateWorkspace },
}));
vi.mock("sonner", () => ({
  toast: { success: mockToastSuccess, error: mockToastError },
}));

import { FeaturesTab } from "./features-tab";

function resetFixtures() {
  vi.clearAllMocks();
  workspaceRef.current = {
    id: "workspace-1",
    name: "Acme",
    slug: "acme",
    settings: {},
    repos: [],
  };
  membersRef.current = [{ user_id: "user-1", role: "owner" }];
  quotaRef.current = {
    configured: true,
    fetched_at: null,
    accounts: [
      {
        provider: "codex",
        name: "Codex",
        kind: "subscription",
        plan: "Pro",
        read_at: null,
        windows: [],
      },
    ],
    providers: {},
  };
  projectsRef.current = [{ id: "p1", title: "Paper One" }];
  mockUpdateWorkspace.mockImplementation(async (_id: string, body: { settings: Record<string, unknown> }) => {
    workspaceRef.current = { ...workspaceRef.current, settings: body.settings };
    return workspaceRef.current;
  });
}

describe("FeaturesTab", () => {
  beforeEach(resetFixtures);

  it("toggles a status bar quota off and preserves unrelated settings", async () => {
    workspaceRef.current.settings = { github_enabled: true };
    const user = userEvent.setup();
    renderWithI18n(<FeaturesTab />);

    expect(screen.getByRole("switch", { name: "Show Codex quota" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Show StepFun Step 5 quota" })).toBeChecked();
    expect(screen.getByRole("switch", { name: "Show Antigravity quota" })).toBeChecked();

    await user.click(screen.getByRole("switch", { name: "Show Codex quota" }));

    await waitFor(() =>
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        settings: {
          github_enabled: true,
          features: {
            status_bar: { hidden_quota: [quotaAccountKey("codex", "Codex")] },
          },
        },
      }),
    );
  });

  it("renders existing hidden quota selections as off", () => {
    workspaceRef.current.settings = {
      features: {
        status_bar: {
          hidden_quota: [STEPFUN_QUOTA_KEY, ANTIGRAVITY_QUOTA_KEY],
        },
      },
    };
    renderWithI18n(<FeaturesTab />);
    expect(screen.getByRole("switch", { name: "Show StepFun Step 5 quota" })).not.toBeChecked();
    expect(screen.getByRole("switch", { name: "Show Antigravity quota" })).not.toBeChecked();
    expect(screen.getByRole("switch", { name: "Show Codex quota" })).toBeChecked();
  });

  it("saves a project's published folder on blur", async () => {
    const user = userEvent.setup();
    renderWithI18n(<FeaturesTab />);

    const input = screen.getByLabelText("Published folder — Paper One");
    await user.type(input, "papers/2026");
    await user.tab();

    await waitFor(() =>
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        settings: {
          features: {
            project_files: { folders: { p1: "papers/2026" } },
          },
        },
      }),
    );
  });

  it("rejects an invalid folder without saving", async () => {
    const user = userEvent.setup();
    renderWithI18n(<FeaturesTab />);

    const input = screen.getByLabelText("Published folder — Paper One");
    await user.type(input, "../escape");
    await user.tab();

    expect(screen.getByText(/relative path without hidden folders/)).toBeInTheDocument();
    expect(mockUpdateWorkspace).not.toHaveBeenCalled();
  });

  it("saves the research Active Front window and daemon ID", async () => {
    const user = userEvent.setup();
    renderWithI18n(<FeaturesTab />);

    const windowInput = screen.getByLabelText("Active Front window (minutes)");
    await user.clear(windowInput);
    await user.type(windowInput, "45");
    await user.tab();

    await waitFor(() =>
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        settings: {
          features: {
            research: {
              default_project_mode: "development",
              front_window_minutes: 45,
              personal_daemon_id: "",
            },
          },
        },
      }),
    );

    const daemonInput = screen.getByLabelText("Personal research daemon ID");
    await user.type(daemonInput, "daemon-123");
    await user.tab();

    await waitFor(() =>
      expect(mockUpdateWorkspace).toHaveBeenLastCalledWith("workspace-1", {
        settings: {
          features: {
            research: {
              default_project_mode: "development",
              front_window_minutes: 45,
              personal_daemon_id: "daemon-123",
            },
          },
        },
      }),
    );
  });

  it("shows read-only state for workspace members", () => {
    membersRef.current = [{ user_id: "user-1", role: "member" }];
    renderWithI18n(<FeaturesTab />);
    expect(screen.getByText(/Only workspace owners and admins/)).toBeInTheDocument();
    expect(screen.getByLabelText("Published folder — Paper One")).toBeDisabled();
    expect(screen.getByRole("switch", { name: "Show Codex quota" })).toHaveAttribute("aria-disabled", "true");
  });
});
