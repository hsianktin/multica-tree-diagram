import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../test/i18n";
import { cutPath, managerCircle, type TreeCoordination } from "./proposition-coordination";
import { PropositionGraphView } from "./proposition-graph-view";

vi.mock("@multica/core/realtime", () => ({ useWSEvent: vi.fn(), useWSReconnect: vi.fn() }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ issueDetail: (id: string) => `/ws/issues/${id}` }) }));

const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "running" };
const tree = PropositionTreeSchema.parse({
  nodes: [
    { ...base, id: "root", relation_type: "ROOT", title: "Root" },
    { ...base, id: "leaf", parent_node_id: "root", relation_type: "AND", title: "Leaf" },
  ],
  front_node_ids: [], front: [], stats: { total: 2, live: 0 },
});

it("draws exchanges on the tree's own canvas without the Front controls", () => {
  // Reduced motion settles the layout at once.
  vi.spyOn(window, "matchMedia").mockReturnValue({ matches: true } as MediaQueryList);
  const link = { state: "no_run", group: "stopped", dashed: false, cut: true, pressed: false, dimmed: false, label: "Manager to Leaf" } as const;
  const coordination: TreeCoordination = {
    label: "Exchanges", onSelect: vi.fn(), manager: { label: "Manager", pressed: false, onSelect: vi.fn() },
    links: [{ ...link, id: "x", from: null, to: "leaf" }, { ...link, id: "y", from: "leaf", to: "root", label: "Leaf to Root", cut: false }, { ...link, id: "z", from: "leaf", to: "absent" }],
  };
  const { container, rerender } = renderWithI18n(<PropositionGraphView tree={tree} selectedId={null} onSelectNode={vi.fn()} coordination={coordination} />);
  const links = container.querySelectorAll("[data-coordination-from]");
  expect(links).toHaveLength(2);
  expect(links[0]!.querySelector("path")!.getAttribute("d")).toMatch(/^M[-\d.e]+,[-\d.e]+ Q/);
  expect(container.querySelector("[data-front-hud]")).toBeNull();
  // Nothing here edits the tree.
  expect(screen.queryByRole("button", { name: /child|add/i })).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Manager to Leaf" }));
  expect(coordination.onSelect).toHaveBeenCalledWith("x");
  fireEvent.click(screen.getByRole("button", { name: "Manager" }));
  expect(coordination.manager!.onSelect).toHaveBeenCalled();

  rerender(<PropositionGraphView tree={tree} selectedId={null} onSelectNode={vi.fn()} onBranch={vi.fn()} />);
  expect(container.querySelector("[data-coordination-from]")).toBeNull();
  expect(container.querySelector("[data-front-hud]")).toBeInTheDocument();
  vi.restoreAllMocks();
});

it("places the manager above every node and cuts a line on its way", () => {
  const manager = managerCircle([{ x: 0, y: 10, radius: 5 }, { x: 90, y: -40, radius: 5 }]);
  expect(manager.x + manager.radius).toBe(50);
  expect(manager.y + 2 * manager.radius).toBeLessThan(-40);
  expect(cutPath("M0,0 Q50,0 100,0", 0.5)).toBe("M0,0 Q25,0 50,0");
});
