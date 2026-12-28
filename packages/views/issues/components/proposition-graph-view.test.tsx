import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import userEvent from "@testing-library/user-event";
import { act, fireEvent, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { PropositionTreeSchema, type PropositionTree } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../test/i18n";
import { buildPropositionGraphModel } from "./proposition-graph-model";
import { PropositionGraphView } from "./proposition-graph-view";

const listTimeline = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/api", async (original) => ({
  ...await original<typeof import("@multica/core/api")>(), api: { listTimelinePage: async (id: string) => ({ entries: await listTimeline(id), nextCursor: null }) },
}));
vi.mock("@multica/core/realtime", () => ({ useWSEvent: vi.fn(), useWSReconnect: vi.fn() }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ issueDetail: (id: string) => `/ws/issues/${id}` }) }));
vi.mock("../../navigation", () => ({ AppLink: ({ children, ...props }: React.ComponentProps<"a">) => <a {...props}>{children}</a> }));

it("shows concurrent workers on the Front and the active ancestor only on its own card", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "running" };
  const active = { node_id: "leaf", task_id: "t", agent_id: "worker", run_status: "running" };
  const tree = PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", relation_type: "ROOT", title: "Root" },
      { ...base, id: "leaf", parent_node_id: "root", relation_type: "AND", title: "Leaf" },
    ],
    issue_activity: [{
      node_id: "leaf", issue_id: "i", binding: "direct", identifier: "R-1", title: "Estimate",
      status: "in_progress", last_activity_at: base.created_at, comment_count: 0, run_count: 1,
      active_jobs: [{ id: "job-1234", workload: "simulation", status: "running" }],
    }],
    front_node_ids: ["leaf"], front: [active], stats: { total: 2, live: 2 },
    live_runs: [
      { node_id: "root", task_id: "p", agent_id: "parent", run_status: "queued" },
      active, { ...active, task_id: "t2", agent_id: "peer" },
      { ...active, task_id: "t3", run_status: "queued" },
      { ...active, task_id: "t4", agent_id: "old", expires_at: "2000-01-01T00:00:00Z" },
    ],
  });
  const props = {
    agentNames: new Map([["parent", "Ada"], ["worker", "Lin"], ["peer", "Max"], ["old", "Sam"]]),
    selectedId: null, onSelectNode: vi.fn(), onBranch: vi.fn(),
  };
  const { container, rerender } = renderWithI18n(<PropositionGraphView tree={tree} {...props} />);
  expect(container.querySelector('[data-proposition-container="root"] [data-node-agents]')).toHaveTextContent("Ada · Queued");
  expect(screen.getByLabelText("Compute · 1")).toHaveAttribute("title", "simulation");
  expect(container.querySelector('[data-front-marker="root"]')).toBeNull();
  for (const selector of ['[data-proposition-container="leaf"] [data-node-agents]', '[data-front-marker="leaf"] [data-front-agents]']) {
    expect(container.querySelector(selector)?.textContent).toBe("Lin · Working / Max · Working");
  }
  const rootMarks = [...container.querySelectorAll("[data-root-mark]")].map((mark) =>
    mark.closest<HTMLElement>("[data-proposition-container]")!.dataset.propositionContainer);
  expect(rootMarks).toEqual(tree.nodes.filter((node) => !node.parent_node_id).map(({ id }) => id));
  expect(rootMarks.length).toBeLessThan(tree.nodes.length);
  rerender(<PropositionGraphView tree={{ ...tree, live_runs: [] }} {...props} />);
  expect(container.querySelector("[data-node-agents], [data-front-agents]")).toBeNull();
});

