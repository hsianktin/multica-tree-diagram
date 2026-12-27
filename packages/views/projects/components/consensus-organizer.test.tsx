import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import { useConsensusViewStore } from "@multica/core/projects";
import { renderWithI18n } from "../../test/i18n";
import { ProjectConsensusGraph } from "./project-consensus-graph";

// Filter semantics are covered in consensus-organization.test.ts and
// persistence in core's consensus-view-store.test.ts. This suite covers the
// sidebar wiring: list + topology follow the controls, saved views survive a
// remount, projects stay separate and filtering never calls the API.

const mocks = vi.hoisted(() => ({
  graph: { current: null as unknown },
  user: { current: { id: "user-1" } as { id: string } | null },
  create: vi.fn(),
  refute: vi.fn(),
}));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: {
    getProjectConsensus: vi.fn(async () => mocks.graph.current),
    getProjectTree: vi.fn(async () => ({ nodes: [
      { id: "root", parent_node_id: null, title: "Root" },
      { id: "a", parent_node_id: "root", title: "Branch A" },
      { id: "b", parent_node_id: "root", title: "Branch B" },
    ] })),
    createProjectConsensus: mocks.create,
    refuteProjectConsensus: mocks.refute,
  },
}));
vi.mock("@multica/core/auth", () => {
  const useAuthStore = (selector: (state: { user: { id: string } | null }) => unknown) => selector({ user: mocks.user.current });
  useAuthStore.getState = () => ({ user: mocks.user.current });
  return { useAuthStore };
});
vi.mock("../../navigation", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../navigation")>(),
  AppLink: ({ href, children, ...props }: React.ComponentProps<"a">) => <a href={href} {...props}>{children}</a> }));

