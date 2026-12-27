import { expect, test, type Locator } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("consensus graph, bidirectional focus, publishing, filtering, and command search", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`consensus-graph-${runId}@multica.ai`, "Consensus Graph E2E");
  const workspace = await api.ensureWorkspace("Consensus Graph E2E", `consensus-graph-${runId}`);
  await api.markUserOnboarded();
  const projectIds: string[] = [];
  const createProject = async (title: string) => {
    const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title, mode: "research" }) });
    expect(response.status).toBe(201);
    const project = await response.json() as { id: string };
    projectIds.push(project.id);
    return project.id;
  };
  const createNode = async (projectId: string, title: string, parent?: string) => {
    const response = await api.authedFetch(`/api/projects/${projectId}/nodes${parent ? `/${parent}/branches` : ""}`, {
      method: "POST", body: JSON.stringify({ title, relation_type: parent ? "AND" : "ROOT" }),
    });
    expect(response.status).toBe(201);
    return ((await response.json()) as { node: { id: string } }).node.id;
  };
  const createConsensus = async (projectId: string, title: string, sourceNodeId: string, citedNodeIds: string[], entityType = "LEMMA", summary = "Coupled stability under weak damping") => {
    const response = await api.authedFetch(`/api/projects/${projectId}/consensus`, {
      method: "POST", body: JSON.stringify({ entity_type: entityType, title, summary, source_node_id: sourceNodeId, cited_node_ids: citedNodeIds }),
    });
    expect(response.status).toBe(201);
    return ((await response.json()) as { id: string }).id;
  };
  const createConsensusEdge = async (projectId: string, fromEntityId: string, toEntityId: string, edgeType: string) => {
    const response = await api.authedFetch(`/api/projects/${projectId}/consensus/edges`, {
      method: "POST", body: JSON.stringify({ from_entity_id: fromEntityId, to_entity_id: toEntityId, edge_type: edgeType }),
    });
    expect(response.status).toBe(201);
  };

  try {
    const projectId = await createProject("Consensus acceptance");
    const nodes: string[] = [];
    for (let index = 0; index < 20; index++) nodes.push(await createNode(projectId, `Graph proposition ${index}`, index ? nodes[0] : undefined));
    const entityId = await createConsensus(projectId, "Focused beam theorem", nodes[2]!, [nodes[7]!], "LEMMA", "Background evidence. ".repeat(40) + "spectral resonance");
    const assumptionId = await createConsensus(projectId, "Upstream acceptance assumption", nodes[1]!, [], "ASSUMPTION", "The dependency fixture root");
    // Persisted DEPENDS_ON points from the dependent lemma to its assumption.
    await createConsensusEdge(projectId, entityId, assumptionId, "DEPENDS_ON");
    const otherProjectId = await createProject("Other search project");
    const otherNode = await createNode(otherProjectId, "Cross-project spectral lemma");
    const otherEntityId = await createConsensus(otherProjectId, "Cross-project damping consensus", otherNode, [otherNode]);
    const partialTreeProjectId = await createProject("Partial tree availability");
    const partialTreeNode = await createNode(partialTreeProjectId, "Tree-only spectral node");
    await createConsensus(partialTreeProjectId, "Tree-only hidden consensus", partialTreeNode, [partialTreeNode]);
    const partialConsensusProjectId = await createProject("Partial consensus availability");
    const partialConsensusNode = await createNode(partialConsensusProjectId, "Consensus-only hidden node");
    const partialConsensusEntity = await createConsensus(partialConsensusProjectId, "Consensus-only spectral entity", partialConsensusNode, [partialConsensusNode]);
    const scrollProjectId = await createProject("Consensus topology scroll acceptance");
    const scrollNode = await createNode(scrollProjectId, "Scroll acceptance source node");
    const fillerNode = await createNode(scrollProjectId, "Unrelated fixture branch", scrollNode);
    for (let index = 0; index < 14; index++) {
      await createConsensus(scrollProjectId, `A fixture entry ${index.toString().padStart(2, "0")}`, fillerNode, []);
    }
    const scrollEntityId = await createConsensus(scrollProjectId, "Z offscreen acceptance entity", scrollNode, [scrollNode]);

    await page.addInitScript((token) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    const projectBaseUrl = `/${workspace.slug}/projects/${projectId}`;
    const projectUrl = `${projectBaseUrl}?view=tree&node=${nodes[2]}`;
    console.log(`Checking project tabs from default Tree and Consensus routes`);
    await page.goto(projectBaseUrl);
    const treeTab = page.getByRole("tab", { name: "Tree", exact: true }).first();
    const consensusTab = page.getByRole("tab", { name: "Consensus", exact: true }).first();
    const assertProjectView = async (label: "Home" | "Issues" | "Tree" | "Consensus", view: string, panel: () => Locator) => {
      const tab = page.getByRole("tab", { name: label, exact: true }).first();
      if (label === "Issues") {
        await page.getByRole("button", { name: "More actions", exact: true }).first().click();
        await page.getByRole("menuitem", { name: "Issues", exact: true }).click();
      } else {
        await tab.click();
      }
      await expect(tab).toHaveAttribute("aria-selected", "true");
      await expect(page).toHaveURL(new RegExp(`projects/${projectId}\\?view=${view}(?:&|$)`));
      await expect(panel()).toBeVisible();
      await expect(page.getByRole("region", { name: "Proposition tree" })).toHaveCount(label === "Tree" ? 1 : 0);
      await expect(page.getByTestId("consensus-workspace")).toHaveCount(label === "Consensus" ? 1 : 0);
    };
    await expect(treeTab).toHaveAttribute("aria-selected", "true");
    await expect(page.getByRole("region", { name: "Proposition tree" })).toBeVisible();
    await assertProjectView("Home", "home", () => page.getByRole("heading", { name: "Consensus acceptance", exact: true, level: 1 }));
    await assertProjectView("Issues", "issues", () => page.getByText("No issues linked", { exact: true }));
    await assertProjectView("Tree", "tree", () => page.getByRole("region", { name: "Proposition tree" }));
    await assertProjectView("Consensus", "consensus", () => page.getByTestId("consensus-workspace"));
    await assertProjectView("Home", "home", () => page.getByRole("heading", { name: "Consensus acceptance", exact: true, level: 1 }));
    await assertProjectView("Issues", "issues", () => page.getByText("No issues linked", { exact: true }));
    await assertProjectView("Consensus", "consensus", () => page.getByTestId("consensus-workspace"));
    await assertProjectView("Tree", "tree", () => page.getByRole("region", { name: "Proposition tree" }));
    await expect(consensusTab).toHaveAttribute("aria-selected", "false");

    const dialog = page.getByRole("dialog");
    const search = dialog.getByPlaceholder("Type a command or search...");
    const openPalette = async (query: string) => {
      await expect(dialog).toHaveCount(0);
      await page.keyboard.press("Control+k");
      await expect(dialog).toBeVisible();
      await expect(search).toBeVisible();
      await search.fill(query);
    };
    const settleDestination = async () => {
      await expect(dialog).toHaveCount(0);
      const url = new URL(page.url());
      if (url.searchParams.get("view") === "consensus") {
        const id = url.searchParams.get("entity")!;
        await expect(page.getByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", id);
        await expect(page.locator(`[data-graph-consensus-id="${id}"]`)).toBeInViewport();
      } else if (url.searchParams.get("view") === "tree") {
        const id = url.searchParams.get("node")!;
        await expect(page.locator(`[data-proposition-id="${id}"]`)).toHaveAttribute("aria-pressed", "true");
      }
    };
    const assertConsensusFocus = async (id: string) => {
      await expect(page.getByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", id);
      const topology = page.getByLabel("Consensus topology", { exact: true });
      const target = page.locator(`[data-graph-consensus-id="${id}"]`);
      await expect(target).toBeInViewport();
      // The canvas pans its own viewport to the selection instead of scrolling.
      const geometry = await topology.evaluate((viewport, entityId) => {
        const canvas = viewport.querySelector('[data-testid="consensus-canvas-viewport"]')!;
        const entity = viewport.querySelector(`[data-graph-consensus-id="${entityId}"]`)!;
        const viewportBox = canvas.getBoundingClientRect();
        const entityBox = entity.getBoundingClientRect();
        return {
          left: Math.round(entityBox.left - viewportBox.left),
          right: Math.round(entityBox.right - viewportBox.left),
          top: Math.round(entityBox.top - viewportBox.top),
          bottom: Math.round(entityBox.bottom - viewportBox.top),
          width: canvas.clientWidth,
          height: canvas.clientHeight,
        };
      }, id);
      expect(geometry.left).toBeGreaterThanOrEqual(0);
      expect(geometry.top).toBeGreaterThanOrEqual(0);
      expect(geometry.right).toBeLessThanOrEqual(geometry.width);
      expect(geometry.bottom).toBeLessThanOrEqual(geometry.height);
      console.log("Consensus topology focus geometry:", geometry);
    };

    console.log(`Opening fixture ${projectUrl}`);
    await page.goto(projectUrl);
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const target = graph.locator(`[data-proposition-id="${nodes[2]}"]`);
    await expect(target).toHaveAttribute("aria-pressed", "true", { timeout: 90_000 });
    await expect.poll(async () => {
      const targetBox = (await target.boundingBox())!;
      const graphBox = (await graph.boundingBox())!;
      const hud = (await graph.locator("[data-front-hud]").boundingBox())!;
      const openHeight = Math.max(hud.y - graphBox.y - 12, graphBox.height / 2);
      return Math.max(
        Math.abs(targetBox.x + targetBox.width / 2 - graphBox.x - graphBox.width / 2),
        Math.abs(targetBox.y + targetBox.height / 2 - graphBox.y - openHeight / 2),
      );
    }).toBeLessThan(4);

    await page.getByLabel("Node inspector").getByRole("tab", { name: "Consensus", exact: true }).click();
    await page.getByRole("button", { name: /Focused beam theorem/ }).click();
    await expect(page).toHaveURL(new RegExp(`view=consensus&entity=${entityId}`));
    await expect(page.getByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", entityId);
    const displayedEdge = page.locator('[data-stored-from="' + entityId + '"][data-stored-to="' + assumptionId + '"]');
    await expect(displayedEdge).toHaveAttribute("data-display-from", assumptionId);
    await expect(displayedEdge).toHaveAttribute("data-display-to", entityId);
    await expect(displayedEdge).toHaveAttribute("data-edge-kind", "DEPENDS_ON");
    await expect(displayedEdge.locator("path")).toHaveAttribute("marker-end", /-arrow-DEPENDS_ON\)$/);
    await page.getByTestId("consensus-inspector").getByRole("link", { name: "Graph proposition 7" }).click();
    await expect(page).toHaveURL(new RegExp(`view=tree&node=${nodes[7]}`));
    await expect(graph.locator(`[data-proposition-id="${nodes[7]}"]`)).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByRole("tab", { name: "Consensus", exact: true }).first()).toBeVisible();
    await page.getByRole("tab", { name: "Consensus", exact: true }).first().click();
    await page.locator(`[data-consensus-id="${entityId}"]`).click();
    await expect(page.getByTestId("consensus-inspector")).toHaveAttribute("data-entity-id", entityId);

    await page.getByRole("button", { name: "+ Publish" }).click();
    await page.getByLabel("Title").fill("Published acceptance result");
    await page.getByLabel("Summary").fill("Published through the consensus graph fixture");
    await page.getByLabel("Source node").selectOption(nodes[3]!);
    await page.getByRole("button", { name: "Publish", exact: true }).click();
    await expect(page.getByTestId("consensus-inspector")).toContainText("Published acceptance result");
    await page.getByRole("button", { name: "DEAD_END", exact: true }).click();
    await expect(page.locator("[data-consensus-id]")).toHaveCount(0);
    await expect(page.getByText("No consensus matches this filter.")).toBeVisible();
    await page.getByRole("button", { name: "DEAD_END", exact: true }).click();
    await page.getByRole("button", { name: "ASSUMPTION", exact: true }).click();
    await expect(page.locator("[data-consensus-id]")).toHaveCount(1);
    await page.getByRole("button", { name: "ASSUMPTION", exact: true }).click();
    await expect(page.locator("[data-consensus-id]")).toHaveCount(3);

    const searchFailureStart = Date.now();
    const consensusFailurePattern = `**/api/projects/${partialTreeProjectId}/consensus`;
    const treeFailurePattern = `**/api/projects/${partialConsensusProjectId}/tree`;
    let consensusAborts = 0;
    let treeAborts = 0;
    await page.route(consensusFailurePattern, (route) => {
      consensusAborts++;
      return route.abort();
    });
    await page.route(treeFailurePattern, (route) => {
      treeAborts++;
      return route.abort();
    });
    const coldStart = Date.now();
    await openPalette("Cross-project spectral lemma");
    const crossProjectRow = page.getByRole("dialog").getByText("Cross-project spectral lemma", { exact: true });
    await expect(crossProjectRow).toBeVisible();
    const coldMs = Date.now() - coldStart;
    await crossProjectRow.click();
    await expect(page).toHaveURL(new RegExp(`projects/${otherProjectId}\\?view=tree&node=${otherNode}`));
    await expect(page.locator(`[data-proposition-id="${otherNode}"]`)).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByRole("dialog")).toHaveCount(0);
    await settleDestination();
    for (const [query, row, href] of [
      ["spectral", "Cross-project spectral lemma", `projects/${otherProjectId}?view=tree&node=${otherNode}`],
      ["weak damping", "Cross-project damping consensus", `projects/${otherProjectId}?view=consensus&entity=${otherEntityId}`],
      [otherNode, "Cross-project spectral lemma", `projects/${otherProjectId}?view=tree&node=${otherNode}`],
      [otherEntityId, "Cross-project damping consensus", `projects/${otherProjectId}?view=consensus&entity=${otherEntityId}`],
    ] as const) {
      await openPalette(query);
      const resultRow = page.getByRole("dialog").getByText(row, { exact: true });
      await expect(resultRow).toBeVisible();
      const start = Date.now();
      await resultRow.click();
      await expect.poll(() => page.url()).toContain(href);
      await settleDestination();
      console.log(`Command lookup ${query}: ${Date.now() - start} ms to navigate and match URL`);
    }
    await openPalette("spectral resonance");
    const lateKeywordRow = page.getByRole("dialog").getByText("Focused beam theorem", { exact: true });
    await expect(lateKeywordRow).toBeVisible();
    await search.fill("unmatched-acceptance-control");
    await expect(page.getByRole("dialog").getByText("Focused beam theorem", { exact: true })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);

    await openPalette(partialTreeNode);
    const partialTreeRow = page.getByRole("dialog").getByText("Tree-only spectral node", { exact: true });
    await expect(partialTreeRow).toBeVisible();
    await expect.poll(() => consensusAborts).toBeGreaterThan(0);
    await partialTreeRow.click();
    await expect(page).toHaveURL(new RegExp(`projects/${partialTreeProjectId}\\?view=tree&node=${partialTreeNode}`));
    await settleDestination();
    await page.unroute(consensusFailurePattern);

    await openPalette(partialConsensusEntity);
    const partialConsensusRow = page.getByRole("dialog").getByText("Consensus-only spectral entity", { exact: true });
    await expect(partialConsensusRow).toBeVisible();
    await expect.poll(() => treeAborts).toBeGreaterThan(0);
    await partialConsensusRow.click();
    await expect(page).toHaveURL(new RegExp(`projects/${partialConsensusProjectId}\\?view=consensus&entity=${partialConsensusEntity}`));
    await settleDestination();
    await page.unroute(treeFailurePattern);
    console.log(`Partial-resource palette checks passed with verified consensus aborts (${consensusAborts}) and tree aborts (${treeAborts})`);
    console.log(`Cold cross-project command open-to-visible-row: ${coldMs} ms`);
    console.log(`Search failure replay duration: ${Date.now() - searchFailureStart} ms`);

    const scrollProjectUrl = `/${workspace.slug}/projects/${scrollProjectId}`;
    const scrollConsensusUrl = `${scrollProjectUrl}?view=consensus&entity=${scrollEntityId}`;
    await page.goto(scrollConsensusUrl);
    await assertConsensusFocus(scrollEntityId);
    await page.goto(`${scrollProjectUrl}?view=tree&node=${scrollNode}`);
    await expect(page.locator(`[data-proposition-id="${scrollNode}"]`)).toHaveAttribute("aria-pressed", "true");
    await page.getByLabel("Node inspector").getByRole("tab", { name: "Consensus", exact: true }).click();
    await page.getByRole("button", { name: /Z offscreen acceptance entity/ }).click();
    await expect(page).toHaveURL(scrollConsensusUrl);
    await settleDestination();
    await assertConsensusFocus(scrollEntityId);
    await page.goto(`${scrollProjectUrl}?view=tree&node=${scrollNode}`);
    await expect(page.locator(`[data-proposition-id="${scrollNode}"]`)).toHaveAttribute("aria-pressed", "true");
    await openPalette(scrollEntityId);
    await page.getByRole("dialog").getByText("Z offscreen acceptance entity", { exact: true }).click();
    await expect(page).toHaveURL(scrollConsensusUrl);
    await settleDestination();
    await assertConsensusFocus(scrollEntityId);
    console.log("Offscreen consensus focus passed for deep link, node inspector, and palette selection");
  } finally {
    for (const id of projectIds) await api.authedFetch(`/api/projects/${id}`, { method: "DELETE" });
  }
});