it.each([true, false])("centers a deep-linked node when the canvas opens (initially visible: %s)", (canvasVisible) => {
  const frames = new Map<number, FrameRequestCallback>();
  let nextFrame = 0;
  vi.spyOn(window, "requestAnimationFrame").mockImplementation((callback) => {
    frames.set(++nextFrame, callback);
    return nextFrame;
  });
  vi.spyOn(window, "cancelAnimationFrame").mockImplementation((id) => { frames.delete(id); });
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", pos_x: 0, pos_y: 0, progress_done: 0, progress_total: 1, is_active_front: false, is_critical: false, wait_tag: "", last_active_at: null };
  const tree: PropositionTree = {
    nodes: [
      { ...base, id: "root", status: "proved", relation_type: "ROOT", title: "Root", summary: "", parent_node_id: null, gate_id: null },
      { ...base, id: "target", pos_x: 3000, pos_y: 2000, status: "proved", relation_type: "AND", title: "Target", summary: "", parent_node_id: "root", gate_id: null },
    ], gates: [], front: [], front_node_ids: [], critical_node_ids: [],
    stats: { total: 2, live: 0, proved: 2, refuted: 0, pruned: 0, total_done: 0, total_steps: 0 },
  };
  vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 800, 600));
  Object.defineProperty(HTMLElement.prototype, "clientWidth", { configurable: true, value: 800 });
  Object.defineProperty(HTMLElement.prototype, "clientHeight", { configurable: true, value: 600 });
  const graph = (visible: boolean) => (
    <PropositionGraphView tree={tree} selectedId="target" focusId="target" canvasVisible={visible}
      onSelectNode={vi.fn()} onBranch={vi.fn()} />
  );
  const { container, rerender } = renderWithI18n(graph(canvasVisible), { reactStrictMode: true });
  if (!canvasVisible) {
    expect(frames.size).toBe(0);
    rerender(graph(true));
  }
  const target = screen.getByRole("button", { name: /^Target/ });
  expect(target).toHaveAttribute("aria-pressed", "true");
  const node = buildPropositionGraphModel(tree, false).nodes.find((entry) => entry.item.id === "target")!;
  const openHeight = 600 - (container.querySelector<HTMLElement>("[data-front-hud]")!.offsetHeight + 24);
  const [finishPan] = frames.values();
  expect(finishPan).toBeDefined();
  act(() => finishPan!(performance.now() + 1000));
  expect(container.querySelector("[data-graph-layer]")?.getAttribute("style"))
    .toContain(`translate(${400 - node.x - node.radius}px, ${openHeight / 2 - node.y - node.radius}px)`);
});

it("keeps verdicts visible alongside queued, active and compute follow-ups until they finish", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01" };
  const root = { node_id: "root", task_id: "p", agent_id: "parent", run_status: "running" };
  const leaf = { node_id: "leaf", task_id: "t", agent_id: "worker", run_status: "queued" };
  const row = {
    node_id: "leaf", issue_id: "i", binding: "direct", identifier: "R-1", title: "Follow-up",
    status: "in_progress", last_activity_at: base.created_at, comment_count: 0, run_count: 1,
  };
  const tree = PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", relation_type: "ROOT", title: "Root", status: "proved" },
      { ...base, id: "leaf", parent_node_id: "root", relation_type: "AND", title: "Leaf", status: "refuted" },
    ],
    issue_activity: [{ ...row, active_task_ids: ["t"] }],
    front_node_ids: ["leaf"], front: [leaf], live_runs: [root, leaf],
    stats: { total: 2, live: 2, proved: 1, refuted: 1, total_done: 2, total_steps: 2 },
  });
  const props = {
    agentNames: new Map([["parent", "Ada"], ["worker", "Lin"]]),
    selectedId: null, onSelectNode: vi.fn(), onBranch: vi.fn(),
  };
  const { container, rerender } = renderWithI18n(<PropositionGraphView tree={tree} {...props} />);
  const card = (id: string) => container.querySelector(`[data-proposition-id="${id}"]`);
  expect(card("root")?.parentElement).toHaveTextContent("Ada · Working");
  expect(card("root")?.parentElement).toHaveTextContent("Proved");
  expect(card("leaf")?.parentElement).toHaveTextContent("Lin · Queued");
  expect(card("leaf")?.parentElement).toHaveTextContent("Refuted");
  expect(container.querySelector('[data-hud-segment="front"]')).toHaveAttribute("data-count", "1");
  expect(buildPropositionGraphModel(tree, true).nodes).toHaveLength(2);

  const silent = { ...tree, live_runs: [], front: [], front_node_ids: [] };
  rerender(<PropositionGraphView tree={silent} {...props} />);
  expect(card("leaf")?.parentElement).toHaveTextContent("Active");
  expect(card("root")).not.toHaveAttribute("data-follow-up");
  const compute = PropositionTreeSchema.parse({ ...silent, issue_activity: [{
    ...row, active_jobs: [{ id: "job-1234", workload: "simulation", status: "running" }],
  }] });
  rerender(<PropositionGraphView tree={compute} {...props} />);
  expect(card("leaf")?.parentElement).toHaveTextContent("Compute");
  fireEvent.pointerEnter(card("leaf")!.parentElement!);
  expect(screen.getByLabelText("Compute · 1")).toBeVisible();
  const ended = { ...silent, issue_activity: [] };
  rerender(<PropositionGraphView tree={ended} {...props} />);
  expect(container.querySelector("[data-follow-up], [data-node-agents]")).toBeNull();
  expect(card("leaf")?.parentElement).toHaveTextContent("Refuted");
  expect(buildPropositionGraphModel(ended, true).nodes).toHaveLength(1);
});