const base = { workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", summary: "", cited_node_ids: [] as string[] };
const graph: ProjectConsensus = {
  entities: [
    { ...base, id: "e1", summary: "#proof", entity_type: "LEMMA", title: "Compactness lemma", status: "valid", source_node_id: "a" },
    { ...base, id: "e2", summary: "#model", entity_type: "ASSUMPTION", title: "Bounded drift", status: "valid", source_node_id: null, cited_node_ids: ["b"] },
    { ...base, id: "e3", summary: "#proof #model", entity_type: "LEMMA", title: "Shared estimate", status: "refuted", source_node_id: "b", cited_node_ids: ["a"] },
  ],
  edges: [{ id: "edge", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", from_entity_id: "e1", to_entity_id: "e2", edge_type: "DEPENDS_ON" }],
};

function renderGraph(projectId = "p", selectedId: string | null = null) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const fetchSpy = vi.spyOn(globalThis, "fetch");
  const view = renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="acme">
        <ProjectConsensusGraph wsId="ws" projectId={projectId} treeNodeHref={(id) => `/tree/${id}`} selectedId={selectedId} onSelect={vi.fn()} />
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { ...view, fetchSpy };
}
const listed = () => [...document.querySelectorAll("[data-consensus-id]")].map((node) => node.getAttribute("data-consensus-id")).sort();
const drawn = () => [...document.querySelectorAll("[data-graph-consensus-id]")].map((node) => node.getAttribute("data-graph-consensus-id")).sort();

beforeEach(() => {
  mocks.graph.current = graph;
  mocks.user.current = { id: "user-1" };
  mocks.create.mockReset();
  mocks.refute.mockReset();
  useConsensusViewStore.setState({ scopes: {} });
});

describe("Consensus organizer", () => {
  it("intersects topic, branch and status filters in both the list and the topology without writing the graph", async () => {
    const user = userEvent.setup();
    const { fetchSpy } = renderGraph();
    await screen.findAllByText("Bounded drift");
    const before = JSON.stringify(graph);

    await user.click(screen.getByRole("button", { name: "#model" }));
    expect(listed()).toEqual(["e2", "e3"]);
    await user.selectOptions(screen.getByLabelText("Add a branch…"), "a");
    expect(listed()).toEqual(["e3"]);
    expect(drawn()).toEqual(["e3"]);
    await user.click(within(screen.getByRole("region", { name: "Status" })).getByRole("button", { name: "valid" }));
    expect(listed()).toEqual([]);
    expect(screen.getByText("No consensus matches this filter.")).toBeInTheDocument();
    expect(screen.getByText("0 of 3")).toBeInTheDocument();

    await user.click(screen.getAllByRole("button", { name: "Reset filters" }).at(-1)!);
    expect(listed()).toEqual(["e1", "e2", "e3"]);
    expect(mocks.create).not.toHaveBeenCalled();
    expect(mocks.refute).not.toHaveBeenCalled();
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(JSON.stringify(graph)).toBe(before);
    fetchSpy.mockRestore();
  });

  it("only shows topics, counts and graph nodes from this project and workspace", async () => {
    mocks.graph.current = {
      ...graph,
      entities: [
        ...graph.entities,
        { ...graph.entities[0]!, id: "x", project_id: "q", summary: "#otherproject" },
        { ...graph.entities[1]!, id: "y", workspace_id: "ws2", summary: "#otherworkspace" },
      ],
      edges: [
        ...graph.edges,
        { ...graph.edges[0]!, id: "foreign-project", project_id: "q", edge_type: "DERIVES" },
        { ...graph.edges[0]!, id: "foreign-workspace", workspace_id: "ws2", edge_type: "CONTRADICTS" },
      ],
    };
    const view = renderGraph();
    await screen.findByText("3 of 3");
    expect(listed()).toEqual(["e1", "e2", "e3"]);
    expect(drawn()).toEqual(listed());
    expect(document.querySelectorAll("[data-edge-kind]")).toHaveLength(1);
    expect(document.querySelector("[data-edge-kind]")).toHaveAttribute("data-edge-kind", "DEPENDS_ON");
    expect(screen.queryByRole("button", { name: "#otherproject" })).toBeNull();
    expect(screen.queryByRole("button", { name: "#otherworkspace" })).toBeNull();
    view.fetchSpy.mockRestore();
  });

  it("saves a named view, restores it after navigating away, and keeps projects separate", async () => {
    const user = userEvent.setup();
    const first = renderGraph("p");
    await screen.findAllByText("Bounded drift");
    await user.type(screen.getByLabelText("Search consensus"), "#proof");
    expect(listed()).toEqual(["e1", "e3"]);
    await user.click(screen.getByRole("button", { name: "Save view" }));
    await user.type(screen.getByLabelText("View name"), "Proofs{Enter}");
    first.unmount();
    first.fetchSpy.mockRestore();

    // Another project in the same workspace starts unfiltered with no views.
    mocks.graph.current = { ...graph, entities: graph.entities.map((entity) => ({ ...entity, project_id: "q" })) };
    const other = renderGraph("q");
    await screen.findAllByText("Bounded drift");
    expect(listed()).toEqual(["e1", "e2", "e3"]);
    expect(screen.getByText("No saved views yet")).toBeInTheDocument();
    other.unmount();
    other.fetchSpy.mockRestore();

    // Coming back restores both the active filter and the saved view.
    mocks.graph.current = graph;
    const back = renderGraph("p");
    await screen.findAllByText("Shared estimate");
    expect(listed()).toEqual(["e1", "e3"]);
    expect(screen.getByLabelText("Search consensus")).toHaveValue("#proof");
    expect(screen.getByRole("button", { name: "Proofs" })).toHaveAttribute("aria-pressed", "true");
    back.fetchSpy.mockRestore();
  });

  it("keeps another user's views out of this reader's sidebar", async () => {
    const user = userEvent.setup();
    const mine = renderGraph();
    await screen.findAllByText("Bounded drift");
    await user.click(screen.getByRole("button", { name: "#model" }));
    await user.click(screen.getByRole("button", { name: "Save view" }));
    await user.type(screen.getByLabelText("View name"), "Models{Enter}");
    mine.unmount();
    mine.fetchSpy.mockRestore();

    mocks.user.current = { id: "user-2" };
    const theirs = renderGraph();
    await screen.findAllByText("Bounded drift");
    expect(screen.queryByRole("button", { name: "Models" })).toBeNull();
    expect(listed()).toEqual(["e1", "e2", "e3"]);
    theirs.fetchSpy.mockRestore();
  });

  it("updates, renames and removes a saved view", async () => {
    const user = userEvent.setup();
    const view = renderGraph();
    await screen.findAllByText("Bounded drift");
    await user.click(screen.getByRole("button", { name: "#proof" }));
    await user.click(screen.getByRole("button", { name: "Save view" }));
    await user.type(screen.getByLabelText("View name"), "Proofs{Enter}");

    await user.click(within(screen.getByRole("region", { name: "Type" })).getByRole("button", { name: "ASSUMPTION" }));
    expect(listed()).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Update view" }));
    expect(useConsensusViewStore.getState().scopes["ws:user-1:p"]?.views[0]?.filter.types).toEqual(["ASSUMPTION"]);

    await user.click(screen.getByRole("button", { name: "Rename Proofs" }));
    const name = screen.getByLabelText("View name");
    await user.clear(name);
    await user.type(name, "Assumed proofs{Enter}");
    expect(screen.getByRole("button", { name: "Assumed proofs" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Remove Assumed proofs" }));
    expect(screen.queryByRole("button", { name: "Assumed proofs" })).toBeNull();
    expect(screen.getByText("No saved views yet")).toBeInTheDocument();
    view.fetchSpy.mockRestore();
  });

  it("flags references to topics and branches that no longer exist and lets the reader remove them", async () => {
    const user = userEvent.setup();
    act(() => {
      useConsensusViewStore.getState().setFilter("ws:user-1:p", { text: "", topics: ["deleted-topic"], statuses: [], types: [], branches: ["gone-node"] });
    });
    const view = renderGraph();
    await screen.findByText("No consensus matches this filter.");
    expect(screen.getByRole("button", { name: "#deleted-topic (missing)" })).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByRole("button", { name: "Remove filter gone-node (missing)" }));
    await user.click(screen.getByRole("button", { name: "#deleted-topic (missing)" }));
    await waitFor(() => expect(listed()).toEqual(["e1", "e2", "e3"]));
    view.fetchSpy.mockRestore();
  });

  it("keeps a deep-linked finding inspectable when the filter hides it", async () => {
    act(() => {
      useConsensusViewStore.getState().setFilter("ws:user-1:p", { text: "", topics: ["model"], statuses: [], types: [], branches: [] });
    });
    const view = renderGraph("p", "e1");
    expect(await screen.findByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", "e1");
    expect(screen.getByRole("status")).toHaveTextContent("hidden by the current filters");
    fireEvent.click(within(screen.getByRole("status")).getByRole("button", { name: "Reset filters" }));
    expect(screen.queryByRole("status")).toBeNull();
    expect(listed()).toEqual(["e1", "e2", "e3"]);
    view.fetchSpy.mockRestore();
  });

  it("keeps an active parent topic removable when only nested tags remain", async () => {
    // Regression (DEMO1-2875 review): `#proof` still resolves through `#proof/bycases`,
    // so it is neither listed nor missing; it must still show as an active chip.
    const user = userEvent.setup();
    mocks.graph.current = {
      ...graph,
      entities: graph.entities.map((entity) => ({ ...entity, summary: entity.id === "e1" ? "#proof/bycases" : "#model" })),
    };
    act(() => {
      useConsensusViewStore.getState().setFilter("ws:user-1:p", { text: "", topics: ["proof"], statuses: ["valid"], types: [], branches: [] });
    });
    const view = renderGraph();
    await waitFor(() => expect(listed()).toEqual(["e1"]));
    const parent = screen.getByRole("button", { name: "#proof", pressed: true });
    expect(screen.getByRole("button", { name: "#proof/bycases", pressed: false })).toBeInTheDocument();
    await user.click(parent);
    // Only the topic is cleared; the status filter stays.
    await waitFor(() => expect(listed()).toEqual(["e1", "e2"]));
    expect(screen.queryByRole("button", { name: "#proof" })).toBeNull();
    expect(screen.getByRole("button", { name: "valid", pressed: true })).toBeInTheDocument();
    view.fetchSpy.mockRestore();
  });

  it.each(["user", "project", "workspace"] as const)("drops unfinished save and rename drafts when the %s changes", async (change) => {
    // Regression (DEMO1-2875 review): a draft name must never be submittable in another scope.
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    act(() => {
      useConsensusViewStore.getState().setFilter("ws:user-1:p", { text: "", topics: ["proof"], statuses: [], types: [], branches: [] });
      useConsensusViewStore.getState().saveView("ws:user-1:p", "Existing");
    });
    let ws = "ws";
    let project = "p";
    const ui = () => (
      <QueryClientProvider client={client}>
        <ProjectConsensusGraph wsId={ws} projectId={project} treeNodeHref={(id) => id} selectedId={null} onSelect={vi.fn()} />
      </QueryClientProvider>
    );
    const view = renderWithI18n(ui());
    await screen.findAllByText("Compactness lemma");
    for (const start of [() => fireEvent.click(screen.getByRole("button", { name: "Save view" })),
      () => fireEvent.click(screen.getByRole("button", { name: "Rename Existing" }))]) {
      if (change === "user") mocks.user.current = { id: "user-1" };
      if (change === "project") project = "p";
      if (change === "workspace") ws = "ws";
      view.rerender(ui());
      await screen.findAllByText("Compactness lemma");
      start();
      fireEvent.change(screen.getByLabelText("View name"), { target: { value: "Private draft" } });
      if (change === "user") mocks.user.current = { id: "user-2" };
      if (change === "project") project = "q";
      if (change === "workspace") ws = "ws2";
      view.rerender(ui());
      expect(screen.queryByDisplayValue("Private draft")).toBeNull();
      expect(screen.queryByLabelText("View name")).toBeNull();
    }
    const scopes = useConsensusViewStore.getState().scopes;
    const names = Object.values(scopes).flatMap((scope) => scope.views.map((saved) => saved.name));
    expect(names).toEqual(["Existing"]);
  });
});
