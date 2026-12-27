import type { ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { ComputeJobSchema, computeKeys } from "@multica/core/compute";
import { renderWithI18n } from "../../test/i18n";
import { ProjectSwimlanes, ProjectTelemetryDrawer } from "./project-swimlanes";

vi.mock("@multica/core/api", () => ({
  api: { getProjectTree: vi.fn(), getProjectSwimlanes: vi.fn(), listCompute: vi.fn() },
}));
vi.mock("@multica/core/realtime", () => ({ useProjectTreeScope: vi.fn() }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    computeJob: (id: string) => `/compute?job=${id}`,
    projectDetail: (id: string) => `/projects/${id}`,
  }),
}));
vi.mock("../../navigation", () => ({
  AppLink: ({ href, children }: { href: string; children: ReactNode }) => <a href={href}>{children}</a>,
}));

afterEach(cleanup);
const since = "2026-12-11T00:00:00Z";
const job = ComputeJobSchema.parse({
  id: "j", project_id: "p", node_id: "n", node_title: "Estimate", workload: "Calibrate", hostname: "host",
  status: "running", created_at: "2026-12-11T06:00:00Z", started_at: "2026-12-11T12:00:00Z",
});

function setup(drawer: boolean, failed = false) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const props = {
    wsId: "ws", projectId: "p", filters: { frontOnly: false, hideFinished: false },
    onOpenNode: vi.fn(), onFiltersChange: vi.fn(),
  };
  vi.mocked(api.getProjectTree).mockResolvedValue(PropositionTreeSchema.parse({ nodes: [{
    id: "n", workspace_id: "ws", project_id: "p", title: "Estimate", status: "pending",
    relation_type: "ROOT", created_at: since, updated_at: since,
  }] }));
  vi.mocked(api.getProjectSwimlanes).mockResolvedValue({
    since, project_id: "p", truncated: false, task_statuses: { task: "completed" },
    spans: [{
      id: "agent", node_id: "n", task_id: "task", started_at: since, ended_at: job.created_at,
      state_kind: "thinking", tool_name: "", parallelism: false,
    }],
  });
  if (failed) vi.mocked(api.listCompute).mockRejectedValue(new Error("Offline"));
  else vi.mocked(api.listCompute).mockResolvedValue({ hosts: [], jobs: [job] });
  renderWithI18n(
    <QueryClientProvider client={client}>
      {drawer ? <ProjectTelemetryDrawer {...props} onOpenSwimlanes={vi.fn()} />
        : <ProjectSwimlanes {...props} focusId={null} />}
    </QueryClientProvider>,
  );
  return { client, ...props };
}

it("shows both compute phases in the folded summary and opens the node from the expanded lane", async () => {
  const { onOpenNode } = setup(true);
  const toggle = screen.getByRole("button", { name: /Run time/ });
  await waitFor(() => expect(toggle).toHaveAccessibleDescription(/Compute queued · 6 hr.*Compute running · 12 hr/));
  expect(toggle).toHaveTextContent("24 hr");
  fireEvent.click(toggle);
  const lane = await screen.findByRole("button", { name: "Show Estimate in Tree" });
  expect(lane).toHaveAccessibleDescription(/Compute queued · Calibrate · host.*Compute running · Calibrate/);
  fireEvent.click(lane);
  expect(onOpenNode).toHaveBeenCalledWith("n");
  expect(toggle).toHaveAttribute("aria-expanded", "false");
});

it("updates the full chart and elapsed time on job completion without another agent span", async () => {
  const { client } = setup(false);
  const lane = await screen.findByRole("button", { name: "Show Estimate in Tree" });
  expect(api.listCompute).toHaveBeenCalledWith({ projectId: "p" });
  const queued = lane.querySelector('[data-lane-span="compute_queued"]');
  const running = lane.querySelector('[data-lane-span="compute_running"]');
  expect(queued).toHaveStyle({ left: "25%", width: "25%" });
  expect(running).toHaveStyle({ left: "50%", width: "50%" });
  expect(queued?.parentElement).toBe(running?.parentElement);
  expect(queued?.parentElement?.previousElementSibling?.firstElementChild).toHaveAttribute("data-lane-span", "thinking");
  expect(screen.getByRole("link", { name: /Calibrate/ })).toHaveAttribute("href", "/compute?job=j");
  const scroller = lane.parentElement!.parentElement!;
  scroller.scrollLeft = 40;
  client.setQueryData(computeKeys.list("ws", { projectId: "p" }), {
    hosts: [], jobs: [{ ...job, status: "succeeded", completed_at: "2026-12-11T18:00:00Z" }],
  });
  await waitFor(() => expect(running).toHaveStyle({ width: "25%" }));
  expect(scroller.scrollLeft).toBe(40);
  expect(screen.getByText("Compute running")).toHaveAttribute("data-duration-ms", "21600000");
});

it("keeps the agent chart usable and warns if compute is unavailable", async () => {
  setup(false, true);
  expect(await screen.findByRole("status")).toHaveTextContent("Some compute times are unavailable");
  expect(screen.getByText("Thinking")).toHaveAttribute("data-duration-ms", "21600000");
});