it("keeps an idle review unfinished until the last bound issue closes", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01",
    status: "proved", progress_done: 1, progress_total: 1 };
  const row = { node_id: "leaf", issue_id: "i", binding: "direct", identifier: "R-1", title: "Pilot",
    last_activity_at: base.created_at, comment_count: 0, run_count: 1 };
  const snapshot = (status: string, review: string) => PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", relation_type: "ROOT", title: "Root" },
      { ...base, id: "leaf", parent_node_id: "root", relation_type: "AND", title: "Leaf" },
    ],
    issue_activity: [
      { ...row, status },
      { ...row, issue_id: "j", binding: "inherited", status: review },
      { ...row, issue_id: "m", node_id: "root", binding: "manager", status: "in_progress",
        active_task_ids: ["manager-task"], active_jobs: [{ id: "m-job", workload: "report", status: "running" }] },
    ],
    stats: { total: 2, live: 0, proved: 2, total_done: 2, total_steps: 2 },
  });
  const view = (tree: PropositionTree) =>
    <PropositionGraphView tree={tree} selectedId={null} onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const { container, rerender } = renderWithI18n(view(snapshot("in_progress", "in_review")));
  expect(container.querySelector('[data-node-issues="root"]')).toBeNull();
  expect(screen.queryByLabelText("Compute · 1")).toBeNull();
  const card = () => container.querySelector('[data-proposition-id="leaf"]')!;
  expect(card().parentElement).toHaveTextContent("In Progress");
  const review = snapshot("done", "in_review");
  rerender(view(review));
  expect(card().parentElement).toHaveTextContent("In Review");
  expect(card().parentElement!.querySelector('[data-progress="100"], .animate-ping')).toBeNull();
  expect(container.querySelector("[data-front-marker]")).toBeNull();
  expect(container.querySelector("[data-front-hud-summary]")).toHaveTextContent("1/2 nodes complete");
  expect(container.querySelector('[data-hud-segment="waiting"]')).toHaveAttribute("data-count", "1");
  expect(buildPropositionGraphModel(review, true).nodes).toHaveLength(2);
  expect(review.nodes[1]?.status).toBe("proved");

  const closed = snapshot("done", "cancelled");
  rerender(view(closed));
  expect(card().parentElement).toHaveTextContent("Proved");
  fireEvent.pointerEnter(card().parentElement!);
  expect(card().parentElement!.querySelector('[data-progress="100"]')).toBeVisible();
  expect(container.querySelector("[data-front-hud-summary]")).toHaveTextContent("Progress 2/2");
  expect(buildPropositionGraphModel(closed, true).nodes).toHaveLength(1);
});

