import { writeFileSync } from "node:fs";
import { expect, test, type Locator } from "@playwright/test";
import { TestApiClient } from "./fixtures";

function graphTransform(layer: Locator) {
  return layer.evaluate((element) => {
    const m = new DOMMatrixReadOnly(getComputedStyle(element).transform);
    return { x: m.e, y: m.f, zoom: m.a };
  });
}

test("Projects opens the live proposition tree with circular nodes", async ({ page, browser }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`project-tree-${runId}@multica.ai`, "Tree E2E");
  const workspace = await api.ensureWorkspace("Tree E2E Workspace", `tree-e2e-${runId}`);
  await api.markUserOnboarded();
  const title = "Chronological tree fixture";
  const projectResponse = await api.authedFetch("/api/projects", {
    method: "POST",
    body: JSON.stringify({ title, mode: "research" }),
  });
  expect(projectResponse.status).toBe(201);
  const { id } = await projectResponse.json() as { id: string };
  const projectPath = `/api/projects/${id}`;

  const createNode = async (index: number, parent?: string) => {
    const res = await api.authedFetch(parent ? `${projectPath}/nodes/${parent}/branches` : `${projectPath}/nodes`, {
      method: "POST",
      body: JSON.stringify({
        title: `Proposition ${index}`,
        relation_type: parent ? (index % 2 === 0 ? "AND" : "OR") : "ROOT",
      }),
    });
    expect(res.status).toBe(201);
    return (await res.json() as { node: { id: string } }).node.id;
  };

  try {
    const nodes: string[] = [];
    for (let index = 0; index < 100; index++) {
      nodes.push(await createNode(index, nodes[Math.floor((index - 1) / 3)]));
    }

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects`);
    await page.getByRole("button", { name: title, exact: true }).first().click();

    await expect(page.getByRole("tab", { name: "Tree" })).toHaveAttribute("aria-selected", "true", { timeout: 90_000 });
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const layer = graph.locator("[data-graph-layer]");
    const cards = graph.locator("[data-proposition-id]");
    const node = (index: number) => graph.locator(`[data-proposition-id="${nodes[index]}"]`);
    await expect(cards).toHaveCount(100);
    const waitForSettledGraph = async () => {
      await expect(layer).not.toHaveAttribute("data-simulating", "", { timeout: 30_000 });
      await expect.poll(() => cards.evaluateAll(elements => elements.every(element => !element.parentElement!.style.transform))).toBe(true);
    };
    await waitForSettledGraph();
    await expect(layer.locator(":scope > svg > path[data-edge-source]")).toHaveCount(99);
    const coordinates = await cards.evaluateAll((elements) => elements.map((element) => {
      const card = element as HTMLElement;
      return { x: card.parentElement!.offsetLeft, y: card.parentElement!.offsetTop, width: card.offsetWidth, height: card.offsetHeight };
    }));
    for (const [index, a] of coordinates.entries()) {
      for (const b of coordinates.slice(index + 1)) {
        expect(Math.hypot(a.x + a.width / 2 - b.x - b.width / 2, a.y + a.height / 2 - b.y - b.height / 2)).toBeGreaterThanOrEqual((a.width + b.width) / 2 - 1);
      }
    }
    expect(coordinates.some(({ x }, index) => index > 0 && x < coordinates[Math.floor((index - 1) / 3)]!.x)).toBe(true);
    await expect(layer.locator(":scope > svg > path[marker-end]")).toHaveCount(99);
    expect((await graphTransform(layer)).zoom).toBeGreaterThan(0);
    await expect(cards.first()).toBeInViewport({ ratio: 0.99 });
    await graph.screenshot({ path: test.info().outputPath("default-tree.png") });
    await expect(cards.last()).toHaveAttribute("data-proposition-id", nodes[99]!);

    const reset = graph.getByRole("button", { name: "Reset layout" });
    const fit = graph.getByRole("button", { name: "Fit tree to view" });
    await fit.click();
    const fitted = await graphTransform(layer);
    const box = (await graph.boundingBox())!;
    const firstCardBox = (await cards.first().boundingBox())!;
    const lastCardBox = (await cards.last().boundingBox())!;
    expect(firstCardBox.x).toBeGreaterThanOrEqual(box.x);
    expect(lastCardBox.x + lastCardBox.width).toBeLessThanOrEqual(box.x + box.width);
    // Use a free canvas point so the wheel and pan gestures cannot land on
    // a card, floating panel or HUD as force-layout positions vary.
    const freePoint = () => graph.evaluate((element) => {
      const rect = element.getBoundingClientRect();
      for (const y of [0.45, 0.55, 0.35, 0.65]) {
        for (const x of [0.62, 0.45, 0.75, 0.25]) {
          const point = { x: Math.round(rect.left + rect.width * x), y: Math.round(rect.top + rect.height * y) };
          const hit = document.elementFromPoint(point.x, point.y);
          if (hit === element || hit?.matches("[data-tree-gesture-surface]")) return point;
        }
      }
      throw new Error("No unobstructed canvas point found");
    });
    const target = await freePoint();
    const point = { x: target.x - box.x, y: target.y - box.y };
    await page.mouse.move(target.x, target.y);
    await page.mouse.wheel(0, -180);
    await expect.poll(async () => (await graphTransform(layer)).zoom).toBeGreaterThan(fitted.zoom);
    const zoomed = await graphTransform(layer);
    await expect(graph.getByText(`${Math.round(zoomed.zoom * 100)}%`, { exact: true })).toBeVisible();
    const anchoredX = zoomed.x + (point.x - fitted.x) / fitted.zoom * zoomed.zoom;
    const anchoredY = zoomed.y + (point.y - fitted.y) / fitted.zoom * zoomed.zoom;
    expect(Math.abs(anchoredX - point.x)).toBeLessThan(0.5);
    expect(Math.abs(anchoredY - point.y)).toBeLessThan(0.5);

    const edge = graph.locator(`path[data-child-id="${nodes[1]}"]`);
    const initialEdge = await edge.getAttribute("d");
    await reset.click();
    await waitForSettledGraph();
    expect((await graphTransform(layer)).zoom).toBeGreaterThan(0);
    await fit.click();
    expect(await graphTransform(layer)).toEqual(fitted);
    expect(await edge.getAttribute("d")).toEqual(initialEdge);
    await expect(layer.locator(":scope > svg > path[marker-end]")).toHaveCount(99);
    const root = node(0);
    await root.click();
    await expect(root).toHaveAttribute("aria-pressed", "true");
    await expect.poll(async () => (await graphTransform(layer)).zoom).toBe(1);
    await expect(root).toHaveAccessibleName(/Proposition 0/);
    expect(await root.evaluate(el => {
      const size = el.getBoundingClientRect();
      return Math.abs(size.width - size.height) < 1 && parseFloat(getComputedStyle(el).borderRadius) >= el.offsetWidth / 2;
    })).toBe(true);
    const normalWidth = (await root.boundingBox())!.width;
    const out = graph.getByRole("button", { name: "Zoom out" });
    await out.click();
    await out.click();
    expect((await root.boundingBox())!.width).toBeCloseTo(normalWidth * 0.64, 1);
    const zoomIn = graph.getByRole("button", { name: "Zoom in" });
    await zoomIn.click();
    await zoomIn.click();
    expect((await root.boundingBox())!.width).toBeCloseTo(normalWidth, 1);

    if (process.env.PROJECT_TREE_BENCHMARK === "1") {
      // Compare active transform updates with the 50 fps requirement on the
      // host running acceptance. General CI runs the interaction assertions.
      const target = await freePoint();
      await page.mouse.move(target.x, target.y);
      await page.mouse.down();
      await page.mouse.move(target.x + 10, target.y);
      const frameRate = (kind: "pan" | "zoom") => graph.evaluate(async (element, { kind, target }) => {
        const layer = element.querySelector<HTMLElement>("[data-graph-layer]")!;
        performance.mark(`tree-${kind}-start`);
        const frames: number[] = [];
        let changes = 0;
        while (frames.length < 121) {
          const frame = await new Promise<number>((resolve) => requestAnimationFrame(resolve));
          const previous = layer.style.transform;
          const step = frames.length;
          const delta = step % 2 === 0 ? 12 : -12;
          element.dispatchEvent(kind === "pan"
            ? new PointerEvent("pointermove", { pointerId: 1, isPrimary: true, clientX: target.x + 10 + delta, clientY: target.y, bubbles: true })
            : new WheelEvent("wheel", { clientX: target.x, clientY: target.y, deltaY: delta, bubbles: true, cancelable: true }));
          if (layer.style.transform !== previous) changes++;
          frames.push(frame);
        }
        performance.mark(`tree-${kind}-end`);
        const elapsed = frames.at(-1)! - frames[0]!;
        const intervals = frames.slice(1).map((time, i) => time - frames[i]!);
        const sorted = [...intervals].sort((a, b) => a - b);
        return { fps: 120_000 / elapsed, changes, meanMs: elapsed / 120,
          p95Ms: sorted[Math.ceil(sorted.length * 0.95) - 1], maxMs: sorted.at(-1) };
      }, { kind, target });

      const cdp = process.env.PROJECT_TREE_TRACE === "1" ? await page.context().newCDPSession(page) : undefined;
      const reports: unknown[] = [];
      const tracingDone = cdp && new Promise<void>(resolve => cdp.once("Tracing.tracingComplete", () => resolve()));
      if (cdp) {
        cdp.on("Tracing.dataCollected", ({ value }) => reports.push(...value));
        await cdp.send("Tracing.start", {
          categories: "devtools.timeline,cc,blink.user_timing,blink,disabled-by-default-devtools.timeline.frame",
        });
      }
      const pan = await frameRate("pan");
      await page.mouse.up();
      const zoom = await frameRate("zoom");
      if (cdp) {
        await cdp.send("Tracing.end");
        await tracingDone;
        writeFileSync(test.info().outputPath("chrome-trace.json"), JSON.stringify({ traceEvents: reports }));
        await cdp.detach();
      }
      console.log("FRAME_METRICS", JSON.stringify({ pan, zoom }));
      console.log(`Chromium ${browser.version()}, 1440x900, 100 cards / 99 edges: pan ${pan.fps.toFixed(2)} fps, zoom ${zoom.fps.toFixed(2)} fps`);
      expect(pan.changes).toBe(121);
      expect(zoom.changes).toBe(121);
      expect(pan.fps).toBeGreaterThanOrEqual(50);
      expect(zoom.fps).toBeGreaterThanOrEqual(50);
    }

    // Change the live tree after opening the project to verify WS invalidation
    // and gate pruning. Node 1 is one OR route of the root: refuting it leaves
    // the root open through its other routes but prunes node 1's open subtree,
    // which must grey out on the canvas without a reload.
    const status = await api.authedFetch(`${projectPath}/nodes/${nodes[1]}/status`, {
      method: "PATCH",
      body: JSON.stringify({ status: "refuted", prune_open: true }),
    });
    expect(status.ok).toBe(true);
    await expect(node(1)).toHaveAttribute("data-status", "refuted");
    for (const pruned of [4, 5, 6, 13]) {
      await expect(node(pruned)).toHaveAttribute("data-status", "pruned");
      await expect(node(pruned)).toHaveClass(/bg-muted/);
    }
    await expect(node(0)).toHaveAttribute("data-status", "pending");
    await expect(node(2)).toHaveAttribute("data-status", "pending");
    await expect(node(2)).toHaveCSS("opacity", "1");
    const collapse = graph.getByRole("button", { name: "Collapse converged branches", exact: true });
    await collapse.click();
    await expect(collapse).toHaveAttribute("aria-pressed", "true");
    await expect(node(1)).toHaveCount(1);
    await expect(node(4)).toHaveCount(0);
    await expect(node(7)).toHaveCount(1);
    await collapse.click();
    await expect(cards).toHaveCount(100);

    await page.getByRole("tab", { name: "Home" }).click();
    await expect(graph).toHaveCount(0);
    await page.getByRole("tab", { name: "Tree" }).click();
    await expect(cards).toHaveCount(100);
  } finally {
    await api.authedFetch(projectPath, { method: "DELETE" });
  }
});

test("Tree conversations keep pending sends and history in their original scope", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`tree-conversations-${runId}@multica.ai`, "Tree Conversations E2E");
  const workspace = await api.ensureWorkspace("Tree Conversations", `tree-conversations-${runId}`);
  await api.markUserOnboarded();
  const title = "Scoped conversation fixture";
  const projectResponse = await api.authedFetch("/api/projects", {
    method: "POST",
    body: JSON.stringify({ title, mode: "research" }),
  });
  expect(projectResponse.status).toBe(201);
  const { id } = await projectResponse.json() as { id: string };
  const projectPath = `/api/projects/${id}`;

  async function createNode(nodeTitle: string, parentId?: string) {
    const response = await api.authedFetch(parentId ? `${projectPath}/nodes/${parentId}/branches` : `${projectPath}/nodes`, {
      method: "POST",
      body: JSON.stringify({ title: nodeTitle, relation_type: parentId ? "AND" : "ROOT" }),
    });
    expect(response.status).toBe(201);
    return (await response.json() as { node: { id: string } }).node.id;
  }

  async function capture(name: string) {
    if (process.env.PROJECT_TREE_CAPTURE === "1") {
      const workbench = page.getByRole("region", { name: "Proposition tree" }).locator("..");
      await workbench.screenshot({ path: testInfo.outputPath(`${name}.png`) });
    }
  }

  let releaseFirstSend!: () => void;
  const holdFirstSend = new Promise<void>((resolve) => { releaseFirstSend = resolve; });
  try {
    const root = await createNode("Project goal");
    const first = await createNode("Check boundary conditions", root);
    const second = await createNode("Verify limiting case", root);

    const globalInstruction = "Prioritize reproducible results";
    const firstInstruction = "Check the left boundary first";
    const secondInstruction = "Check the zero-noise limit";
    const secondUpdate = "The limiting case matches the reference";
    const requests: { message_id: string; node_id?: string; content: string }[] = [];
    let failSecondSend = true;
    await page.route(`**${projectPath}/steer`, async (route) => {
      if (route.request().method() !== "POST") {
        await route.continue();
        return;
      }
      const body = route.request().postDataJSON() as typeof requests[number];
      requests.push(body);
      if (body.content === firstInstruction) await holdFirstSend;
      if (body.content === secondInstruction && failSecondSend) {
        failSecondSend = false;
        await route.fulfill({ status: 503, json: { error: "Fixture send failure" } });
        return;
      }
      await route.continue();
    });

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects`);
    await page.getByRole("button", { name: title, exact: true }).first().click();

    const graph = page.getByRole("region", { name: "Proposition tree" });
    const history = page.getByRole("log");
    const composer = page.getByRole("textbox", { name: /^Target:/ });
    const firstCard = graph.getByRole("button", { name: /^Check boundary conditions/ });
    const secondCard = graph.getByRole("button", { name: /^Verify limiting case/ });
    const mainTarget = "Target: Main Agent · Global steer";
    const send = page.getByRole("button", { name: "Send instruction" });

    await expect(page.getByRole("tab", { name: "Tree" })).toHaveAttribute("aria-selected", "true", { timeout: 90_000 });
    await expect(page.getByRole("heading", { name: "Main Agent" })).toBeVisible();
    await expect(composer).toHaveAccessibleName(mainTarget);
    await expect(history.getByText("Project progress and global instructions will appear here.")).toBeVisible();
    await capture("main-agent-default");
    await composer.fill(globalInstruction);

    await firstCard.click();
    await expect(page.getByRole("tab", { name: "Node conversation" })).toHaveAttribute("aria-selected", "true");
    await expect(composer).toHaveAccessibleName("Target: Check boundary conditions · Node steer");
    await expect(composer).toBeEmpty();
    await composer.fill("**Preview me**");
    await page.getByRole("button", { name: "Preview", exact: true }).click();
    await expect(page.locator("form strong").filter({ hasText: "Preview me" })).toBeVisible();
    await page.getByRole("button", { name: "Edit", exact: true }).click();
    await expect(composer).toHaveValue("**Preview me**");
    await composer.fill(firstInstruction);
    await send.click({ timeout: 10_000 });
    await expect(history.getByText("Sending…")).toBeVisible();
    await expect.poll(() => requests).toEqual([
      { message_id: expect.any(String), node_id: first, content: firstInstruction },
    ]);
    await capture("first-node-pending");
    const nextDraft = "Draft a follow-up for the first node";
    await composer.fill(nextDraft);
    await page.getByRole("tab", { name: "Overview & scheduling" }).click();
    await expect(page.getByRole("tabpanel", { name: "Overview & scheduling" })).toContainText("Pending");
    await expect(composer).toBeHidden();
    await expect(history).toHaveCount(0);
    await page.getByLabel("Node inspector").getByRole("tab", { name: "Consensus", exact: true }).click();
    await expect(page.getByRole("tabpanel", { name: "Consensus" })).toBeVisible();
    await page.getByRole("tab", { name: "Logs" }).click();
    await expect(page.getByRole("tabpanel", { name: "Logs" })).toContainText("no recorded run replies or syncs");
    await page.getByRole("tab", { name: "Node conversation" }).click();
    await expect(history.getByText("Sending…")).toBeVisible();
    await expect(composer).toHaveValue(nextDraft);
    await page.getByRole("tab", { name: "Logs" }).click();

    await secondCard.click();
    await expect(page.getByRole("tab", { name: "Node conversation" })).toHaveAttribute("aria-selected", "true");
    await expect(history.getByText(firstInstruction)).toHaveCount(0);
    await expect(composer).toHaveAccessibleName("Target: Verify limiting case · Node steer");
    await composer.fill(secondInstruction);
    await send.click({ timeout: 10_000 });
    await expect(history.getByRole("alert")).toContainText("Fixture send failure");
    await history.getByRole("button", { name: "Retry" }).click();
    await expect(history.getByText(secondInstruction)).toHaveCount(1);
    await expect(history.getByText("Sending…")).toHaveCount(0);

    // An independent API request posts while this scope is open. The live history should
    // refresh through node.message.created, without navigation or a reload.
    const incoming = await api.authedFetch(`${projectPath}/steer`, {
      method: "POST",
      body: JSON.stringify({ node_id: second, content: secondUpdate }),
    });
    expect(incoming.status).toBe(201);
    await expect(history.getByText(secondUpdate)).toBeVisible();
    await capture("second-node");

    await composer.press("Escape");
    await expect(composer).toHaveAccessibleName(mainTarget);
    await expect(composer).toBeFocused();
    await expect(composer).toHaveValue(globalInstruction);
    await expect(secondCard).toHaveAttribute("aria-pressed", "false");
    await expect(history.getByText(secondInstruction)).toHaveCount(0);
    await send.click({ timeout: 10_000 });
    await expect(history.getByText(globalInstruction)).toBeVisible();
    await expect(page.getByText("Message saved. Assign a project manager to receive replies.", { exact: true })).toBeVisible();
    await expect(history.getByText("Sending…")).toHaveCount(0);
    await capture("main-agent-after-escape");

    const firstAcknowledged = page.waitForResponse((response) =>
      response.url().endsWith(`${projectPath}/steer`) &&
      response.request().postDataJSON()?.content === firstInstruction && response.status() === 201,
    );
    releaseFirstSend();
    await firstAcknowledged;
    await expect(composer).toHaveAccessibleName(mainTarget);
    await expect(history.getByText(firstInstruction)).toHaveCount(0);
    await firstCard.click();
    await expect(composer).toHaveValue(nextDraft);
    await expect(history.getByText(firstInstruction)).toBeVisible();
    await expect(history.getByText("Sending…")).toHaveCount(0);
    await expect(history.getByText(firstInstruction)).toHaveCount(1);
    await expect(history.getByText(globalInstruction)).toHaveCount(0);
    await expect(history.getByText(secondInstruction)).toHaveCount(0);

    expect(requests).toEqual([
      { message_id: expect.any(String), node_id: first, content: firstInstruction },
      { message_id: expect.any(String), node_id: second, content: secondInstruction },
      { message_id: requests[1]?.message_id, node_id: second, content: secondInstruction },
      { message_id: expect.any(String), content: globalInstruction },
    ]);
    for (const [nodeId, expected] of [
      [null, [globalInstruction]],
      [first, [firstInstruction]],
      [second, [secondInstruction, secondUpdate]],
    ] as const) {
      const response = await api.authedFetch(`${projectPath}/messages${nodeId ? `?node_id=${nodeId}` : ""}`);
      expect(response.status).toBe(200);
      const rows = await response.json() as { node_id: string | null; content: string }[];
      expect(rows.map((row) => [row.node_id, row.content])).toEqual(expected.map((content) => [nodeId, content]));
    }
  } finally {
    releaseFirstSend();
    await api.authedFetch(projectPath, { method: "DELETE" });
  }
});

