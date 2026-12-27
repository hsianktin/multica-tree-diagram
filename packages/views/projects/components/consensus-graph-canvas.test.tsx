import { act, fireEvent, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { ProjectConsensus } from "@multica/core/api/schemas";
import { renderWithI18n } from "../../test/i18n";
import { ConsensusGraphCanvas, type ConsensusGraphCanvasProps } from "./consensus-graph-canvas";

// Edge semantics, neighbourhoods and search ranking are covered canonically in
// consensus-canvas-model.test.ts. This suite checks the wiring and interaction.

type Entity = ProjectConsensus["entities"][number];
type Edge = ProjectConsensus["edges"][number];

function entity(id: string, title: string, overrides: Partial<Entity> = {}): Entity {
  return { id, title, workspace_id: "ws", project_id: "p", entity_type: "LEMMA", summary: "", status: "valid", source_node_id: null, cited_node_ids: [], created_at: "", updated_at: "", ...overrides };
}
function edge(id: string, from: string, to: string, edgeType: string): Edge {
  return { id, workspace_id: "ws", project_id: "p", created_at: "", from_entity_id: from, to_entity_id: to, edge_type: edgeType };
}

// a ⇄ b ⇄ c forms a cycle through typed edges and a wikilink; d hangs off c;
// "island" is disconnected.
const cycle = {
  entities: [
    entity("a", "Alpha", { entity_type: "ASSUMPTION" }),
    entity("b", "Beta"),
    entity("c", "Gamma", { entity_type: "ARTIFACT", status: "refuted" }),
    entity("d", "Delta"),
    entity("island", "Island", { entity_type: "DEAD_END" }),
  ],
  edges: [edge("ab", "b", "a", "DEPENDS_ON"), edge("bc", "b", "c", "DERIVES"), edge("cd", "c", "d", "CONTRADICTS")],
  links: [{ from: "c", to: "a" }, { from: "a", to: "b" }],
};

function renderCanvas(props: Partial<ConsensusGraphCanvasProps> = {}) {
  const onSelect = vi.fn();
  const all: ConsensusGraphCanvasProps = { entities: cycle.entities, edges: cycle.edges, links: cycle.links, selectedId: null, onSelect, ...props };
  const view = renderWithI18n(<ConsensusGraphCanvas {...all} />);
  return { ...view, onSelect, rerenderWith: (next: Partial<ConsensusGraphCanvasProps>) => view.rerender(<ConsensusGraphCanvas {...all} {...next} />) };
}

const node = (id: string) => document.querySelector(`[data-graph-consensus-id="${id}"]`) as SVGGElement | null;
const position = (id: string) => node(id)!.getAttribute("transform");
const drawnIds = () => [...document.querySelectorAll("[data-graph-consensus-id]")].map((item) => item.getAttribute("data-graph-consensus-id")).sort();

describe("ConsensusGraphCanvas", () => {
  it("draws cycles and disconnected entries, distinguishing wikilinks from typed edges", () => {
    renderCanvas();
    expect(drawnIds()).toEqual(["a", "b", "c", "d", "island"]);
    const kinds = [...document.querySelectorAll("[data-edge-kind]")].map((item) => `${item.getAttribute("data-edge-kind")}:${item.getAttribute("data-display-from")}>${item.getAttribute("data-display-to")}`);
    expect(kinds).toEqual(["DEPENDS_ON:a>b", "DERIVES:b>c", "CONTRADICTS:c>d", "WIKILINK:c>a", "WIKILINK:a>b"]);
    const wikilink = document.querySelector('[data-edge-kind="WIKILINK"] path')!;
    const typed = document.querySelector('[data-edge-kind="DERIVES"] path')!;
    expect(wikilink.getAttribute("d")).toContain("Q");
    expect(wikilink.getAttribute("stroke-dasharray")).toBeTruthy();
    expect(typed.getAttribute("d")).not.toContain("Q");
    // Every entity has a finite position, including the isolated one.
    for (const id of drawnIds()) expect(position(id!)).toMatch(/^translate\(-?[\d.]+,-?[\d.]+\)$/);
    const legend = screen.getByTestId("consensus-graph-legend");
    for (const label of ["Depends on", "Derives", "Contradicts", "Wikilink"]) expect(within(legend).getByText(label)).toBeInTheDocument();
    expect(within(legend).queryByText("Other relation")).toBeNull();
  });

  it("offers the relations as text with stored direction and selection", async () => {
    const user = userEvent.setup();
    const { onSelect } = renderCanvas();
    const text = screen.getByTestId("consensus-graph-text-view");
    expect(text).toHaveTextContent("Relations as text (5)");
    const dependsOn = text.querySelector('[data-relation-kind="DEPENDS_ON"]')!;
    expect(dependsOn).toHaveTextContent("Beta— depends on →Alpha");
    await user.click(within(dependsOn as HTMLElement).getByRole("button", { name: "Alpha" }));
    expect(onSelect).toHaveBeenCalledWith("a");
  });

  it("highlights the selection and its immediate neighbours", () => {
    renderCanvas({ selectedId: "b" });
    expect(node("b")).toHaveAttribute("aria-pressed", "true");
    expect(node("a")).toHaveAttribute("data-neighbor", "true");
    expect(node("c")).toHaveAttribute("data-neighbor", "true");
    expect(node("d")).toHaveAttribute("data-dimmed", "true");
    expect(node("island")).toHaveAttribute("data-dimmed", "true");
    expect(document.querySelector('[data-edge-kind="CONTRADICTS"]')).toHaveAttribute("opacity", "0.15");
  });

  it("shows an adjustable local neighbourhood around the selection", async () => {
    const user = userEvent.setup();
    renderCanvas({ selectedId: "a" });
    await user.click(screen.getByRole("button", { name: "Local graph" }));
    expect(screen.getByTestId("consensus-canvas")).toHaveAttribute("data-mode", "local");
    expect(drawnIds()).toEqual(["a", "b", "c"]);
    expect(node("b")).toHaveAttribute("data-distance", "1");
    fireEvent.change(screen.getByRole("slider"), { target: { value: "2" } });
    expect(drawnIds()).toEqual(["a", "b", "c", "d"]);
    expect(node("d")).toHaveAttribute("data-distance", "2");
    await user.click(screen.getByRole("button", { name: "Overview" }));
    expect(drawnIds()).toHaveLength(5);
  });

  it("asks for a selection before showing a local graph", async () => {
    const user = userEvent.setup();
    renderCanvas();
    await user.click(screen.getByRole("button", { name: "Local graph" }));
    expect(screen.getByRole("status")).toHaveTextContent("Select an entity");
    expect(drawnIds()).toHaveLength(5);
  });

  it("focuses search matches, including #topics, and opens the best one", async () => {
    const user = userEvent.setup();
    const { onSelect } = renderCanvas({ tagsById: new Map([["d", ["spectral"]]]) });
    await user.type(screen.getByRole("textbox", { name: "Find in graph" }), "#spectral{Enter}");
    expect(screen.getByTestId("consensus-graph-matches")).toHaveTextContent("1 match");
    expect(node("d")).toHaveAttribute("data-match", "true");
    expect(node("a")).toHaveAttribute("data-dimmed", "true");
    expect(onSelect).toHaveBeenCalledWith("d");
    await user.clear(screen.getByRole("textbox", { name: "Find in graph" }));
    await user.type(screen.getByRole("textbox", { name: "Find in graph" }), "zzz");
    expect(screen.getByTestId("consensus-graph-matches")).toHaveTextContent("No match in this view");
  });

  it("moves through entities with the keyboard using one tab stop", async () => {
    const user = userEvent.setup();
    const { onSelect } = renderCanvas({ selectedId: "b" });
    expect(document.querySelectorAll('[data-graph-consensus-id][tabindex="0"]')).toHaveLength(1);
    expect(node("b")).toHaveAttribute("tabindex", "0");
    node("b")!.focus();
    // Alphabetical order: Alpha, Beta, Delta, Gamma, Island.
    await user.keyboard("{ArrowRight}");
    expect(document.activeElement).toBe(node("d"));
    await user.keyboard("{End}");
    expect(document.activeElement).toBe(node("island"));
    await user.keyboard("{ArrowRight}");
    expect(document.activeElement).toBe(node("a"));
    await user.keyboard("{Enter}");
    expect(onSelect).toHaveBeenLastCalledWith("a");
    expect(node("a")).toHaveAccessibleName("Alpha, ASSUMPTION, valid, 2 connections");
  });

  it("zooms with buttons, keys and the wheel, pans by dragging and fits", async () => {
    const user = userEvent.setup();
    renderCanvas();
    const layer = () => screen.getByTestId("consensus-canvas").querySelector("g[transform]")!.getAttribute("transform")!;
    const zoom = () => Number(/scale\(([\d.]+)\)/.exec(layer())![1]);
    const fitted = zoom();
    await user.click(screen.getByRole("button", { name: "Zoom in" }));
    expect(zoom()).toBeCloseTo(fitted * 1.25);
    await user.click(screen.getByRole("button", { name: "Zoom out" }));
    expect(zoom()).toBeCloseTo(fitted);
    fireEvent.wheel(screen.getByTestId("consensus-canvas"), { deltaY: -200, clientX: 100, clientY: 100 });
    expect(zoom()).toBeGreaterThan(fitted);
    node("a")!.focus();
    await user.keyboard("0");
    expect(zoom()).toBeCloseTo(fitted);
    const before = layer();
    const svg = screen.getByTestId("consensus-canvas");
    fireEvent.pointerDown(svg, { button: 0, clientX: 10, clientY: 10, pointerId: 1 });
    fireEvent.pointerMove(svg, { clientX: 60, clientY: 40, pointerId: 1 });
    fireEvent.pointerUp(svg, { clientX: 60, clientY: 40, pointerId: 1 });
    expect(layer()).not.toBe(before);
  });

  it("drags an entity without selecting it, while a click selects", () => {
    const { onSelect } = renderCanvas();
    const before = position("d");
    fireEvent.pointerDown(node("d")!, { button: 0, clientX: 0, clientY: 0, pointerId: 2 });
    fireEvent.pointerMove(node("d")!, { clientX: 80, clientY: 50, pointerId: 2 });
    fireEvent.pointerUp(node("d")!, { clientX: 80, clientY: 50, pointerId: 2 });
    fireEvent.click(node("d")!);
    expect(position("d")).not.toBe(before);
    expect(onSelect).not.toHaveBeenCalled();
    fireEvent.click(node("d")!);
    expect(onSelect).toHaveBeenCalledWith("d");
  });

  it("keeps placed entities when the graph changes and places new ones", () => {
    const { rerenderWith } = renderCanvas({ selectedId: "a" });
    const alpha = position("a");
    const added = [...cycle.entities, entity("e", "Epsilon")];
    act(() => rerenderWith({ entities: added, edges: [...cycle.edges, edge("de", "e", "d", "DEPENDS_ON")] }));
    expect(drawnIds()).toContain("e");
    expect(document.querySelector('[data-stored-from="e"][data-stored-to="d"]')).toHaveAttribute("data-display-from", "d");
    // The settled field moves a little around the newcomer but is not re-seeded.
    const [x0, y0] = alpha!.match(/-?[\d.]+/g)!.map(Number);
    const [x1, y1] = position("a")!.match(/-?[\d.]+/g)!.map(Number);
    expect(Math.hypot(x1! - x0!, y1! - y0!)).toBeLessThan(120);
    act(() => rerenderWith({ entities: added.filter((item) => item.id !== "b") }));
    expect(drawnIds()).not.toContain("b");
    expect(document.querySelector('[data-stored-from="b"]')).toBeNull();
    expect(node("a")).toHaveAttribute("aria-pressed", "true");
  });

  it("lays out a dense representative graph with finite, distinct positions", () => {
    const entities = Array.from({ length: 120 }, (_, index) => entity(`n${index}`, `Result ${index}`, { entity_type: ["ASSUMPTION", "LEMMA", "DEAD_END", "ARTIFACT"][index % 4]! }));
    const edges = Array.from({ length: 240 }, (_, index) => edge(`x${index}`, `n${(index * 7) % 120}`, `n${(index * 13 + 5) % 120}`, ["DEPENDS_ON", "DERIVES", "CONTRADICTS"][index % 3]!));
    const links = Array.from({ length: 80 }, (_, index) => ({ from: `n${index}`, to: `n${(index * 31 + 3) % 120}` }));
    renderCanvas({ entities, edges, links, selectedId: "n0" });
    const positions = new Set(entities.map((item) => position(item.id)));
    expect(positions.size).toBe(120);
    for (const value of positions) expect(value).not.toMatch(/NaN|Infinity/);
    // Labels stay readable: a dense overview at fitted zoom labels the focus and neighbours, not everything.
    const labelled = [...document.querySelectorAll("[data-graph-consensus-id] text")].length;
    expect(labelled).toBeGreaterThan(0);
    expect(labelled).toBeLessThan(120);
  });
});