it("opens linked work and on-demand history without selecting the node or counting a reopening twice", async () => {
  const user = userEvent.setup();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const onSelectNode = vi.fn();
  const row = { node_id: "a", issue_id: "one", identifier: "R-1", title: "CPU baseline",
    binding: "direct", assignee_id: "agent", status: "in_progress", last_activity_at: "2026-12-13", comment_count: 0, run_count: 1 };
  const manager = { ...row, issue_id: "log", binding: "manager", identifier: "R-0", title: "Manage project" };
  const second = { ...row, issue_id: "two", identifier: "R-2", binding: "inherited", title: "Review", status: "done" };
  const view = (rows: typeof row[]) => (
    <QueryClientProvider client={client}>
      <PropositionGraphView selectedId="a" onSelectNode={onSelectNode} onBranch={vi.fn()}
        tree={PropositionTreeSchema.parse({
          nodes: [{ id: "a", title: "Benchmark", status: "proved", relation_type: "ROOT",
            workspace_id: "ws", project_id: "p", created_at: "2026-12-12", updated_at: "2026-12-13" }],
          issue_activity: [manager, ...rows],
        })} />
    </QueryClientProvider>
  );
  listTimeline.mockResolvedValueOnce([
    { type: "activity", id: "1", created_at: "2026-12-12T06:16:08Z", action: "status_changed", details: { from: "in_progress", to: "done" } },
    { type: "activity", id: "2", created_at: "2026-12-13T02:42:19Z", action: "status_changed", details: { from: "done", to: "in_progress" } },
  ]);
  const { rerender } = renderWithI18n(view([row]));
  const node = screen.getByRole("button", { name: /Benchmark/ });
  expect(screen.getByText("Verdict · Proved")).not.toBeVisible();
  fireEvent.pointerEnter(node.parentElement!);
  expect(screen.getByText("Verdict · Proved")).toBeVisible();
  expect(screen.getByRole("link", { name: /R-1.*In Progress.*CPU baseline/ })).toHaveAttribute("href", "/ws/issues/one");
  expect(listTimeline).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "History for R-1" }));
  expect(await screen.findByText("Reopened")).toBeVisible();
  expect(screen.getByText("Completed")).toBeVisible();
  expect(screen.getByText(/Dec 13, 2026/)).toBeVisible();
  expect(listTimeline).toHaveBeenCalledWith("one");
  await user.keyboard("{Escape}");
  rerender(view([row, second]));
  await user.click(screen.getByRole("button", { name: "Open 1" }));
  const open = within(await screen.findByRole("dialog"));
  expect(open.getByRole("link")).toHaveAttribute("href", "/ws/issues/one");
  await user.keyboard("{Escape}");
  await user.click(screen.getByRole("button", { name: "Done 1" }));
  const done = within(await screen.findByRole("dialog"));
  expect(done.getByRole("link")).toHaveAttribute("href", "/ws/issues/two");
  expect(listTimeline).toHaveBeenCalledTimes(1);
  listTimeline.mockRejectedValueOnce(new Error("Offline")).mockResolvedValueOnce([]);
  await user.click(done.getByRole("button", { name: "History for R-2" }));
  expect(await done.findByRole("alert")).toBeVisible();
  await user.click(done.getByRole("button", { name: "Retry" }));
  expect(await done.findByText(/No completion/)).toBeVisible();
  expect(listTimeline).toHaveBeenLastCalledWith("two");
  expect(onSelectNode).not.toHaveBeenCalled();
});

it("fits a wide tree by default and respects manual zoom across updates", async () => {
  const user = userEvent.setup();
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "pending" };
  const tree = PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", title: "Goal", relation_type: "ROOT" },
      ...Array.from({ length: 60 }, (_, i) => ({
        ...base, id: String(i), title: String(i), parent_node_id: "root", relation_type: "AND",
      })),
    ],
  });
  const props = { selectedId: null, onSelectNode: vi.fn(), onBranch: vi.fn() };
  const { container, rerender } = renderWithI18n(<PropositionGraphView tree={tree} {...props} />);
  const canvas = screen.getByRole("region", { name: "Proposition tree" });
  Object.defineProperties(canvas, { clientWidth: { value: 420 }, clientHeight: { value: 400 } });
  const layer = container.querySelector<HTMLElement>("[data-graph-layer]")!;
  const refresh = () => rerender(<PropositionGraphView tree={{ ...tree }} {...props} />);
  refresh();
  expect(layer.style.transform).toContain("scale(0.");
  const fitted = layer.style.transform;
  await user.click(screen.getByRole("button", { name: "Fit tree to view" }));
  expect(layer.style.transform).toBe(fitted);
  await user.click(screen.getByRole("button", { name: "Reset layout" }));
  expect(layer.style.transform).toBe(fitted);
  await user.click(screen.getByRole("button", { name: "Zoom out" }));
  const manual = layer.style.transform;
  expect(manual).not.toBe(fitted);
  refresh();
  expect(layer.style.transform).toBe(manual);
});

it("uses circular verdict colors and stores force preferences per project", async () => {
  const user = userEvent.setup();
  const storageKey = "multica.researchGraph.settings.v1.force-test";
  window.localStorage.removeItem(storageKey);
  const tree = PropositionTreeSchema.parse({ nodes: [{
    id: "n", workspace_id: "ws", project_id: "force-test", title: "Proposition",
    relation_type: "ROOT", status: "proved", created_at: "2026-01-01", updated_at: "2026-01-01",
  }] });
  const view = () => <PropositionGraphView tree={tree} projectId="force-test" selectedId={null}
    onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const { unmount } = renderWithI18n(view());
  expect(screen.getByRole("button", { name: /^Proposition · Proved/ })).toHaveClass("rounded-full", "bg-success");
  await user.click(screen.getByRole("button", { name: "Forces" }));
  expect(screen.getAllByRole("slider")).toHaveLength(6);
  const distanceSlider = screen.getAllByRole("slider").at(3)!;
  distanceSlider.focus();
  await user.keyboard("{End}");
  expect(JSON.parse(window.localStorage.getItem(storageKey)!).forces.distance).toBe(400);
  unmount();
  renderWithI18n(view());
  await user.click(screen.getByRole("button", { name: "Forces" }));
  expect(screen.getAllByRole("slider").at(3)).toHaveAttribute("aria-valuenow", "400");
  await user.click(screen.getByRole("button", { name: "Restore defaults" }));
  expect(JSON.parse(window.localStorage.getItem(storageKey)!).forces.distance).toBe(40);
  window.localStorage.removeItem(storageKey);
});

