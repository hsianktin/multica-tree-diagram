// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach } from "vitest";
import { screen, fireEvent, waitFor } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";

const createMock = vi.fn().mockResolvedValue({});
const updateMock = vi.fn().mockResolvedValue({});

const row = (id: string, resource_type: string, resource_ref: object, label: string | null = null) => ({
  id,
  project_id: "p1",
  workspace_id: "workspace-1",
  resource_type,
  resource_ref,
  label,
  position: 0,
  created_at: "2026-11-01T00:00:00Z",
  created_by: "u1",
});

const RESOURCES = [
  row("r1", "link", { url: "https://grafana.test/d/latency", kind: "dashboard" }, "Latency"),
  row("r2", "note", { text: "Never push to GitHub.\nKeep patches local." }),
  row("r3", "host", { host: "demo1", user: "xt", workdir: "/mnt/storage/x" }),
];

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey?: unknown[] }) => {
    const key = options?.queryKey?.[0];
    if (key === "project-resources") return { data: RESOURCES };
    return { data: [] };
  },
  queryOptions: (options: unknown) => options,
}));

vi.mock("@multica/core/projects", () => ({
  projectResourcesOptions: () => ({ queryKey: ["project-resources"], queryFn: vi.fn() }),
  useCreateProjectResource: () => ({ mutateAsync: createMock, isPending: false }),
  useUpdateProjectResource: () => ({ mutateAsync: updateMock }),
  useDeleteProjectResource: () => ({ mutateAsync: vi.fn() }),
}));

vi.mock("@multica/core/config", () => ({
  useConfigStore: (selector: (state: { localWorktreeSupported: boolean }) => unknown) =>
    selector({ localWorktreeSupported: false }),
}));

vi.mock("@multica/core/runtimes", () => ({
  runtimeListOptions: () => ({ queryKey: ["runtimes"], queryFn: vi.fn() }),
  runtimeAdvertisesLocalWorktree: () => true,
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "workspace-1", slug: "ws", repos: [] }),
}));
vi.mock("../../platform/local-directory", () => ({
  isDesktopShell: () => true,
  pickDirectory: vi.fn(),
  validateLocalDirectory: vi.fn(),
}));
vi.mock("../../platform/use-local-daemon-status", () => ({
  useLocalDaemonStatus: () => ({ daemonId: "daemon-1", deviceName: "MacBook", running: true }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

import { ProjectResourcesSection } from "./project-resources-section";

describe("ProjectResourcesSection — links, notes and hosts", () => {
  beforeEach(() => {
    createMock.mockClear();
    updateMock.mockClear();
  });

  it("renders each kind as a row", () => {
    renderWithI18n(<ProjectResourcesSection projectId="p1" />);
    expect(screen.getByRole("link", { name: "Latency" })).toHaveAttribute(
      "href",
      "https://grafana.test/d/latency",
    );
    expect(screen.getByText("dashboard")).toBeInTheDocument();
    // An unlabelled note shows its first line.
    expect(screen.getByText("Never push to GitHub.")).toBeInTheDocument();
    expect(screen.getByText("xt@demo1")).toBeInTheDocument();
  });

  it("adds a host, splitting user@host into its fields", async () => {
    renderWithI18n(<ProjectResourcesSection projectId="p1" />);
    fireEvent.click(screen.getByRole("button", { name: /add resource/i }));
    fireEvent.click(await screen.findByRole("tab", { name: "Host" }));
    fireEvent.change(screen.getByLabelText("ssh alias or user@host"), {
      target: { value: "xt@lab-b" },
    });
    fireEvent.change(screen.getByLabelText("Work directory"), {
      target: { value: "/mnt/storage/projects/x" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(createMock).toHaveBeenCalledTimes(1));
    expect(createMock.mock.calls[0]?.[0]).toEqual({
      label: undefined,
      resource_type: "host",
      resource_ref: {
        host: "lab-b",
        user: "xt",
        workdir: "/mnt/storage/projects/x",
        note: undefined,
      },
    });
  });

  it("adds a note from the textarea", async () => {
    renderWithI18n(<ProjectResourcesSection projectId="p1" />);
    fireEvent.click(screen.getByRole("button", { name: /add resource/i }));
    fireEvent.click(await screen.findByRole("tab", { name: "Note" }));
    fireEvent.change(screen.getByLabelText("Title (optional)"), {
      target: { value: "Deploy rule" },
    });
    fireEvent.change(screen.getByLabelText(/standing instruction/i), {
      target: { value: "  Deploy only from demo1.  " },
    });
    fireEvent.click(screen.getByRole("button", { name: "Add" }));

    await waitFor(() => expect(createMock).toHaveBeenCalledTimes(1));
    expect(createMock.mock.calls[0]?.[0]).toEqual({
      label: "Deploy rule",
      resource_type: "note",
      resource_ref: { text: "Deploy only from demo1." },
    });
  });

  it("edits a link in place, clearing its label", async () => {
    renderWithI18n(<ProjectResourcesSection projectId="p1" />);
    fireEvent.click(screen.getAllByTitle("Edit")[0]!);
    const url = await screen.findByDisplayValue("https://grafana.test/d/latency");
    fireEvent.change(url, { target: { value: "https://grafana.test/d/errors" } });
    fireEvent.change(screen.getByDisplayValue("Latency"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Save" }));

    await waitFor(() => expect(updateMock).toHaveBeenCalledTimes(1));
    expect(updateMock.mock.calls[0]?.[0]).toEqual({
      resourceId: "r1",
      data: {
        label: "",
        resource_ref: { url: "https://grafana.test/d/errors", kind: "dashboard", note: undefined },
      },
    });
  });

  it("opens a host for editing as user@host", async () => {
    renderWithI18n(<ProjectResourcesSection projectId="p1" />);
    fireEvent.click(screen.getAllByTitle("Edit")[2]!);
    expect(await screen.findByDisplayValue("xt@demo1")).toBeInTheDocument();
    expect(screen.getByDisplayValue("/mnt/storage/x")).toBeInTheDocument();
  });
});
