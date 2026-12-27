import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import type { ProjectTelemetryBilling as Billing } from "@multica/core/api/project-telemetry-billing-schema";
import { renderWithI18n } from "../../test/i18n";
import { ProjectTelemetryBilling, ProjectTelemetryHealth } from "./project-telemetry-billing";

vi.mock("@multica/core/api", () => ({
  api: { getProjectTelemetryBilling: vi.fn() },
}));

const empty = {
  tokens: { input_tokens: 0, output_tokens: 0, cached_input_tokens: 0, inference_tokens: 0 },
  by_source: {},
  wall_ms: 0,
  queue_key_ms: 0,
  effective_ms: 0,
};
const request = { input_tokens: 80_000, output_tokens: 100, cached_input_tokens: 20_000, inference_tokens: 100_000 };
const turn = { input_tokens: 200, output_tokens: 30, cached_input_tokens: 200, inference_tokens: 400 };
const apportioned = { input_tokens: 200, output_tokens: 20, cached_input_tokens: 200, inference_tokens: 400 };
const pruned = { input_tokens: 50, output_tokens: 5, cached_input_tokens: 5, inference_tokens: 55 };
const rootDirect = { ...empty, tokens: turn, by_source: { provider_turn: turn }, wall_ms: 10_000, effective_ms: 10_000 };
const prunedDirect = { ...empty, tokens: pruned, by_source: { provider: pruned }, wall_ms: 10_000, effective_ms: 10_000 };
const branchTotal = {
  tokens: { input_tokens: 80_200, output_tokens: 120, cached_input_tokens: 20_200, inference_tokens: 100_400 },
  by_source: { provider: request, apportioned },
  wall_ms: 80_000,
  queue_key_ms: 75_000,
  effective_ms: 5_000,
};
const projectTotal = {
  tokens: { input_tokens: 80_450, output_tokens: 155, cached_input_tokens: 20_405, inference_tokens: 100_855 },
  by_source: {
    provider: { input_tokens: 80_050, output_tokens: 105, cached_input_tokens: 20_005, inference_tokens: 100_055 },
    provider_turn: turn,
    apportioned,
  },
  wall_ms: 100_000,
  queue_key_ms: 75_000,
  effective_ms: 25_000,
};

const billing: Billing = {
  workspace_id: "ws",
  project_id: "project",
  since: "2026-12-10T00:00:00Z",
  until: "2026-12-11T00:00:00Z",
  health: { occupied_slots: 3, tokens_24h: 101_010, queue_key_share: 0.75, prefix_cache_hit_rate: 20_405 / 100_855 },
  branches: [
    {
      node_id: "root",
      title: "Root",
      status: "running",
      parent_id: null,
      depth: 0,
      descendant_count: 3,
      subtree: projectTotal,
      direct: rootDirect,
      high_spend_no_progress: false,
      abnormal_key_wait: true,
      pruning: { released_slots: 1, estimated_saved_tokens: 180 },
    },
    {
      node_id: "subtree",
      title: "Nested branch",
      status: "running",
      parent_id: "root",
      depth: 1,
      descendant_count: 0,
      subtree: branchTotal,
      direct: branchTotal,
      high_spend_no_progress: true,
      abnormal_key_wait: true,
      pruning: { released_slots: 0, estimated_saved_tokens: null },
    },
    {
      node_id: "pruned",
      title: "Pruned branch",
      status: "pruned",
      parent_id: "root",
      depth: 1,
      descendant_count: 0,
      subtree: prunedDirect,
      direct: prunedDirect,
      high_spend_no_progress: false,
      abnormal_key_wait: false,
      pruning: { released_slots: 1, estimated_saved_tokens: 180 },
    },
    {
      node_id: "empty",
      title: "Unused branch",
      status: "pending",
      parent_id: "root",
      depth: 1,
      descendant_count: 0,
      subtree: empty,
      direct: empty,
      high_spend_no_progress: false,
      abnormal_key_wait: false,
      pruning: { released_slots: 0, estimated_saved_tokens: null },
    },
  ],
  total: projectTotal,
  unlinked: empty,
};

describe("project billing and health", () => {
  const props = { wsId: "ws", projectId: "project" };

  it("shares one scoped read and renders all four health values", async () => {
    const client = new QueryClient();
    vi.mocked(api.getProjectTelemetryBilling).mockClear().mockResolvedValue(billing);
    renderWithI18n(
      <QueryClientProvider client={client}>
        <ProjectTelemetryHealth {...props} />
        <ProjectTelemetryBilling {...props} />
      </QueryClientProvider>,
    );
    const health = within(screen.getByLabelText("Project health"));
    expect(await health.findByText("3")).toBeVisible();
    expect(health.getByText("101,010", { exact: false })).toBeVisible();
    expect(health.getByText("75%")).toBeVisible();
    expect(health.getByText("20.2%")).toBeVisible();
    expect(health.getByText("incl. estimates")).toBeVisible();
    expect(api.getProjectTelemetryBilling).toHaveBeenCalledExactlyOnceWith("ws", "project", expect.any(AbortSignal));
  });

  it("shows nested usage, source totals, pruning savings and flagged branches", async () => {
    vi.mocked(api.getProjectTelemetryBilling).mockResolvedValue(billing);
    renderWithI18n(
      <QueryClientProvider client={new QueryClient()}>
        <ProjectTelemetryBilling {...props} />
      </QueryClientProvider>,
    );
    const table = await screen.findByRole("table", { name: /last 24 hours/i });
    const root = within(table).getByRole("row", { name: /Root root/i });
    const nested = within(table).getByRole("row", { name: /Nested branch subtree/i });
    const pruned = within(table).getByRole("row", { name: /Pruned branch pruned/i });
    const unused = within(table).getByRole("row", { name: /Unused branch empty/i });
    const total = within(table).getByRole("row", { name: /Project total/i });
    expect(table).toHaveAccessibleName(/fresh input, cached input, and output/i);
    expect(within(root).getByText("101,010")).toBeVisible();
    expect(within(root).getByText("This node · 430")).toBeVisible();
    expect(within(root).getByText("Reported per turn · 430")).toBeVisible();
    expect(within(root).getByText("25%")).toBeVisible();
    expect(within(nested).getByRole("rowheader")).toHaveTextContent("Nested branch");
    expect(within(nested).getByText("High token use · No progress recorded")).toBeVisible();
    expect(within(nested).getByText("Long key wait")).toBeVisible();
    expect(within(nested).getByText("100,520")).toBeVisible();
    expect(within(nested).getByText("Reported per request · 100,100")).toBeVisible();
    expect(within(nested).getByText("Allocated from run total · 420")).toBeVisible();
    expect(within(nested).getByText("20,200 / 100,400")).toBeVisible();
    expect(within(pruned).getByText("≈ 180 tokens saved")).toBeVisible();
    expect(within(unused).getAllByText("—")).toHaveLength(4);
    expect(within(unused).queryByText("Long key wait")).not.toBeInTheDocument();
    expect(within(total).getByText("101,010")).toBeVisible();
  });
});