it("keeps project preferences isolated and inherits saved defaults only when unconfigured", async () => {
  const user = userEvent.setup();
  const key = (id: string) => `multica.researchGraph.settings.v1.${id}`;
  const defaults = "multica.researchGraph.defaults.v1";
  const tuned = { center: 0.01, repel: 3100, link: 0.07, distance: 50, dependency: 600, cluster: 0.2 };
  const other = { center: 0.1, repel: 0, link: 0.3, distance: 400, dependency: 0, cluster: 0 };
  const tree = PropositionTreeSchema.parse({ nodes: [] });
  const view = (id: string) => <PropositionGraphView tree={tree} projectId={id} selectedId={null}
    onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const open = () => user.click(screen.getByRole("button", { name: "Forces" }));
  const values = () => screen.getAllByRole("slider").map(slider => Number(slider.getAttribute("aria-valuenow")));
  try {
    localStorage.setItem(key("a"), JSON.stringify({ forces: tuned }));
    localStorage.setItem(key("b"), JSON.stringify({ forces: other }));
    const { rerender } = renderWithI18n(view("a"), { reactStrictMode: true });
    await open();
    expect(values()).toEqual(Object.values(tuned));
    await user.click(screen.getByRole("button", { name: "Save as default" }));
    await user.click(screen.getByRole("button", { name: "Reset layout" }));
    expect(values()).toEqual(Object.values(tuned));
    rerender(view("b"));
    await open();
    expect(values()).toEqual(Object.values(other));
    rerender(view("a"));
    await open();
    expect(values()).toEqual(Object.values(tuned));
    expect(JSON.parse(localStorage.getItem(key("b"))!).forces).toEqual(other);
    rerender(view("c"));
    await open();
    expect(values()).toEqual(Object.values(tuned));
    expect(localStorage.getItem(key("c"))).toBeNull();
    localStorage.setItem(key("c"), "{invalid JSON");
    rerender(view("b"));
    rerender(view("c"));
    await open();
    expect(values()).toEqual(Object.values(tuned));
    expect(localStorage.getItem(key("c"))).toBe("{invalid JSON");
    await user.click(screen.getByRole("button", { name: "Reset to factory defaults" }));
    expect(values()).toEqual([0.005, 3200, 0.05, 40, 440, 0.1]);
    rerender(view("b"));
    await open();
    expect(values()).toEqual(Object.values(other));
    await user.click(screen.getByRole("button", { name: "Restore defaults" }));
    expect(values()).toEqual([0.005, 3200, 0.05, 40, 440, 0.1]);
  } finally {
    for (const name of [key("a"), key("b"), key("c"), defaults]) localStorage.removeItem(name);
  }
});

it("allows force changes when browser storage is blocked", async () => {
  const user = userEvent.setup();
  const tree = PropositionTreeSchema.parse({ nodes: [] });
  const get = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => { throw new Error("blocked"); });
  const set = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new Error("blocked"); });
  try {
    renderWithI18n(<PropositionGraphView tree={tree} projectId="blocked" selectedId={null}
      onSelectNode={vi.fn()} onBranch={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "Forces" }));
    const distance = screen.getAllByRole("slider").at(3)!;
    expect(distance).toHaveAttribute("aria-valuenow", "40");
    distance.focus();
    await user.keyboard("{End}");
    expect(distance).toHaveAttribute("aria-valuenow", "400");
    await user.click(screen.getByRole("button", { name: "Save as default" }));
    await user.click(screen.getByRole("button", { name: "Restore defaults" }));
    expect(distance).toHaveAttribute("aria-valuenow", "40");
  } finally {
    get.mockRestore();
    set.mockRestore();
  }
});

