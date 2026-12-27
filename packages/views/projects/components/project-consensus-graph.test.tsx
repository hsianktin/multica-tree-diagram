import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "@multica/core/api";
import { WorkspaceSlugProvider } from "@multica/core/paths";
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { useConsensusViewStore } from "@multica/core/projects";
import { renderWithI18n } from "../../test/i18n";
import { ProjectConsensusGraph } from "./project-consensus-graph";

const mocks = vi.hoisted(() => ({ graph: { current: null as unknown }, create: vi.fn(), save: vi.fn(), refute: vi.fn() }));
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/api")>(),
  api: {
    updateConsensusSummary: mocks.save,
    getProjectConsensus: vi.fn(async () => mocks.graph.current),
    getProjectTree: vi.fn(async () => ({ nodes: [{ id: "n1", title: "Source node" }] })),
    createProjectConsensus: mocks.create,
    refuteProjectConsensus: mocks.refute,
  },
}));
vi.mock("../../navigation", async (importOriginal) => ({
  ...await importOriginal<typeof import("../../navigation")>(),
  AppLink: ({ href, children, ...props }: React.ComponentProps<"a">) => <a href={href} {...props}>{children}</a> }));

vi.mock("@multica/core/auth", () => {
  const useAuthStore = (selector: (state: { user: { id: string } }) => unknown) => selector({ user: { id: "user-1" } });
  useAuthStore.getState = () => ({ user: { id: "user-1" } });
  return { useAuthStore };
});

