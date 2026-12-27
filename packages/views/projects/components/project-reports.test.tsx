/**
 * A `?report=<kind>-<version>` link pins the Reports tab to that exact saved
 * report (DEMO1-2821): newer versions must not replace it, a status and a final
 * report with the same number must not be confused, and a link to a report
 * that does not exist must say so rather than show another one.
 */
import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";

const report = (kind: "status" | "final", version: number) => ({
  kind,
  version,
  created_at: "2026-12-01T00:00:00Z",
  trigger_kind: "manual",
  root_status: "running",
  title: `${kind} ${version}`,
});

vi.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey: readonly unknown[] }) =>
    options.queryKey.length === 4
      ? {
          isPending: false,
          data: {
            reports: [report("status", 4), report("final", 3), report("status", 3)],
            schedule: { hours: 0, next_at: null },
            root_status: "running",
          },
        }
      : { isPending: true, data: undefined },
}));

vi.mock("@multica/core/projects/queries", () => ({
  projectReportsOptions: (wsId: string, id: string) => ({ queryKey: ["projects", wsId, "reports", id] }),
  projectReportOptions: (wsId: string, id: string, kind: string, version: number) => ({
    queryKey: ["projects", wsId, "reports", id, kind, version],
  }),
}));

vi.mock("@multica/core/projects/mutations", () => ({
  useProjectReportChange: () => ({ mutate: vi.fn(), isPending: false, isError: false }),
}));

vi.mock("../../i18n", async () => {
  const projects = (await import("../../locales/en/projects.json")).default;
  return {
    useT: () => ({
      t: (select: (bundle: typeof projects) => string) => select(projects),
      i18n: { language: "en" },
    }),
  };
});

vi.mock("../../rich-content", () => ({ RichContent: () => null }));
vi.mock("../../navigation", () => ({ AppLink: () => null }));

import { ProjectReports } from "./project-reports";

function renderReports(requested: Parameters<typeof ProjectReports>[0]["requested"]) {
  return render(
    <ProjectReports wsId="ws-1" projectId="p-1" treeNodeHref={(node) => node} requested={requested} />,
  );
}

const pressed = () =>
  screen.getAllByRole("button").filter((button) => button.getAttribute("aria-pressed") === "true");

describe("ProjectReports linked report", () => {
  it("opens the newest report without a link", () => {
    renderReports(null);
    expect(pressed().map((b) => b.textContent)).toEqual([expect.stringContaining("Status S4")]);
  });

  it("keeps a linked older status report even though a newer one exists", () => {
    renderReports({ kind: "status", version: 3 });
    expect(pressed().map((b) => b.textContent)).toEqual([expect.stringContaining("Status S3")]);
  });

  it("tells a final report apart from the status report with the same version", () => {
    renderReports({ kind: "final", version: 3 });
    expect(pressed().map((b) => b.textContent)).toEqual([expect.stringContaining("Final v3")]);
  });

  it("reports a missing or malformed link instead of showing another report", () => {
    const { unmount } = renderReports({ kind: "final", version: 9 });
    expect(pressed()).toHaveLength(0);
    expect(screen.getByRole("alert").textContent).toBe("This link does not match a saved report.");
    unmount();
    renderReports("invalid");
    expect(pressed()).toHaveLength(0);
    expect(screen.getByRole("alert")).toBeTruthy();
  });

  it("lets the reader move on from the linked report", () => {
    renderReports({ kind: "final", version: 9 });
    fireEvent.click(screen.getByRole("button", { name: /Status S4/ }));
    expect(pressed().map((b) => b.textContent)).toEqual([expect.stringContaining("Status S4")]);
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