it("applies the Research factory forces to the first layout without writing a preference", () => {
  const key = "multica.researchGraph.settings.v1.initial-geometry";
  const base = { workspace_id: "ws", project_id: "initial-geometry", created_at: "2026-01-01", updated_at: "2026-01-01", status: "pending" };
  const tree = PropositionTreeSchema.parse({ nodes: [
    { ...base, id: "root", title: "Root", relation_type: "ROOT" },
    { ...base, id: "child", title: "Child", parent_node_id: "root", relation_type: "AND" },
  ] });
  const matchMedia = window.matchMedia;
  const reduce = vi.spyOn(window, "matchMedia").mockImplementation(query => ({
    ...matchMedia(query), matches: query === "(prefers-reduced-motion: reduce)",
  }));
  try {
    const { container } = renderWithI18n(<PropositionGraphView tree={tree} projectId="initial-geometry"
      selectedId={null} onSelectNode={vi.fn()} onBranch={vi.fn()} />);
    const initial = buildPropositionGraphModel(tree, false).nodes.find(node => node.item.id === "child")!;
    const child = container.querySelector<HTMLElement>('[data-proposition-container="child"]')!;
    expect([parseFloat(child.style.left), parseFloat(child.style.top)]).not.toEqual([initial.x, initial.y]);
    expect(localStorage.getItem(key)).toBeNull();
  } finally {
    reduce.mockRestore();
    localStorage.removeItem(key);
  }
});

it("keeps dependency arrows visible while focusing nodes and repositions a linked neighbour during a drag", () => {
  const frames = new Map<number, FrameRequestCallback>();
  let frame = 0;
  vi.spyOn(window, "requestAnimationFrame").mockImplementation(callback => {
    frames.set(++frame, callback);
    return frame;
  });
  vi.spyOn(window, "cancelAnimationFrame").mockImplementation(id => { frames.delete(id); });
  const advance = (count: number) => {
    act(() => {
      for (let i = 0; i < count && frames.size; i++) {
        const callbacks = [...frames.values()];
        frames.clear();
        callbacks.forEach(callback => callback(performance.now()));
      }
    });
  };
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "pending", relation_type: "ROOT" };
  const inputId = "00000000-0000-4000-8000-000000000003";
  const tree = PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", title: "Root" },
      { ...base, id: "consumer", title: "Consumer" },
      { ...base, id: inputId, title: "Input" },
      { ...base, id: "other", title: "Other", parent_node_id: "root", relation_type: "AND" },
    ],
    proofs: { consumer: { input: { kind: "claim", arguments: [{ title: "", review: "checked", premise_ids: [inputId] }], is_assumed: false, refutation: "", delivery: "" },
      status: "checked", arguments: [{ is_valid: true, missing: [], conditions: [] }], revision: 1 } },
    references: [
      { source_node_id: "consumer", target_node_id: inputId },
      { source_node_id: "other", target_node_id: "root" },
    ],
  });
  const view = (next: PropositionTree) => <PropositionGraphView tree={next} selectedId="consumer" onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const { container, rerender } = renderWithI18n(view(tree));
  const viewport = screen.getByRole("region", { name: "Proposition tree" });
  viewport.setPointerCapture = vi.fn();
  const layer = container.querySelector("[data-graph-layer]")!;
  const card = (id: string) => container.querySelector<HTMLElement>(`[data-proposition-container="${id}"]`)!;
  const edge = (source: string, target: string) => container.querySelector(`[data-edge-kind=reference][data-edge-source="${source}"][data-edge-target="${target}"]`)!;
  advance(120);
  expect(layer).not.toHaveAttribute("data-simulating");
  expect(edge(inputId, "consumer")).toHaveAttribute("opacity", "1");
  expect(edge("root", "other")).toHaveAttribute("opacity", "0.22");
  const proof = container.querySelector(`[data-edge-kind=proof][data-edge-source="${inputId}"][data-edge-target="consumer"]`)!;
  expect(proof).toHaveAttribute("marker-end", expect.stringContaining("url"));
  expect(proof.getAttribute("d")).not.toBe(edge(inputId, "consumer").getAttribute("d"));
  const coordinates = () => Array.from(container.querySelectorAll<HTMLElement>("[data-proposition-container]"),
    element => [element.dataset.propositionContainer, element.style.left, element.style.top]);
  const linked = coordinates();
  rerender(view({ ...tree, proofs: {}, references: [] }));
  advance(120);
  expect(coordinates()).not.toEqual(linked);
  rerender(view(tree));
  advance(120);
  expect(coordinates()).toEqual(linked);
  const before = edge(inputId, "consumer").getAttribute("d");
  const pointer = (target: Element, type: string, x: number) => {
    const event = new MouseEvent(type, { bubbles: true, button: 0, clientX: x, clientY: 20 });
    Object.defineProperties(event, { pointerId: { value: 1 }, isPrimary: { value: true }, pointerType: { value: "mouse" } });
    fireEvent(target, event);
  };
  pointer(card("consumer").querySelector("button")!, "pointerdown", 20);
  pointer(viewport, "pointermove", 120);
  advance(10);
  expect(layer).toHaveAttribute("data-simulating");
  expect(card("consumer").style.transform).not.toBe("");
  expect(card(inputId).style.transform).not.toBe("translate(0px, 0px)");
  expect(edge(inputId, "consumer").getAttribute("d")).not.toBe(before);
  pointer(viewport, "pointerup", 120);
  advance(120);
  expect(layer).not.toHaveAttribute("data-simulating");
  expect(card(inputId).style.transform).toBe("");
});

