import { expect, test, type Locator, type Page } from "@playwright/test";
import { TestApiClient } from "./fixtures";

// Browser acceptance for the Consensus knowledge graph (DEMO1-2874): overview,
// local neighbourhood, cycles, a disconnected entry, a dense cluster, wikilinks,
// pan/zoom/drag, search focus, keyboard, graph changes and a narrow screen.
// Set CONSENSUS_GRAPH_SHOTS=<dir> to save screenshots.

const SHOTS = process.env.CONSENSUS_GRAPH_SHOTS;

async function shot(page: Page, name: string) {
  if (SHOTS) await page.screenshot({ path: `${SHOTS}/${name}.png` });
}

/** The node disc's box, without its label. */
async function disc(node: Locator) {
  return (await node.locator("circle").first().boundingBox())!;
}

test("consensus knowledge graph: overview, local graph, interaction, keyboard and narrow screens", async ({ page }) => {
  test.setTimeout(240_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`consensus-canvas-${runId}@multica.ai`, "Consensus Canvas E2E");
  const workspace = await api.ensureWorkspace("Consensus Canvas E2E", `consensus-canvas-${runId}`);
  await api.markUserOnboarded();
  const json = async <T,>(response: Response, status = 201) => {
    expect(response.status).toBe(status);
    return (await response.json()) as T;
  };
  const project = await json<{ id: string }>(await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Knowledge graph acceptance", mode: "research" }) }));
  const root = (await json<{ node: { id: string } }>(await api.authedFetch(`/api/projects/${project.id}/nodes`, {
    method: "POST", body: JSON.stringify({ title: "Knowledge graph root", relation_type: "ROOT" }),
  }))).node.id;
  const entity = async (title: string, entityType = "LEMMA", summary = `${title} summary`) => (await json<{ id: string }>(await api.authedFetch(`/api/projects/${project.id}/consensus`, {
    method: "POST", body: JSON.stringify({ entity_type: entityType, title, summary, source_node_id: root, cited_node_ids: [root] }),
  }))).id;
  const link = async (from: string, to: string, edgeType: string) => {
    await json(await api.authedFetch(`/api/projects/${project.id}/consensus/edges`, {
      method: "POST", body: JSON.stringify({ from_entity_id: from, to_entity_id: to, edge_type: edgeType }),
    }));
  };

  try {
    // A display cycle through all three typed edge kinds, plus a wikilink.
    const alpha = await entity("Cycle alpha assumption", "ASSUMPTION", "Relies on [[Cycle beta lemma]] #keystone");
    const beta = await entity("Cycle beta lemma");
    const gamma = await entity("Cycle gamma lemma");
    await link(beta, alpha, "DEPENDS_ON");
    await link(beta, gamma, "DERIVES");
    await link(gamma, alpha, "CONTRADICTS");
    const isolated = await entity("Disconnected dead end", "DEAD_END");
    // A dense representative cluster: 48 entries, chained and cross-linked.
    const dense: string[] = [];
    for (let index = 0; index < 48; index++) dense.push(await entity(`Dense entry ${index.toString().padStart(2, "0")}`, index % 6 ? "LEMMA" : "ASSUMPTION"));
    for (let index = 1; index < dense.length; index++) await link(dense[index]!, dense[Math.floor((index - 1) / 3)]!, "DEPENDS_ON");
    for (let index = 0; index < 24; index++) await link(dense[index]!, dense[(index * 7 + 11) % 48]!, "DERIVES");
    await link(dense[0]!, gamma, "DEPENDS_ON");
    const total = 4 + dense.length;

    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    const base = `/${workspace.slug}/projects/${project.id}`;
    await page.goto(`${base}?view=consensus`);
    const viewport = page.getByTestId("consensus-canvas-viewport");
    const nodes = page.locator("[data-graph-consensus-id]");
    const node = (id: string) => page.locator(`[data-graph-consensus-id="${id}"]`);
    await expect(nodes).toHaveCount(total, { timeout: 60_000 });
    // Fit keeps every entry inside the viewport.
    const expectGraphFits = () => expect.poll(async () => {
      const box = (await viewport.boundingBox())!;
      const boxes = await nodes.evaluateAll((elements) => elements.map((element) => element.querySelector("circle")!.getBoundingClientRect()));
      return boxes.every((rect) => rect.x >= box.x - 1 && rect.y >= box.y - 1 && rect.right <= box.x + box.width + 1 && rect.bottom <= box.y + box.height + 1);
    }, { timeout: 15_000 }).toBe(true);
    await expectGraphFits();
    await expect(node(isolated)).toBeVisible();
    await expect(page.locator('[data-edge-kind="CONTRADICTS"]')).toHaveCount(1);
    // The wikilink is its own navigational kind beside the typed DEPENDS_ON on the same pair.
    const wikilink = page.locator(`[data-edge-kind="WIKILINK"][data-display-from="${alpha}"][data-display-to="${beta}"]`);
    await expect(wikilink).toHaveCount(1);
    await expect(page.locator(`[data-edge-kind="DEPENDS_ON"][data-stored-from="${beta}"][data-stored-to="${alpha}"]`)).toHaveAttribute("data-display-from", alpha);
    await page.getByTestId("consensus-graph-legend").locator("summary").click();
    await expect(page.getByTestId("consensus-graph-legend")).toContainText("navigation only");
    await shot(page, "01-overview-desktop");
    await page.getByTestId("consensus-graph-legend").locator("summary").click();

    // Select from the canvas: URL, details and list stay aligned.
    await node(gamma).click();
    await expect(page).toHaveURL(new RegExp(`view=consensus&entity=${gamma}`));
    await expect(page.getByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", gamma);
    await expect(page.locator(`[data-consensus-id="${gamma}"]`)).toHaveAttribute("aria-pressed", "true");
    await expect(node(gamma)).toHaveAttribute("aria-pressed", "true");
    // The text alternative lists relations in their stored direction.
    const textView = page.getByTestId("consensus-graph-text-view");
    await textView.locator("summary").click();
    await expect(textView).toContainText("Cycle gamma lemma— contradicts →Cycle alpha assumption");
    await expect(textView).toContainText("Cycle alpha assumption— links to →Cycle beta lemma");
    await textView.locator("summary").click();
    // Hover highlights neighbours only.
    await node(alpha).hover();
    await expect(node(isolated)).toHaveAttribute("data-dimmed", "true");
    await expect(node(beta)).not.toHaveAttribute("data-dimmed", "true");
    await expect(node(beta)).toHaveAttribute("data-neighbor", "true");
    await shot(page, "02-selected-hover-desktop");
    await page.mouse.move(0, 0);

    // Local graph and depth.
    await page.getByRole("button", { name: "Local graph" }).click();
    await expect(nodes).toHaveCount(4);
    await page.getByRole("slider").fill("2");
    await expect.poll(() => nodes.count()).toBeGreaterThan(4);
    await expect(node(isolated)).toHaveCount(0);
    await shot(page, "03-local-depth-2");
    await page.getByRole("button", { name: "Overview" }).click();
    await expect(nodes).toHaveCount(total);

    // Wheel and button zoom, background pan and node drag.
    const zoomLabel = page.getByTestId("consensus-canvas-zoom");
    await page.getByRole("button", { name: "Fit graph to view" }).click();
    const zoomBefore = (await zoomLabel.textContent())!;
    const area = (await viewport.boundingBox())!;
    await page.mouse.move(area.x + area.width / 2, area.y + area.height / 2);
    await page.mouse.wheel(0, -400);
    await expect(zoomLabel).not.toHaveText(zoomBefore);
    await page.getByRole("button", { name: "Fit graph to view" }).click();
    await expect(zoomLabel).toHaveText(zoomBefore);
    await page.getByRole("button", { name: "Zoom in" }).click();
    await expect(zoomLabel).not.toHaveText(zoomBefore);
    await page.getByRole("button", { name: "Fit graph to view" }).click();
    const panStart = await disc(node(isolated));
    await page.mouse.move(area.x + area.width - 14, area.y + 14);
    await page.mouse.down();
    await page.mouse.move(area.x + area.width - 94, area.y + 54, { steps: 6 });
    await page.mouse.up();
    const panEnd = await disc(node(isolated));
    expect(Math.round(panEnd.x - panStart.x)).toBe(-80);
    expect(Math.round(panEnd.y - panStart.y)).toBe(40);
    const dragStart = await disc(node(isolated));
    await page.mouse.move(dragStart.x + dragStart.width / 2, dragStart.y + dragStart.height / 2);
    await page.mouse.down();
    await page.mouse.move(dragStart.x + dragStart.width / 2 + 60, dragStart.y + dragStart.height / 2 + 30, { steps: 8 });
    await page.mouse.up();
    await expect.poll(async () => {
      const box = await disc(node(isolated));
      return Math.hypot(box.x - dragStart.x, box.y - dragStart.y);
    }).toBeGreaterThan(20);
    // A drag does not change the selection.
    await expect(page).toHaveURL(new RegExp(`entity=${gamma}`));

    // Search focus.
    const search = page.getByRole("textbox", { name: "Find in graph" });
    await search.fill("Dense entry 37");
    await search.press("Enter");
    await expect(page).toHaveURL(new RegExp(`entity=${dense[37]}`));
    await expect(node(dense[37]!)).toBeInViewport();
    await search.fill("#keystone");
    await expect(page.getByTestId("consensus-graph-matches")).toHaveText("1 match");
    await expect(node(alpha)).toHaveAttribute("data-match", "true");
    await search.fill("");

    // Keyboard: the selected entry is the only tab stop; arrows move, Enter selects.
    await expect(page.locator('[data-graph-consensus-id][tabindex="0"]')).toHaveCount(1);
    await node(dense[37]!).focus();
    await page.keyboard.press("ArrowRight");
    const focused = await page.evaluate(() => document.activeElement?.getAttribute("data-graph-consensus-id"));
    expect(focused).toBe(dense[38]);
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(new RegExp(`entity=${focused}`));
    const keyZoom = (await zoomLabel.textContent())!;
    await page.keyboard.press("+");
    await expect(zoomLabel).not.toHaveText(keyZoom);
    await page.keyboard.press("0");
    await shot(page, "04-keyboard-focus");

    // Graph change: publishing adds the entry to the canvas without a reload.
    await page.getByRole("button", { name: "+ Publish" }).click();
    await page.getByLabel("Title").fill("Freshly published entry");
    await page.getByRole("button", { name: "Publish", exact: true }).click();
    await expect(nodes).toHaveCount(total + 1);
    await expect(page.getByTestId("consensus-inspector")).toContainText("Freshly published entry");

    // Narrow screen: the canvas stays usable and nothing overflows sideways.
    await page.setViewportSize({ width: 390, height: 844 });
    await expectGraphFits();
    await page.goto(`${base}?view=consensus&entity=${gamma}`);
    await expect(nodes).toHaveCount(total + 1, { timeout: 60_000 });
    const narrow = (await viewport.boundingBox())!;
    expect(narrow.height).toBeGreaterThanOrEqual(280);
    expect(narrow.width).toBeGreaterThan(300);
    const overflow = await page.getByTestId("consensus-workspace").evaluate((element) => element.scrollWidth - element.clientWidth);
    expect(overflow).toBeLessThanOrEqual(0);
    // Stacked panels never overlap: list, then canvas, then details.
    const canvasBox = (await page.getByLabel("Consensus topology", { exact: true }).boundingBox())!;
    const detailsBox = (await page.getByLabel("Consensus details").boundingBox())!;
    expect(detailsBox.y).toBeGreaterThanOrEqual(canvasBox.y + canvasBox.height - 1);
    const listBox = (await page.getByLabel("Consensus filters").boundingBox())!;
    expect(canvasBox.y).toBeGreaterThanOrEqual(listBox.y + listBox.height - 1);
    await viewport.scrollIntoViewIfNeeded();
    await expect(node(gamma)).toHaveAttribute("aria-pressed", "true");
    await page.getByRole("button", { name: "Local graph" }).click();
    await expect(nodes).toHaveCount(4);
    await expectGraphFits();
    const relations = (await page.getByTestId("consensus-graph-text-view").boundingBox())!;
    const details = (await page.getByLabel("Consensus details").boundingBox())!;
    expect(details.y).toBeGreaterThanOrEqual(relations.y + relations.height - 1);
    await shot(page, "05-narrow-local");
    await page.getByLabel("Consensus details").scrollIntoViewIfNeeded();
    await shot(page, "06-narrow-details");
  } finally {
    await api.authedFetch(`/api/projects/${project.id}`, { method: "DELETE" });
  }
});