test("Tree renders shared replies, edits Markdown and persists all four branch relationships", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`tree-inspector-${runId}@multica.ai`, "Tree Inspector E2E");
  const workspace = await api.ensureWorkspace("Tree Inspector", `tree-inspector-${runId}`);
  await api.markUserOnboarded();
  const projectTitle = "Inspector acceptance fixture";
  const createProject = await api.authedFetch("/api/projects", {
    method: "POST",
    body: JSON.stringify({ title: projectTitle, mode: "research" }),
  });
  expect(createProject.status).toBe(201);
  const { id: projectId } = await createProject.json() as { id: string };
  const projectPath = `/api/projects/${projectId}`;

  try {
    const createRoot = await api.authedFetch(`${projectPath}/nodes`, {
      method: "POST",
      body: JSON.stringify({ title: "Parent claim" }),
    });
    expect(createRoot.status).toBe(201);
    const { node: { id: parent } } = await createRoot.json() as { node: { id: string } };
    const seedBranch = await api.authedFetch(`${projectPath}/nodes/${parent}/branches`, {
      method: "POST",
      body: JSON.stringify({ title: "Boundary result", relation_type: "AND" }),
    });
    expect(seedBranch.status).toBe(201);
    const { node: { id: source } } = await seedBranch.json() as { node: { id: string } };
    const result = "All three boundary cases satisfy the estimate.";
    await api.seedPropositionReply(projectId, source, result, true);
    await api.seedPropositionReply(projectId, source, "**Node only**");
    await api.seedProjectManager(projectId);
    const previousInstruction = "Record the assumptions before starting.";
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    const openProject = async () => {
      await page.getByRole("button", { name: projectTitle, exact: true }).first().click();
      await expect(page.getByRole("tab", { name: "Tree" })).toHaveAttribute("aria-selected", "true", { timeout: 90_000 });
    };
    await page.goto(`/${workspace.slug}/projects`);
    await openProject();

    const graph = page.getByRole("region", { name: "Proposition tree" });
    const history = page.getByRole("log");
    const manager = page.getByRole("region", { name: "Main Agent", exact: true });
    const managerDraft = "Review this result against the source data.";
    await expect(manager).toBeVisible();
    await expect(manager).toHaveCount(1);
    const { manager_issue_id: managerIssue } = await (await api.authedFetch(projectPath)).json();
    const managerComposer = manager.getByTestId("issue-comment-composer");
    async function sendManagerComment(message: string) {
      const shell = managerComposer.getByTestId("comment-composer-shell");
      if (await shell.isVisible()) await shell.click();
      await managerComposer.locator(".ProseMirror[contenteditable=true]").fill(message);
      const posted = page.waitForResponse(response =>
        response.url().endsWith(`/api/issues/${managerIssue}/comments`) && response.request().method() === "POST");
      await managerComposer.getByRole("button", { name: "Send", exact: true }).click();
      expect((await posted).status()).toBe(201);
      await expect(manager.getByRole("log").getByText(message, { exact: true })).toBeVisible();
    }
    await sendManagerComment(previousInstruction);
    await expect.poll(async () => {
      const response = await api.authedFetch(`/api/issues/${managerIssue}/task-runs`);
      return (await response.json()).length;
    }).toBeGreaterThan(0);
    await sendManagerComment("Which step comes next?");
    await sendManagerComment(managerDraft);
    expect((await manager.boundingBox())!.x).toBeGreaterThanOrEqual((await graph.boundingBox())!.x + (await graph.boundingBox())!.width - 1);
    await expect(history.getByText(previousInstruction)).toBeVisible();
    await graph.locator(`[data-proposition-id="${source}"]`).click();
    await expect(manager).toHaveCount(0);
    await expect(history.locator("strong")).toHaveText("Node only");
    await expect(page).toHaveURL(new RegExp(`node=${source}`));
    if (process.env.PROJECT_TREE_CAPTURE === "1") await page.screenshot({ path: testInfo.outputPath("manager.png") });
    await expect(history.getByRole("button", { name: /Sync result/ })).toHaveCount(0);
    await expect(history.getByText("Synced to Main Agent")).toBeVisible();
    await page.getByRole("tab", { name: "Logs" }).click();
    await expect(page.getByRole("tabpanel", { name: "Logs" })).toContainText(result);
    const overview = page.getByRole("tabpanel", { name: "Overview & scheduling" });
    const openOverview = () => page.getByRole("tab", { name: "Overview & scheduling" }).click();
    await openOverview();
    await overview.getByRole("button", { name: "Edit", exact: true }).click();
    await overview.getByRole("textbox").fill("## Evidence\n\n**Verified**");
    await overview.getByRole("button", { name: "Preview" }).click();
    await expect(overview.getByRole("heading", { name: "Evidence" })).toBeVisible();
    await overview.getByRole("button", { name: "Save" }).click();
    await expect(overview.getByRole("button", { name: "Cancel" })).toHaveCount(0);
    await page.reload();
    await expect(page.getByRole("region", { name: "Boundary result", exact: true })).toBeVisible({ timeout: 30_000 });
    await openOverview();
    await expect(overview.locator("strong")).toHaveText("Verified");
    if (process.env.PROJECT_TREE_CAPTURE === "1") await page.screenshot({ path: testInfo.outputPath("overview.png") });
    await page.setViewportSize({ width: 960, height: 800 });
    await page.getByRole("button", { name: "Main Agent", exact: true }).click();
    await expect(manager).toBeVisible();
    await expect(manager.getByRole("log").getByText(managerDraft, { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Node conversation", exact: true }).click();
    await openOverview();
    await expect(overview.locator("strong")).toHaveText("Verified");
    await page.setViewportSize({ width: 1440, height: 900 });
    await overview.getByRole("button", { name: "Edit", exact: true }).click();
    await overview.getByRole("textbox").fill("Discard this");
    await overview.getByRole("button", { name: "Cancel" }).click();
    await expect(overview.locator("strong")).toHaveText("Verified");
    await page.getByRole("button", { name: "Back to Main Agent" }).click();
    await expect(history.getByText(result)).toHaveCount(1);
    await expect(history.getByText("Synced from Boundary result")).toBeVisible();
    await expect(history.getByText("Node only")).toHaveCount(0);
    await graph.getByRole("button", { name: "Reset layout" }).click();

    const branches: { id: string; title: string; relation: string; gate: string }[] = [];
    const parentCard = graph.locator(`[data-proposition-id="${parent}"]`);
    const dialog = page.getByRole("dialog", { name: "Add branch" });
    for (const relation of ["AND", "OR", "SUBSET", "REFUTATION"]) {
      if (relation === "AND") {
        await parentCard.hover();
        await graph.getByRole("button", { name: "Add branch to Parent claim" }).click();
      } else {
        if (relation === "OR") {
          await parentCard.click();
          // A local selection renders before the route transition completes.
          await expect.poll(() => new URL(page.url()).searchParams.get("node"), { timeout: 30_000 }).toBe(parent);
        }
        await page.getByRole("button", { name: "Branch", exact: true }).click();
      }
      await expect(dialog).toContainText("Parent: Parent claim");
      const title = `${relation} derived branch`;
      await dialog.getByRole("textbox", { name: "Branch title" }).fill(title);
      await dialog.getByRole("radio", { name: new RegExp(`^${relation}`) }).check();
      await dialog.getByRole("textbox", { name: "Constraints (optional)" }).fill(`Constraints for ${relation}`);
      const branchResponse = page.waitForResponse((response) =>
        response.url().endsWith(`${projectPath}/nodes/${parent}/branches`) && response.status() === 201,
      );
      await dialog.getByRole("button", { name: "Create branch" }).click();
      const saved = await (await branchResponse).json();
      expect(saved.node).toMatchObject({ title, parent_node_id: parent, relation_type: relation, gate_id: saved.gate.id });
      expect(saved.gate).toMatchObject({ gate_type: relation, parent_node_id: parent });
      await expect(dialog).toHaveCount(0);
      await expect(graph.locator(`[data-proposition-id="${saved.node.id}"]`)).toHaveAccessibleName(new RegExp(title));
      branches.push({ id: saved.node.id, title, relation, gate: saved.gate.id });
    }

    const treeResponse = await api.authedFetch(`${projectPath}/tree`);
    expect(treeResponse.status).toBe(200);
    const tree = await treeResponse.json();
    await page.reload();
    await expect(page.getByRole("tab", { name: "Tree" })).toHaveAttribute("aria-selected", "true");
    for (const branch of branches) {
      expect(tree.nodes).toContainEqual(expect.objectContaining({
        id: branch.id, title: branch.title, parent_node_id: parent, gate_id: branch.gate,
        relation_type: branch.relation, summary: `Constraints for ${branch.relation}`,
      }));
      expect(tree.gates).toContainEqual(expect.objectContaining({
        id: branch.gate, parent_node_id: parent, gate_type: branch.relation,
      }));
      const card = graph.locator(`[data-proposition-id="${branch.id}"]`);
      await expect(card).toHaveAccessibleName(new RegExp(branch.title));
      await expect(card).toHaveAccessibleName(new RegExp(branch.relation));
      await expect(graph.locator(`path[data-parent-id="${parent}"][data-child-id="${branch.id}"]`)).toHaveCount(1);
    }
    await expect(page.getByRole("region", { name: "Parent claim", exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Back to Main Agent" }).click();
    await expect(manager).toBeVisible();
    await expect(history.getByText(result)).toBeVisible();
  } finally {
    await api.authedFetch(projectPath, { method: "DELETE" });
  }
});

test("Research reports retain evidence and pane sizes across reload", async ({page},testInfo)=>{
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const run = Date.now().toString(36);
  await api.login(`reports-${run}@multica.ai`, "Reports");
  const workspace = await api.ensureWorkspace("Reports", `reports-${run}`);
  await api.markUserOnboarded();
  const project = await (await api.authedFetch("/api/projects", {
    method:"POST", body: JSON.stringify({title:"Reports fixture",mode:"research"}),
  })).json();
  const path = "/api/projects/"+project.id;
  try {
    const root = await (await api.authedFetch(path+"/nodes", {
      method:"POST",body:JSON.stringify({title:"Boundary estimate",summary:"Assume **compactness**."}),
    })).json();
    await api.seedProjectManager(project.id);
    await page.addInitScript(token=>{
      if(token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen","false");
    },api.getToken());
    await page.setViewportSize({width:1600,height:960});
    await page.goto(`/${workspace.slug}/projects/${project.id}?view=tree`);
    const graph=page.getByRole("region",{name:"Proposition tree"});
    await expect(graph).toBeVisible({timeout:60000});
    const width = async (panel:Locator) => (await panel.boundingBox())!.width;
    const manager=page.getByRole("region",{name:"Main Agent",exact:true});
    const drag=async(name:string,dx:number)=>{
      const handle=page.getByRole("separator",{name,exact:true});
      const box=(await handle.boundingBox())!;
      await page.mouse.move(box.x,box.y+box.height/2);
      await page.mouse.down();
      await page.mouse.move(box.x+dx,box.y+box.height/2,{steps:8});
      await page.mouse.up();
    };
    const original=await width(graph);
    expect(original / (original + await width(manager))).toBeCloseTo(0.4, 1);
    await drag("Resize canvas",80);
    await expect.poll(()=>width(graph)).toBeGreaterThan(original+50);
    const resized=await width(graph);
    const managerSize=await width(manager);
    expect(managerSize).toBeGreaterThan(0);
    if (process.env.PROJECT_TREE_CAPTURE) await page.screenshot({path:testInfo.outputPath("resized.png")});
    await page.reload();
    await expect(graph).toBeVisible({timeout:30000});
    await expect.poll(async()=>Math.abs(await width(graph)-resized)).toBeLessThan(3);
    await expect.poll(async()=>Math.abs(await width(manager)-managerSize)).toBeLessThan(3);
    await page.getByRole("tab",{name:"Reports",exact:true}).click();
    const cadence=page.getByRole("combobox",{name:"Status report schedule"});
    await cadence.selectOption("24");
    await expect(page.getByText(/Next report/)).toBeVisible();
    const generate=page.getByRole("button",{name:"Generate status report"});
    await generate.click();
    await expect(page.getByRole("button",{name:/Status S1/})).toBeVisible();
    await api.authedFetch(path+"/nodes/"+root.node.id+"/summary",{method:"PATCH",body:JSON.stringify({summary_base:"Assume **compactness**.",summary:"Use **continuity**."})});
    await generate.click();
    await page.getByText("Changes since the previous version").click();
    await expect(page.locator("details")).toContainText("Boundary estimate");
    await page.getByRole("button",{name:/Status S1/}).click();
    await expect(page.locator("article strong").first()).toHaveText("compactness");
    const verdict=await api.authedFetch(path+"/nodes/"+root.node.id+"/status",{method:"PATCH",body:JSON.stringify({status:"proved", evidence:"**Bound proved** by comparison."})});
    expect(verdict.status).toBe(200);
    await expect(page).toHaveURL(/view=reports/);
    await page.reload();
    await expect(page.getByRole("button",{name:/Latest final v1/})).toBeVisible({timeout:30000});
    await expect(page.locator("article")).toContainText("Bound proved");
    await expect(cadence).toHaveCount(0);
    await page.getByRole("button",{name:"Generate final report"}).click();
    await expect(page.getByRole("button",{name:/Latest final v2/})).toBeVisible();
    if(process.env.PROJECT_TREE_CAPTURE) await page.screenshot({path:testInfo.outputPath("reports.png")});
    const download=page.waitForEvent("download");
    await page.getByRole("button",{name:"Download Markdown"}).click();
    const file=await download;
    expect(file.suggestedFilename()).toBe("final-2.md");
    expect(await file.failure()).toBeNull();
  } finally {
    await api.authedFetch(path,{method:"DELETE"});
  }
});

test("creates and locates two independent roots in a Research project", async ({ page }) => {
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  await api.login(`research-roots-${runId}@multica.ai`, "Research Roots E2E");
  const workspace = await api.ensureWorkspace("Research Roots E2E", `research-roots-${runId}`);
  await api.markUserOnboarded();
  const title = "Independent propositions";
  const project = await api.authedFetch("/api/projects", {
    method: "POST",
    body: JSON.stringify({ title, mode: "research" }),
  });
  expect(project.status).toBe(201);
  const { id } = await project.json() as { id: string };
  const projectPath = `/api/projects/${id}`;
  try {
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects`);
    await page.getByRole("button", { name: title, exact: true }).first().click();
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const readRoots = async () => {
      const response = await api.authedFetch(`${projectPath}/tree`);
      expect(response.ok).toBeTruthy();
      const { nodes } = await response.json() as {
        nodes: { id: string; title: string; parent_node_id: string | null; relation_type: string }[];
      };
      return nodes.filter((node) => !node.parent_node_id);
    };
    const [placeholder] = await readRoots();

    for (const root of ["First proposition", "Second proposition"]) {
      await page.getByRole("button", { name: "Add root", exact: true }).click();
      const dialog = page.getByRole("dialog", { name: "Add root" });
      await dialog.getByLabel("Root title").fill(root);
      await dialog.getByRole("button", { name: "Add root" }).click();
      await expect(dialog).toBeHidden();
      const card = graph.getByRole("button", { name: new RegExp(`^${root} ·`) });
      await expect(card).toHaveAttribute("aria-pressed", "true");
    }

    const roots = await readRoots();
    expect(roots).toHaveLength(2);
    expect(roots).toEqual(expect.arrayContaining([
      expect.objectContaining({ id: placeholder!.id, title: "First proposition", relation_type: "ROOT" }),
      expect.objectContaining({ title: "Second proposition", relation_type: "ROOT" }),
    ]));
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    const first = graph.locator(`[data-proposition-id="${placeholder!.id}"]`);
    await first.click();
    await expect(first).toHaveAttribute("aria-pressed", "true");
  } finally {
    await api.authedFetch(projectPath, { method: "DELETE" });
  }
});