it("separates waiting nodes from running ones and lets a new run show at once", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "running" };
  const nodes = [
    { ...base, id: "root", relation_type: "ROOT", title: "Root" },
    { ...base, id: "stuck", parent_node_id: "root", relation_type: "AND", title: "Stuck" },
    { ...base, id: "quiet", parent_node_id: "root", relation_type: "AND", title: "Quiet" },
    { ...base, id: "done", parent_node_id: "root", relation_type: "AND", title: "Done", status: "proved" },
  ];
  const stats = { total: 4, live: 0, proved: 1, total_done: 1, total_steps: 4 };
  const node_states = { root: "blocked", stuck: "blocked", quiet: "idle" };
  const idle = PropositionTreeSchema.parse({ nodes, stats, node_states });
  const view = (tree: PropositionTree) =>
    <PropositionGraphView tree={tree} selectedId={null} onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const { container, rerender } = renderWithI18n(view(idle));
  const card = (id: string) => container.querySelector(`[data-proposition-id="${id}"]`)!;
  expect(card("stuck")).toHaveAttribute("data-work-state", "blocked");
  expect(card("stuck")).toHaveAttribute("data-status", "running");
  expect(card("stuck")).toHaveAccessibleName("Stuck · Blocked · AND");
  expect(card("quiet")).toHaveAccessibleName("Quiet · Idle · AND");
  expect(card("quiet")).toHaveClass("bg-state-idle");
  expect(card("stuck")).toHaveClass("bg-state-blocked");
  expect(card("quiet").querySelector('[data-waiting-glyph="idle"]')).not.toBeNull();
  expect(card("done").querySelector("[data-waiting-glyph]")).toBeNull();
  expect(card("done")).toHaveAccessibleName("Done · Proved · AND");

  // A Front update precedes the next snapshot and reaches the ancestors.
  rerender(view({ ...idle, live_runs: [{ node_id: "quiet", task_id: "t", agent_id: "a", run_status: "running" }] as PropositionTree["live_runs"] }));
  expect(card("quiet")).toHaveAttribute("data-work-state", "running");
  expect(card("root")).toHaveAttribute("data-work-state", "running");
  expect(card("stuck")).toHaveAttribute("data-work-state", "blocked");

  // An older server sends no work states.
  rerender(view(PropositionTreeSchema.parse({ nodes, stats })));
  expect(card("stuck")).toHaveAccessibleName("Stuck · Running · AND");
});

it.each([true, false])("focuses a routed node unless the reader is typing (typing: %s)", (typing) => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01" };
  const tree = PropositionTreeSchema.parse({ nodes: [{ ...base, id: "root", relation_type: "ROOT", title: "Root", status: "pending" }] });
  const view = (focusId: string | null) => (
    <>
      <textarea aria-label="Message" />
      <PropositionGraphView tree={tree} selectedId="root" focusId={focusId} onSelectNode={vi.fn()} onBranch={vi.fn()} />
    </>
  );
  const { container, rerender } = renderWithI18n(view(null));
  const message = screen.getByRole("textbox", { name: "Message" });
  if (typing) message.focus();
  rerender(view("root"));
  expect(typing ? message : container.querySelector('[data-proposition-id="root"]')).toHaveFocus();
});

