import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("compare stable production zoom on the same Research snapshot", async ({ page }) => {
  const snapshot = process.env.PROJECT_TREE_SNAPSHOT;
  test.skip(!snapshot, "Set PROJECT_TREE_SNAPSHOT to read-only tree JSON");
  test.setTimeout(180_000);
  const tree = JSON.parse(readFileSync(snapshot!, "utf8"));
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`canvas-comparison-${suffix}@multica.ai`, "Canvas comparison");
  const workspace = await api.ensureWorkspace("Canvas comparison", `canvas-compare-${suffix}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Canvas comparison", mode: "research" }) });
  expect(response.status).toBe(201);
  const { id } = await response.json();
  try {
    await page.route(`**/api/projects/${id}/tree`, route => route.fulfill({ json: tree }));
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects/${id}?view=tree`);
    const graph = page.getByRole("region", { name: "Proposition tree" });
    await expect(graph.locator("[data-proposition-id]")).toHaveCount(tree.nodes.length);
    const fit = graph.getByRole("button", { name: "Fit tree to view" });
    const sample = async (phase: string) => {
      await fit.click();
      await graph.screenshot({ path: test.info().outputPath(`${phase}.png`) });
      const results = [];
      for (let trial = 0; trial < 3; trial++) {
        await page.waitForTimeout(400);
        results.push(await graph.evaluate(async element => {
          const layer = element.querySelector<HTMLElement>("[data-graph-layer]")!;
          const rect = element.getBoundingClientRect();
          const times: number[] = [];
          let changes = 0;
          let dispatchTime = 0;
          for (let i = 0; i <= 120; i++) {
            times.push(await new Promise<number>(resolve => requestAnimationFrame(resolve)));
            const before = layer.style.transform;
            const dispatchStart = performance.now();
            element.dispatchEvent(new WheelEvent("wheel", { clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2,
              deltaY: i % 2 ? 12 : -12, bubbles: true, cancelable: true }));
            dispatchTime += performance.now() - dispatchStart;
            if (before !== layer.style.transform) changes++;
          }
          return { fps: 120_000 / (times.at(-1)! - times[0]!), changes, meanDispatchMs: dispatchTime / 121,
            layerSize: [layer.offsetWidth, layer.offsetHeight], transform: layer.style.transform };
        }));
      }
      console.log("COMPARISON", JSON.stringify({ phase, nodes: tree.nodes.length, results }));
      for (const item of results) expect(item.changes).toBeGreaterThan(100);
    };
    await sample("default");
    await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
    await fit.click();
    const draggable = await graph.evaluate((element, references: { source_node_id: string; target_node_id: string }[]) => {
      for (const reference of references) {
        const target = element.querySelector<HTMLElement>(`[data-proposition-id="${reference.source_node_id}"]`);
        if (!target) continue;
        const box = target.getBoundingClientRect();
        const x = box.x + box.width / 2, y = box.y + box.height / 2;
        const hit = document.elementFromPoint(x, y);
        if (hit?.closest("[data-proposition-id]") === target) return { ...reference, x, y };
      }
      return null;
    }, tree.references);
    expect(draggable).toBeTruthy();
    const neighbour = graph.locator(`[data-proposition-id="${draggable!.target_node_id}"]`);
    const initialNeighbour = (await neighbour.boundingBox())!;
    await page.mouse.move(draggable!.x, draggable!.y);
    await page.mouse.down();
    await page.mouse.move(draggable!.x + 20, draggable!.y + 10, { steps: 5 });
    const drag = await graph.evaluate(async element => {
      const samples: number[] = [];
      let previous = await new Promise<number>(resolve => requestAnimationFrame(resolve));
      for (let i = 0; i < 60; i++) {
        const next = await new Promise<number>(resolve => requestAnimationFrame(resolve));
        samples.push(next - previous);
        previous = next;
      }
      return { meanMs: samples.reduce((sum, dt) => sum + dt, 0) / samples.length,
        p95Ms: samples.sort((a, b) => a - b)[Math.floor(samples.length * 0.95)],
        simulating: element.querySelector("[data-graph-layer]")!.hasAttribute("data-simulating") };
    });
    const movedNeighbour = (await neighbour.boundingBox())!;
    await page.mouse.up();
    console.log("DRAG_COMPARISON", JSON.stringify({ nodes: tree.nodes.length, ...drag,
      neighbourDeltaPx: Math.hypot(movedNeighbour.x - initialNeighbour.x, movedNeighbour.y - initialNeighbour.y) }));
    await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
    const settings = graph.getByRole("button", { name: "Forces", exact: true });
    if (await settings.count()) {
      await settings.click();
      for (const name of ["Center force", "Repel force", "Link force", "Link distance", "Dependency distance", "Cluster force"])
        await graph.getByRole("group", { name, exact: true }).getByRole("slider").press("ArrowRight");
      await expect.poll(() => graph.locator("[data-proposition-container]").evaluateAll(nodes => nodes.every(n => !(n as HTMLElement).style.transform)), { timeout: 30_000 }).toBe(true);
      await settings.click();
      await sample("tuned");
      await graph.getByRole("button", { name: "Reset layout" }).click();
      await sample("reset");
    }
  } finally { await api.authedFetch(`/api/projects/${id}`, { method: "DELETE" }); }
});