test("Consensus source links retain both swimlane filters", async ({ page }) => {
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`consensus-lanes-${suffix}@multica.ai`, "Consensus Swimlanes E2E");
  const workspace = await api.ensureWorkspace("Consensus Swimlanes E2E", `consensus-lanes-${suffix}`);
  await api.markUserOnboarded();
  async function create(path: string, body: unknown) {
    const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify(body) });
    expect(response.status, await response.clone().text()).toBe(201);
    return response.json();
  }
  const { id: projectId } = await create("/api/projects", { title: "Consensus filters replay", mode: "research" }) as { id: string };
  const base = `/api/projects/${projectId}`;
  try {
    const { node } = await create(`${base}/nodes`, { title: "Source proposition", relation_type: "ROOT" }) as { node: { id: string } };
    const { id: entity } = await create(`${base}/consensus`, {
      title: "Source lemma",
      entity_type: "LEMMA",
      source_node_id: node.id,
    }) as { id: string };
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects/${projectId}?view=consensus&entity=${entity}&front=1&unfinished=1`, { waitUntil: "domcontentloaded" });
    await page.getByTestId("consensus-inspector").getByRole("link", { name: "Source proposition" }).click();
    await expect(page.locator(`[data-proposition-id="${node.id}"]`)).toHaveAttribute("aria-pressed", "true");
    const params = new URL(page.url()).searchParams;
    expect(params.get("front")).toBe("1");
    expect(params.get("unfinished")).toBe("1");
    await page.getByRole("button", { name: "View in swimlanes" }).click();
    const swimlanes = page.getByRole("region", { name: "24-hour swimlanes" });
    await expect(swimlanes.getByRole("checkbox", { name: "Active Front only" })).toBeChecked();
    await expect(swimlanes.getByRole("checkbox", { name: "Hide finished" })).toBeChecked();
    await expect(swimlanes.locator(`[data-lane-node="${node.id}"]`)).toHaveAttribute("data-focused", "true");
  } finally {
    await api.authedFetch(base, { method: "DELETE" });
  }
});