it("keeps the Legend control accessible on a narrow tree and remembers the choice per project", async ({ onTestFinished }) => {
  const width = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientWidth");
  let canvasWidth = 330;
  const observers = new Map<ResizeObserver, ResizeObserverCallback>();
  const OriginalResizeObserver = globalThis.ResizeObserver;
  globalThis.ResizeObserver = class implements ResizeObserver {
    constructor(callback: ResizeObserverCallback) { observers.set(this, callback); }
    observe() {}
    unobserve() {}
    disconnect() { observers.delete(this); }
  };
  Object.defineProperty(HTMLElement.prototype, "clientWidth", { configurable: true, get: () => canvasWidth });
  const resize = (next: number) => act(() => {
    canvasWidth = next;
    for (const [observer, callback] of [...observers]) callback([], observer);
  });
  onTestFinished(() => {
    globalThis.ResizeObserver = OriginalResizeObserver;
    if (width) Object.defineProperty(HTMLElement.prototype, "clientWidth", width);
    else Reflect.deleteProperty(HTMLElement.prototype, "clientWidth");
    window.localStorage.removeItem("multica.researchGraph.legend.v2.legend-a");
    window.localStorage.removeItem("multica.researchGraph.legend.v1.legend-a");
  });
  // A formerly saved open choice has no information about the canvas size.
  window.localStorage.setItem("multica.researchGraph.legend.v1.legend-a", "open");
  const user = userEvent.setup();
  const tree = PropositionTreeSchema.parse({ nodes: [{
    id: "goal", workspace_id: "ws", project_id: "legend-a", title: "Goal",
    relation_type: "ROOT", status: "pending", created_at: "2026-01-01", updated_at: "2026-01-01",
  }] });
  const view = (id: string) => <PropositionGraphView tree={tree} projectId={id} selectedId={null}
    onSelectNode={vi.fn()} onBranch={vi.fn()} />;
  const button = () => screen.getByRole("button", { name: "Legend" });
  const { rerender, container } = renderWithI18n(view("legend-a"));
  const legend = document.getElementById(button().getAttribute("aria-controls")!)!;
  expect(button()).toHaveAttribute("aria-expanded", "false");
  expect(legend).not.toBeVisible();
  await user.click(screen.getByRole("button", { name: "Zoom out" }));
  const layer = container.querySelector<HTMLElement>("[data-graph-layer]")!;
  const manual = layer.style.transform;
  await user.click(button());
  expect(legend).toBeVisible();
  expect(button()).toHaveAttribute("aria-expanded", "true");
  await user.keyboard("{Enter}");
  expect(legend).not.toBeVisible();
  expect(layer.style.transform).toBe(manual);
  resize(800);
  expect(button()).toHaveAttribute("aria-expanded", "true");
  await user.click(button());
  await user.click(button()); // Explicitly open on the wide canvas.
  resize(330);
  expect(button()).toHaveAttribute("aria-expanded", "false");
  expect(legend).not.toBeVisible();
  resize(800);
  expect(button()).toHaveAttribute("aria-expanded", "true");
  resize(330);
  await user.click(button()); // Narrow mode still supports manual expansion.
  rerender(view("legend-b"));
  expect(button()).toHaveAttribute("aria-expanded", "false");
  rerender(view("legend-a"));
  expect(button()).toHaveAttribute("aria-expanded", "true");
});

it("shows resource reasons and an accessible distinct glyph without replacing scientific status", () => {
  const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", status: "running" };
  const tree = PropositionTreeSchema.parse({
    nodes: [
      { ...base, id: "root", relation_type: "ROOT", title: "Root" },
      { ...base, id: "leaf", parent_node_id: "root", relation_type: "AND", title: "Leaf" },
    ],
    node_states: { root: "resource_waiting", leaf: "resource_waiting" },
    issue_activity: [{ node_id: "leaf", issue_id: "i", binding: "direct", identifier: "R-1", title: "Estimate",
      status: "in_progress", last_activity_at: base.created_at, comment_count: 0, run_count: 1,
      resource_waits: [{ id: "wait", agent_id: "a", issue_id: "i", title: "Estimate", condition: { kind: "quota.available", provider: "codex", min_remaining: 20 } }],
    }],
  });
  const view = (data: PropositionTree, unavailable = false) =>
    <PropositionGraphView tree={data} stateUnavailable={unavailable} selectedId={null} onSelectNode={vi.fn()} />;
  const { container, rerender } = renderWithI18n(view(tree));
  const leaf = container.querySelector('[data-proposition-id="leaf"]')!;
  expect(leaf).toHaveAttribute("data-status", "running");
  expect(leaf).toHaveAttribute("data-work-state", "resource_waiting");
  expect(leaf).toHaveAccessibleName(/Leaf · Resource waits.*quota.*20%/i);
  expect(leaf.querySelector('[data-waiting-glyph="resource_waiting"]')).not.toBeNull();
  rerender(view(tree, true));
  expect(leaf).toHaveAttribute("data-work-state", "unknown");
  rerender(view({ ...tree, live_runs: [{ node_id: "leaf", task_id: "t", agent_id: "a", run_status: "running" }] as PropositionTree["live_runs"] }));
  expect(leaf).toHaveAttribute("data-work-state", "running");
  expect(leaf).toHaveAccessibleName(/quota.*20%/i);
});
