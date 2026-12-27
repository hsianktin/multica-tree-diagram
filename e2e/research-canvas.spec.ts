import { expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

test("Research circles show all verdicts, cross-root arrows and responsive details", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`research-canvas-${suffix}@multica.ai`, "Canvas reviewer");
  const workspace = await api.ensureWorkspace("Research canvas", `canvas-${suffix}`);
  await api.markUserOnboarded();
  const res = await api.authedFetch("/api/projects", {
    method: "POST", body: JSON.stringify({ title: "Canvas acceptance", mode: "research" }),
  });
  expect(res.status).toBe(201);
  const { id } = await res.json();
  const endpoint = `/api/projects/${id}`;
  const statuses = ["pending", "running", "proved", "refuted", "stale", "pruned"];
  const nodes: string[] = [];
  try {
    for (const [index, status] of statuses.entries()) {
      const parent = index >= 2 ? nodes[index % 2] : null;
      const response = await api.authedFetch(parent ? `${endpoint}/nodes/${parent}/branches` : `${endpoint}/nodes`, {
        method: "POST", body: JSON.stringify({ title: `Claim ${status}`, relation_type: parent ? "SUBSET" : "ROOT" }),
      });
      expect(response.status).toBe(201);
      nodes.push((await response.json()).node.id);
    }
    const reference = await api.authedFetch(`${endpoint}/nodes/${nodes[2]}/references/${nodes[3]}`, { method: "POST" });
    expect(reference.status).toBe(204);
    const proof = await api.authedFetch(`${endpoint}/nodes/${nodes[2]}/proof`, {
      method: "PUT", body: JSON.stringify({ kind: "claim", arguments: [{ review: "unchecked", premise_ids: [nodes[3]] }] }),
    });
    expect(proof.status).toBe(204);
    // Seed verdicts directly because the state machine can propagate outcomes
    // to ancestors. Each fixture node must retain its independent color.
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      for (const [index, status] of statuses.entries()) {
        await db.query("UPDATE proposition_nodes SET status = $1 WHERE id = $2 AND project_id = $3", [status, nodes[index], id]);
      }
    } finally { await db.end(); }

    const manager = await api.seedProjectManager(id);
    const project = await api.authedFetch(endpoint);
    const { manager_issue_id: managerIssue } = await project.json();
    const note = await api.authedFetch(`/api/issues/${managerIssue}/comments`, {
      method: "POST", body: JSON.stringify({ content: "Canvas manager acceptance note", suppress_agent_ids: [manager.id] }),
    });
    expect(note.status).toBe(201);
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      localStorage.setItem("theme", "light");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects/${id}?view=tree`);
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const circles = graph.locator("[data-proposition-id]");
    await expect(circles).toHaveCount(6);
    await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
    await expect(graph.locator("[data-edge-kind=reference]")).toHaveCount(1);
    await expect(graph.locator("[data-edge-kind=proof]")).toHaveCount(1);
    await expect(page.getByRole("region", { name: "Main Agent" })).toHaveCount(1);
    await expect(page.getByRole("log").getByText("Canvas manager acceptance note")).toBeVisible();
    for (const status of statuses) await expect(graph.locator(`[data-status="${status}"]`)).toHaveCount(1);
    const colors = () => circles.evaluateAll(items => items.map(item => getComputedStyle(item).backgroundColor));
    expect(new Set(await colors()).size).toBe(6);
    await graph.screenshot({ path: test.info().outputPath("six-status-light.png") });
    await page.screenshot({ path: test.info().outputPath("research-workspace-light.png"), animations: "disabled" });
    const selected = graph.locator(`[data-proposition-id="${nodes[2]}"]`);
    await selected.focus();
    await page.keyboard.press("Enter");
    await expect(selected).toHaveAttribute("aria-pressed", "true");
    await expect(page.getByRole("log").getByText("Canvas manager acceptance note")).toHaveCount(0);
    const arrow = graph.locator(`path[data-edge-kind=reference][data-edge-source="${nodes[3]}"][data-edge-target="${nodes[2]}"]`);
    const proofArrow = graph.locator(`path[data-edge-kind=proof][data-edge-source="${nodes[3]}"][data-edge-target="${nodes[2]}"]`);
    await expect(proofArrow).toHaveAttribute("marker-end", /^url/);
    expect(await arrow.getAttribute("d")).not.toEqual(await proofArrow.getAttribute("d"));
    await expect(arrow).toHaveAttribute("marker-end", /^url/);
    const boundary = await arrow.evaluate((path: SVGPathElement) => {
      const node = document.querySelector<HTMLElement>(`[data-proposition-container="${path.dataset.edgeTarget}"]`)!;
      const circle = node.querySelector<HTMLElement>("[data-proposition-id]")!;
      const radius = circle.offsetWidth / 2;
      const point = path.getPointAtLength(path.getTotalLength());
      return Math.abs(Math.hypot(point.x - node.offsetLeft - radius, point.y - node.offsetTop - radius) - radius);
    });
    expect(boundary).toBeLessThan(1);
    await page.getByRole("button", { name: "Back to Main Agent" }).click();
    await expect(page.getByRole("log").getByText("Canvas manager acceptance note")).toBeVisible();
    await expect(selected).toHaveAttribute("aria-pressed", "false");
    await selected.click();
    await expect(selected).toHaveAttribute("aria-pressed", "true");
    await page.evaluate(() => document.documentElement.classList.add("dark"));
    expect(new Set(await colors()).size).toBe(6);
    await graph.screenshot({ path: test.info().outputPath("six-status-dark.png") });
    await page.getByRole("button", { name: "Fit tree to view" }).click();
    await page.setViewportSize({ width: 390, height: 844 });
    const mobileTree = page.locator("[data-tree-mobile-panes]").getByRole("button", { name: "Tree", exact: true });
    await mobileTree.click();
    await expect(graph).toBeVisible();
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    const layer = graph.locator("[data-graph-layer]");
    const zoomBefore = await layer.getAttribute("style");
    const box = (await graph.boundingBox())!;
    const cdp = await page.context().newCDPSession(page);
    const x = Math.round(box.x + box.width / 2), y = Math.round(box.y + box.height / 2);
    await cdp.send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 2 });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: x - 20, y, id: 1 }, { x: x + 20, y, id: 2 }] });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x - 50, y, id: 1 }, { x: x + 50, y, id: 2 }] });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await expect(layer).not.toHaveAttribute("style", zoomBefore!);
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    await graph.screenshot({ path: test.info().outputPath("six-status-narrow.png") });
    const target = graph.locator(`[data-proposition-id="${nodes[0]}"]`);
    const point = (await target.boundingBox())!;
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x: point.x + point.width / 2, y: point.y + point.height / 2, id: 1 }] });
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await expect(page).toHaveURL(new RegExp(`node=${nodes[0]}`));
    await mobileTree.click();
    await expect(target).toHaveAttribute("aria-pressed", "true");
    await cdp.detach();
  } finally {
    await api.authedFetch(endpoint, { method: "DELETE" });
  }
});
