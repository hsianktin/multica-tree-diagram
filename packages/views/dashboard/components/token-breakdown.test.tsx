// @vitest-environment jsdom

import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import { TokenBreakdown } from "./token-breakdown";

vi.mock("@multica/core/api", () => ({ api: { getDashboardTokens: vi.fn() } }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function renderTable(scope: { issueId?: string; projectId?: string }) {
  const row = {
    agent_id: "a", agent: "Alpha", project_id: "p", project: "Demo",
    issue_id: "i", issue: "#1 First", input_tokens: 10, cache_read_tokens: 90, output_tokens: 5,
  };
  const fetch = vi.mocked(api.getDashboardTokens).mockResolvedValue([
    row, { ...row, agent_id: "b", agent: "Beta", input_tokens: 200, cache_read_tokens: 0 },
  ]);
  renderWithI18n(
    <QueryClientProvider client={new QueryClient()}>
      <TokenBreakdown {...scope} />
    </QueryClientProvider>,
  );
  return fetch;
}

it("aggregates weighted hits and switches dimensions and rolling windows", async () => {
  const fetch = renderTable({ projectId: "p" });
  await screen.findByText("Alpha");
  expect(fetch).toHaveBeenCalledWith("7d", "p", null);
  const total = within(screen.getByRole("row", { name: /Total/ }));
  expect(total.getByText("30%")).toBeTruthy();
  expect(total.getByText("210")).toBeTruthy();
  expect(total.getByText("10")).toBeTruthy();
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "issue" } });
  expect(screen.getByText("#1 First")).toBeTruthy();
  fireEvent.change(screen.getByRole("combobox"), { target: { value: "detail" } });
  expect(screen.getAllByText("Demo")).toHaveLength(2);
  for (const period of ["24h", "30d", "All time"]) {
    fireEvent.click(screen.getByText(period));
    await screen.findByText("Alpha");
    expect(fetch).toHaveBeenLastCalledWith(period === "All time" ? "all" : period, "p", null);
  }
});

it("keeps an issue scoped to its own agents and starts with all history", async () => {
  const fetch = renderTable({ issueId: "i" });
  await screen.findByText("Beta");
  expect(fetch).toHaveBeenCalledWith("all", null, "i");
  expect(screen.queryByRole("combobox")).toBeNull();
  fireEvent.click(screen.getByText("24h"));
  await screen.findByText("Alpha");
  expect(fetch).toHaveBeenLastCalledWith("24h", null, "i");
});
