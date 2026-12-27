import { readFileSync, writeFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

const snapshot = process.env.PROJECT_TREE_SNAPSHOT;
test("real Research snapshot retains stable positions and responsive drag and zoom", async ({ page }) => {
  test.skip(!snapshot, "Set PROJECT_TREE_SNAPSHOT to a tree-list JSON export");
  test.setTimeout(240_000);
  const tree = JSON.parse(readFileSync(snapshot!, "utf8"));
  const api = new TestApiClient();
  const run = Date.now().toString(36);
  await api.login(`research-force-${run}@multica.ai`, "Research force snapshot");
  const workspace = await api.ensureWorkspace("Research snapshot workspace", `research-force-${run}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", {
    method: "POST", body: JSON.stringify({ title: "Research snapshot", mode: "research" }),
  });
  expect(response.status).toBe(201);
  const { id } = await response.json();
  try {
    await page.route(`**/api/projects/${id}/tree`, route => route.fulfill({ json: tree }));
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects`, { timeout: 180_000 });
    await page.getByRole("button", { name: "Research snapshot", exact: true }).first().click();
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const cards = graph.locator("[data-proposition-id]");
    await expect(cards).toHaveCount(tree.nodes.length, { timeout: 90_000 });
    const positions = () => cards.evaluateAll(elements => elements.map(element => ({
      id: element.getAttribute("data-proposition-id"), x: element.parentElement!.style.left,
      y: element.parentElement!.style.top,
    })));
    const settled = async () => {
      await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
      await expect.poll(async () => cards.evaluateAll(nodes => nodes.every(node => !node.parentElement!.style.transform)), { timeout: 30_000 }).toBe(true);
    };
    await settled();
    const before = await positions();
    const rectangles = await cards.evaluateAll(elements => elements.map(element => ({
      x: element.parentElement!.offsetLeft, y: element.parentElement!.offsetTop,
      width: (element as HTMLElement).offsetWidth, height: (element as HTMLElement).offsetHeight,
    })));
    let overlaps = 0;
    for (const [index, a] of rectangles.entries()) {
      for (const b of rectangles.slice(index + 1)) {
        if (Math.hypot(a.x + a.width / 2 - b.x - b.width / 2, a.y + a.height / 2 - b.y - b.height / 2) < (a.width + b.width) / 2 - 1) overlaps++;
      }
    }
    expect(overlaps).toBe(0);
    // Dependencies run from left to right. A few may lose to the tree edges.
    const left = new Map(before.map(({ id, x }) => [id, parseFloat(x)]));
    const forward = tree.references.filter((edge: { source_node_id: string; target_node_id: string }) =>
      left.get(edge.source_node_id)! > left.get(edge.target_node_id)!);
    expect(forward.length).toBeGreaterThan(tree.references.length * 0.85);
    expect(await graph.locator("[data-cluster-outline]").count()).toBeGreaterThan(1);
    await page.reload();
    await expect(cards).toHaveCount(tree.nodes.length, { timeout: 90_000 });
    await settled();
    expect(await positions()).toEqual(before);
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    await graph.screenshot({ path: test.info().outputPath("real-tree-fit.png") });
    const measureZoom = async (name: string) => {
      // The performance check measures steady zoom after Fit/Reset or drag
      // has finished, including the preceding zoom gesture's 150 ms settle.
      await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-zooming", "");
      await page.waitForTimeout(250);
      return graph.evaluate(async (element, name) => {
        performance.mark(`real-zoom-${name}-start`);
        const layer = element.querySelector<HTMLElement>("[data-graph-layer]")!;
        const rect = element.getBoundingClientRect();
        const times: number[] = [];
        let changes = 0;
        for (let i = 0; i <= 120; i++) {
          times.push(await new Promise<number>(resolve => requestAnimationFrame(resolve)));
          const before = layer.style.transform;
          element.dispatchEvent(new WheelEvent("wheel", {
            clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2,
            deltaY: i % 2 === 0 ? -12 : 12, bubbles: true, cancelable: true,
          }));
          if (before !== layer.style.transform) changes++;
        }

        performance.mark(`real-zoom-${name}-end`);
        const animations = [...layer.querySelectorAll(".animate-front-envelope, .animate-front-anchor")];
        return { fps: 120_000 / (times.at(-1)! - times[0]!), changes,
          frontPaused: animations.every(animation => getComputedStyle(animation).animationPlayState === "paused") };
      }, name);
    };
    const defaultFrames = await measureZoom("default");
    console.log("DEFAULT_ZOOM", JSON.stringify(defaultFrames));
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    const settings = graph.getByRole("button", { name: "Forces", exact: true });
    await settings.click();
    const labels = ["Center force", "Repel force", "Link force", "Link distance", "Dependency distance", "Cluster force"];
    const readForces = async () => Promise.all(labels.map(label =>
      graph.getByRole("group", { name: label, exact: true }).getByRole("slider").getAttribute("aria-valuenow")));
    const defaults = await readForces();
    for (const label of labels) await graph.getByRole("group", { name: label, exact: true }).getByRole("slider").press("ArrowRight");
    const tuned = await readForces();
    expect(tuned.every((value, index) => value !== defaults[index])).toBe(true);
    await expect.poll(async () => cards.evaluateAll(nodes => nodes.every(node => !node.parentElement!.style.transform)), { timeout: 30_000 }).toBe(true);
    expect(await positions()).not.toEqual(before);
    const tunedPositions = await positions();
    await page.waitForTimeout(700);
    expect(await positions()).toEqual(tunedPositions);
    const tunedOverlap = await cards.evaluateAll(nodes => {
      const circles = nodes.map(node => ({
        x: node.parentElement!.offsetLeft, y: node.parentElement!.offsetTop, r: (node as HTMLElement).offsetWidth / 2,
      }));
      return circles.reduce((count, a, i) => count + circles.slice(i + 1).filter(b => Math.hypot(a.x + a.r - b.x - b.r, a.y + a.r - b.y - b.r) < a.r + b.r - 1).length, 0);
    });
    expect(tunedOverlap).toBe(0);
    console.log("TUNED", JSON.stringify({ defaults, tuned, overlaps: tunedOverlap, changed: tunedPositions.filter((p, i) => p.x !== before[i]?.x || p.y !== before[i]?.y).length }));
    await settings.click();
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    await graph.screenshot({ path: test.info().outputPath("real-tree-tuned.png") });
    const tunedFrames = await measureZoom("tuned");
    console.log("TUNED_ZOOM", JSON.stringify(tunedFrames));
    await page.reload();
    await expect(cards).toHaveCount(tree.nodes.length);
    await settings.click();
    expect(await readForces()).toEqual(tuned);
    await graph.getByRole("button", { name: "Restore defaults" }).click();
    expect(await readForces()).toEqual(defaults);
    await settings.click();
    await graph.getByRole("button", { name: "Reset layout" }).click();
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    await settled();
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    const reference = tree.references[0];
    const target = graph.locator(`[data-proposition-id="${reference.source_node_id}"]`);
    const neighbor = graph.locator(`[data-proposition-id="${reference.target_node_id}"]`);
    const referenceEdges = graph.locator("[data-edge-kind=reference]");
    await expect(referenceEdges).toHaveCount(tree.references.length);
    await expect(graph.locator(`[data-edge-kind=reference][data-edge-source="${reference.target_node_id}"][data-edge-target="${reference.source_node_id}"]`)).toHaveAttribute("marker-end", /url/);
    const neighborBefore = (await neighbor.boundingBox())!;
    const bounds = (await target.boundingBox())!;
    await page.mouse.move(bounds.x + bounds.width / 2, bounds.y + bounds.height / 2);
    const start = Date.now();
    await page.mouse.down();
    await page.mouse.move(bounds.x + bounds.width / 2 + 20, bounds.y + bounds.height / 2 + 10, { steps: 5 });
    await expect.poll(async () => (await target.boundingBox())!.x - bounds.x).toBeCloseTo(20, 0);
    const displacement = async () => {
      const next = (await neighbor.boundingBox())!;
      return Math.hypot(next.x - neighborBefore.x, next.y - neighborBefore.y);
    };
    await expect.poll(displacement).toBeGreaterThan(1);
    const neighborDuringDrag = await displacement();
    const boundaryErrors = await graph.evaluate((element, edge) => {
      const path = element.querySelector<SVGPathElement>(`[data-edge-kind=reference][data-edge-source="${edge.target_node_id}"][data-edge-target="${edge.source_node_id}"]`)!;
      const matrix = path.getScreenCTM()!;
      return ([edge.target_node_id, edge.source_node_id] as const).map((id, index) => {
        const point = path.getPointAtLength(index ? path.getTotalLength() : 0).matrixTransform(matrix);
        const box = element.querySelector(`[data-proposition-id="${id}"]`)!.getBoundingClientRect();
        return Math.abs(Math.hypot(point.x - box.x - box.width / 2, point.y - box.y - box.height / 2) - box.width / 2);
      });
    }, reference);
    expect(Math.max(...boundaryErrors)).toBeLessThan(1);
    const dragFrames = await graph.evaluate(async element => {
      const intervals: number[] = [];
      let previous = await new Promise<number>(resolve => requestAnimationFrame(resolve));
      for (let i = 0; i < 30; i++) {
        const next = await new Promise<number>(resolve => requestAnimationFrame(resolve));
        intervals.push(next - previous);
        previous = next;
      }
      const ordered = intervals.sort((a, b) => a - b);
      return { meanMs: intervals.reduce((sum, dt) => sum + dt, 0) / intervals.length,
        p95Ms: ordered[Math.floor(0.95 * ordered.length)],
        warm: element.querySelector("[data-graph-layer]")!.hasAttribute("data-simulating") };
    });
    expect(dragFrames.warm).toBe(true);
    expect(dragFrames.meanMs).toBeLessThan(34);
    await page.mouse.up();
    await settled();
    const settledPositions = await positions();
    await page.waitForTimeout(500);
    expect(await positions()).toEqual(settledPositions);
    console.log("LIVE_DRAG", JSON.stringify({ neighborDuringDrag, boundaryErrors, dragFrames, references: tree.references.length, roots: tree.nodes.filter((node: { parent_node_id?: string }) => !node.parent_node_id).length }));
    const dragMs = Date.now() - start;
    const cdp = process.env.PROJECT_TREE_TRACE === "1" ? await page.context().newCDPSession(page) : undefined;
    const reports: unknown[] = [];
    const tracingDone = cdp && new Promise<void>(resolve => cdp.once("Tracing.tracingComplete", () => resolve()));
    if (cdp) {
      cdp.on("Tracing.dataCollected", ({ value }) => reports.push(...value));
      await cdp.send("Tracing.start", { categories: "devtools.timeline,cc,blink.user_timing,blink" });
    }
    const frames = await measureZoom("reset");
    if (cdp) {
      await cdp.send("Tracing.end");
      await tracingDone;
      writeFileSync(test.info().outputPath("real-chrome-trace.json"), JSON.stringify({ traceEvents: reports }));
      await cdp.detach();
    }
    console.log(JSON.stringify({ nodes: tree.nodes.length, overlaps, dragMs, zoomFps: frames.fps, changes: frames.changes }));
    await expect(graph.locator("[data-graph-layer]")).not.toHaveAttribute("data-zooming", "");
    expect(frames.frontPaused).toBe(true);
    expect(frames.changes).toBeGreaterThan(100);
    expect(defaultFrames.changes).toBeGreaterThan(100);
    expect(tunedFrames.changes).toBeGreaterThan(100);
    expect(defaultFrames.fps).toBeGreaterThanOrEqual(50);
    expect(tunedFrames.fps).toBeGreaterThanOrEqual(50);
    expect(frames.fps).toBeGreaterThanOrEqual(50);
  } finally {
    await api.authedFetch(`/api/projects/${id}`, { method: "DELETE" });
  }
});