const graph: ProjectConsensus = {
  entities: [
    { id: "e1", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", entity_type: "LEMMA", title: "Focused lemma", summary: "A useful result", status: "valid", source_node_id: "n1", cited_node_ids: ["n1"] },
    { id: "e2", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", updated_at: "2026-01-01", entity_type: "ASSUMPTION", title: "Working assumption", summary: "", status: "valid", source_node_id: null, cited_node_ids: [] },
  ],
  edges: [{ id: "edge", workspace_id: "ws", project_id: "p", created_at: "2026-01-01", from_entity_id: "e1", to_entity_id: "e2", edge_type: "DEPENDS_ON" }],
};
function setup(selectedId = "e1") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const onSelect = vi.fn();
  const treeNodeHref = (id: string) => `/ws/projects/p?view=tree&node=${encodeURIComponent(id)}`;
  renderWithI18n(
    <QueryClientProvider client={client}>
      <WorkspaceSlugProvider slug="acme">
        <ProjectConsensusGraph wsId="ws" projectId="p" treeNodeHref={treeNodeHref} selectedId={selectedId} onSelect={onSelect} />
      </WorkspaceSlugProvider>
    </QueryClientProvider>,
  );
  return { onSelect };
}
const originalScrollIntoView = Element.prototype.scrollIntoView;
beforeEach(() => { useConsensusViewStore.setState({ scopes: {} }); mocks.graph.current = graph; mocks.create.mockReset(); mocks.save.mockReset(); mocks.refute.mockReset(); });
afterEach(() => { Element.prototype.scrollIntoView = originalScrollIntoView; });

describe("ProjectConsensusGraph", () => {
  it("focuses an entity and links citations back to its exact tree node", async () => {
    setup();
    expect(await screen.findByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", "e1");
    expect(screen.getAllByRole("link", { name: "Source node" })[0]).toHaveAttribute("href", "/ws/projects/p?view=tree&node=n1");
    expect(screen.getAllByRole("link", { name: "Source node" })).toHaveLength(2);
  });

  it("reveals an initially offscreen selected entity in the topology", async () => {
    const scrollIntoView = vi.fn();
    Element.prototype.scrollIntoView = scrollIntoView;
    const entities = Array.from({ length: 15 }, (_, index) => ({
      ...graph.entities[0]!,
      id: `scroll-${index}`,
      title: `Entry ${index.toString().padStart(2, "0")}`,
    }));
    mocks.graph.current = { entities, edges: [] };
    setup("scroll-14");
    expect(await screen.findByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", "scroll-14");
    // The list scrolls to the entry; the canvas pans its own viewport.
    const selectedItem = document.querySelector('[data-consensus-id="scroll-14"]');
    expect(selectedItem).not.toBeNull();
    expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest", inline: "nearest" });
    expect(scrollIntoView.mock.contexts).toContain(selectedItem);
    expect(document.querySelector('[data-graph-consensus-id="scroll-14"]')).toHaveAttribute("aria-pressed", "true");
  });

  it("draws a dependency arrow from the upstream assumption to the lemma", async () => {
    setup();
    await screen.findAllByText("Working assumption");
    const displayedEdge = document.querySelector('[data-stored-from="e1"][data-stored-to="e2"]');
    expect(displayedEdge).toHaveAttribute("data-display-from", "e2");
    expect(displayedEdge).toHaveAttribute("data-display-to", "e1");
    expect(displayedEdge).toHaveAttribute("data-edge-kind", "DEPENDS_ON");
    expect(displayedEdge?.querySelector("path")?.getAttribute("marker-end")).toMatch(/^url\(#.+-arrow-DEPENDS_ON\)$/);
  });

  it("filters both the list and the topology by entity type", async () => {
    const user = userEvent.setup();
    setup();
    await screen.findAllByText("Working assumption");
    await user.click(screen.getByRole("button", { name: "ASSUMPTION" }));
    expect(document.querySelectorAll("[data-consensus-id]")).toHaveLength(1);
    expect(document.querySelector('[data-consensus-id="e1"]')).toBeNull();
    expect(document.querySelectorAll("[data-graph-consensus-id]")).toHaveLength(1);
  });

  it("publishes through the API and focuses the returned entity", async () => {
    const user = userEvent.setup();
    const { onSelect } = setup();
    mocks.create.mockResolvedValue({ ...graph.entities[0], id: "created" });
    await user.click(screen.getByRole("button", { name: "+ Publish" }));
    fireEvent.change(screen.getByLabelText("Title"), { target: { value: "New result" } });
    fireEvent.change(screen.getByLabelText("Summary"), { target: { value: "Evidence summary" } });
    fireEvent.change(screen.getByLabelText("Source node"), { target: { value: "n1" } });
    await user.click(screen.getByRole("button", { name: "Publish" }));
    await waitFor(() => expect(mocks.create).toHaveBeenCalledWith("ws", "p", expect.objectContaining({ title: "New result", entityType: "LEMMA", sourceNodeId: "n1", citedNodeIds: ["n1"] })));
    expect(onSelect).toHaveBeenCalledWith("created");
  });
});

// The parser matrix lives in consensus-wikilinks.test.ts.
describe("Consensus summary inspector", () => {
  const [lemma, assumption] = graph.entities;
  const target = "/acme/projects/p?view=consensus&entity=e2";

  it("renders Markdown links, labels, warnings and one backlink per incoming record", async () => {
    mocks.graph.current = {
      ...graph,
      entities: [
        { ...lemma, summary: "**[[id:e2|A & B]]** [[Missing]] [[Working assumption]] [Docs](/docs) `[[id:e2]]`" },
        { ...assumption, summary: "[[Focused lemma]] and [[id:e1]]" },
        { ...assumption, id: "e3" },
      ],
    };
    setup();
    const inspector = within(await screen.findByTestId("consensus-inspector"));
    const link = inspector.getByRole("link", { name: "A & B" });
    expect(link).toHaveAttribute("href", target);
    expect(link.closest("strong")).not.toBeNull();
    const navigate = vi.fn();
    window.addEventListener("multica:navigate", navigate, { once: true });
    fireEvent.click(link);
    expect(navigate).toHaveBeenCalledWith(expect.objectContaining({ detail: expect.objectContaining({ path: target }) }));
    expect(inspector.getByRole("link", { name: "Docs" })).toHaveAttribute("href", "/docs");
    expect(inspector.getByRole("link", { name: "Working assumption" })).toHaveAttribute("href", target);
    expect(inspector.getByText("[[id:e2]]").tagName).toBe("CODE");
    expect(inspector.getByText(/Target not found/)).toHaveTextContent("Multiple matches");
    expect(inspector.queryByRole("link", { name: "Missing" })).toBeNull();
  });

  it("inserts a stable link at the selection and saves only on request", async () => {
    const user = userEvent.setup();
    const saved = { ...lemma, summary: "A [[id:e2]] result", updated_at: "later" };
    mocks.save.mockImplementation(async () => {
      mocks.graph.current = { ...graph, entities: [saved, assumption] };
      return saved;
    });
    setup();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const input = screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Summary" });
    input.setSelectionRange(2, 8);
    await user.selectOptions(screen.getByLabelText("Insert link"), "e2");
    expect(input).toHaveValue(saved.summary);
    expect(mocks.save).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("link", { name: "Working assumption" })).toHaveAttribute("href", target);
    expect(mocks.save).toHaveBeenCalledWith("ws", "p", "e1", saved.summary, lemma!.updated_at);
    expect(mocks.create).not.toHaveBeenCalled();
    expect(mocks.refute).not.toHaveBeenCalled();
    expect(screen.getAllByRole("link", { name: "Source node" })).toHaveLength(2);
  });

  it("blocks a stale draft and leaves the text available to copy", async () => {
    const user = userEvent.setup();
    mocks.save.mockRejectedValue(new ApiError("changed", 409, "Conflict"));
    setup();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const input = screen.getByRole("textbox", { name: "Summary" });
    fireEvent.change(input, { target: { value: "unsaved" } });
    const save = screen.getByRole("button", { name: "Save" });
    await user.click(save);
    expect(await screen.findByRole("alert")).toHaveTextContent("Copy your draft");
    expect(input).toHaveValue("unsaved");
    expect(save).toBeDisabled();
  });

  it("keeps the draft visible when an invalid acknowledgement is followed by a newer record", async () => {
    const user = userEvent.setup();
    mocks.save.mockImplementation(async () => {
      mocks.graph.current = { ...graph, entities: [{ ...lemma, updated_at: "later" }, assumption] };
      throw new Error("Invalid consensus entity");
    });
    setup();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    fireEvent.change(screen.getByRole("textbox", { name: "Summary" }), { target: { value: "draft" } });
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByText(/Copy your draft/)).toBeVisible();
    const input = screen.getByRole("textbox", { name: "Summary" });
    expect(input).toBeVisible();
    expect(input).toBeEnabled();
    expect(input).toHaveValue("draft");
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
  });

  it("disables invalid saves, retains failed drafts and cancels without another write", async () => {
    const user = userEvent.setup();
    mocks.save.mockRejectedValue(new Error("offline"));
    setup();
    await user.click(await screen.findByRole("button", { name: "Edit" }));
    const input = screen.getByRole("textbox", { name: "Summary" });
    const save = screen.getByRole("button", { name: "Save" });
    expect(save).toBeDisabled();
    fireEvent.change(input, { target: { value: "中".repeat(11000) } });
    expect(save).toBeDisabled();
    fireEvent.change(input, { target: { value: "draft" } });
    await user.click(save);
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not save");
    expect(input).toHaveValue("draft");
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByText("A useful result")).toBeInTheDocument();
    expect(mocks.save).toHaveBeenCalledTimes(1);
  });
});
