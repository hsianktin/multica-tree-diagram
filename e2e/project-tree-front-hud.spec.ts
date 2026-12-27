import { expect, test, type Locator, type Page } from "@playwright/test";
import pg from "pg";
import { TestApiClient, treeDaemonHeaders } from "./fixtures";

// ISS-08: the Active Front progress HUD at the bottom of the proposition
// tree canvas (PRD REQ-202).
//
// Runs are launched through the production node-run launcher and driven
// through the daemon endpoints (claim, start, progress), so every Front
// change reaches the HUD as tree.front.updated. Expiry needs the server
// started with a short MULTICA_PROPOSITION_FRONT_WINDOW (FRONT_WINDOW_MS).
//
//   MULTICA_PROPOSITION_FRONT_WINDOW=12s <server>
//   E2E_FRONT_WINDOW_MS=12000 pnpm exec playwright test e2e/project-tree-front-hud.spec.ts

const DATABASE_URL = process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:15432/multica?sslmode=disable";
const FRONT_WINDOW_MS = Number(process.env.E2E_FRONT_WINDOW_MS ?? 40_000);
const FILLER = 24;

async function withDb<T>(fn: (client: pg.Client) => Promise<T>) {
  const client = new pg.Client(DATABASE_URL);
  await client.connect();
  try {
    return await fn(client);
  } finally {
    await client.end();
  }
}

interface TreeSnapshot {
  front_node_ids: string[] | null;
  stats: { total: number; live: number; proved: number; refuted: number; pruned: number; total_done: number; total_steps: number };
}

/** The layer transform as { x, y, zoom }. */
function layerTransform(graph: Locator) {
  return graph.locator("[data-graph-layer]").evaluate((element) => {
    const m = new DOMMatrixReadOnly(getComputedStyle(element).transform);
    return { x: m.e, y: m.f, zoom: m.a };
  });
}

/**
 * How far a card's centre is from the middle of the canvas left open above
 * the HUD, in screen pixels.
 */
async function offCentre(graph: Locator, card: Locator) {
  const region = (await graph.boundingBox())!;
  const hud = (await graph.locator("[data-front-hud]").boundingBox())!;
  const box = (await card.boundingBox())!;
  const reserved = region.y + region.height - hud.y + 12;
  const open = Math.max(region.height - reserved, region.height / 2);
  return {
    dx: Math.abs(box.x + box.width / 2 - (region.x + region.width / 2)),
    dy: Math.abs(box.y + box.height / 2 - (region.y + open / 2)),
  };
}

function isInside(box: { x: number; y: number; width: number; height: number }, region: { x: number; y: number; width: number; height: number }) {
  return box.x >= region.x && box.y >= region.y && box.x + box.width <= region.x + region.width && box.y + box.height <= region.y + region.height;
}

async function freeCanvasPoint(graph: Locator) {
  return graph.evaluate(element => {
    const rect = element.getBoundingClientRect();
    for (const y of [0.4, 0.5, 0.6]) for (const x of [0.7, 0.5, 0.3]) {
      const point = { x: Math.round(rect.left + rect.width * x), y: Math.round(rect.top + rect.height * y) };
      const hit = document.elementFromPoint(point.x, point.y);
      if (hit === element || hit?.matches("[data-tree-gesture-surface]")) return point;
    }
    throw new Error("No free canvas point");
  });
}

async function zoomAway(page: Page, graph: Locator, card: Locator) {
  const target = (await card.boundingBox())!;
  const point = await graph.evaluate((element, target) => {
    const rect = element.getBoundingClientRect();
    const points = [];
    for (const y of [0.2, 0.35, 0.5, 0.65]) for (const x of [0.1, 0.3, 0.5, 0.7, 0.9]) {
      const point = { x: Math.round(rect.left + rect.width * x), y: Math.round(rect.top + rect.height * y) };
      const hit = document.elementFromPoint(point.x, point.y);
      if (hit === element || hit?.matches("[data-tree-gesture-surface]")) points.push(point);
    }
    const distance = (point: { x: number; y: number }) =>
      Math.hypot(point.x - target.x - target.width / 2, point.y - target.y - target.height / 2);
    return points.sort((a, b) => distance(b) - distance(a))[0];
  }, target);
  if (!point) throw new Error("No free canvas point");
  await page.mouse.move(point.x, point.y);
  for (let step = 0; step < 6; step++) await page.mouse.wheel(0, -300);
}

/** Records the layer transform on every animation frame for `ms`, starting now. */
function recordFrames(page: Page, ms: number) {
  return page.evaluate((duration) => {
    const layer = document.querySelector<HTMLElement>("[data-graph-layer]")!;
    const frames: string[] = [];
    (window as unknown as { __hudFrames: Promise<string[]> }).__hudFrames = new Promise((resolve) => {
      const started = performance.now();
      const tick = (time: number) => {
        frames.push(layer.style.transform);
        if (time - started < duration) requestAnimationFrame(tick);
        else resolve(frames);
      };
      requestAnimationFrame(tick);
    });
  }, ms);
}

function recordedFrames(page: Page) {
  return page.evaluate(() => (window as unknown as { __hudFrames: Promise<string[]> }).__hudFrames);
}

test("the Front HUD tracks the tree and centres the Front node it opens", async ({ page }) => {
  test.setTimeout(300_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  const email = `tree-hud-${runId}@multica.ai`;
  await api.login(email, "HUD E2E");
  const workspace = await api.ensureWorkspace("HUD E2E Workspace", `hud-e2e-${runId}`);
  await api.markUserOnboarded();
  const created = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "HUD fixture", mode: "research" }) });
  expect(created.status).toBe(201);
  const projectId = (await created.json() as { id: string }).id;
  const base = `/api/projects/${projectId}`;

  const { runtimeId, agentId } = await withDb(async (db) => {
    const { rows: [user] } = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [email]);
    const { rows: [runtime] } = await db.query<{ id: string }>(`
      INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at, visibility, owner_id)
      VALUES ($1, NULL, 'HUD runtime', 'cloud', 'e2e_front_runtime', 'online', '', '{}'::jsonb, now(), 'private', $2)
      RETURNING id`, [workspace.id, user!.id]);
    const { rows: [agent] } = await db.query<{ id: string }>(`
      INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, visibility, permission_mode, max_concurrent_tasks, owner_id, runtime_id)
      VALUES ($1, 'HUD agent', '', 'cloud', '{}'::jsonb, 'private', 'private', 10, $2, $3)
      RETURNING id`, [workspace.id, user!.id, runtime!.id]);
    return { runtimeId: runtime!.id, agentId: agent!.id };
  });
  const backingIssue = (issueTitle: string) => withDb(async (db) => {
    const { rows: [issue] } = await db.query<{ id: string }>(`
      INSERT INTO issue (workspace_id, project_id, title, status, priority, creator_type, creator_id, position, assignee_type, assignee_id, number)
      SELECT $1, $2, $3, 'todo', 'none', 'member', u.id, 0, 'agent', $4,
             (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1)
      FROM "user" u WHERE u.email = $5
      RETURNING id`, [workspace.id, projectId, issueTitle, agentId, email]);
    return issue!.id;
  });

  const ids: Record<string, string> = {};
  const node = async (name: string, parent: string | null, relation: string, withIssue = false) => {
    const body: Record<string, string> = { title: name, relation_type: relation };
    if (withIssue) body.issue_id = await backingIssue(`Issue for ${name}`);
    const res = await api.authedFetch(parent ? `${base}/nodes/${ids[parent]}/branches` : `${base}/nodes`, {
      method: "POST",
      body: JSON.stringify(body),
    });
    expect(res.status, await res.clone().text()).toBe(201);
    ids[name] = (await res.json() as { node: { id: string } }).node.id;
  };

  // root ─AND─ Lemma A ─AND─ Case A1          (live)
  //                    ─AND─ Settled step     (proved; A still needs A1)
  //      ─AND─ Lemma B ─OR── Route B1         (live)
  //                    ─OR── Route B2         (proved later: prunes B1)
  //      ─OR── Idle survey ── 24 idle cases   (a deep chain, so the tree is tall)
  await node("Root theorem", null, "ROOT");
  await node("Lemma A", "Root theorem", "AND");
  await node("Case A1", "Lemma A", "AND", true);
  await node("Settled step", "Lemma A", "AND");
  await node("Lemma B", "Root theorem", "AND");
  await node("Route B1", "Lemma B", "OR", true);
  await node("Route B2", "Lemma B", "OR");
  await node("Idle survey", "Root theorem", "OR");
  for (let index = 0; index < FILLER; index++) {
    await node(`Idle case ${index + 1}`, index < 4 ? "Idle survey" : `Idle case ${index - 3}`, index % 2 ? "OR" : "SUBSET");
  }
  const settled = await api.authedFetch(`${base}/nodes/${ids["Settled step"]}/status`, {
    method: "PATCH",
    body: JSON.stringify({ status: "proved", prune_open: true }),
  });
  expect(settled.status, await settled.clone().text()).toBe(200);

  const daemon = async (path: string, body: unknown = {}) => {
    const res = await api.authedFetch(path, {
      method: "POST", headers: treeDaemonHeaders, body: JSON.stringify(body),
    });
    expect(res.ok, `${path}: ${res.status} ${await res.clone().text()}`).toBe(true);
    return res.json().catch(() => ({}));
  };
  const startRun = async (name: string) => {
    const res = await api.authedFetch(`${base}/nodes/${ids[name]}/runs`, { method: "POST", body: "{}" });
    expect(res.status, await res.clone().text()).toBe(201);
    const { task_id: taskId } = await res.json() as { task_id: string };
    const claimed = await daemon(`/api/daemon/runtimes/${runtimeId}/tasks/claim`) as { task?: { id: string } };
    expect(claimed.task?.id).toBe(taskId);
    await daemon(`/api/daemon/tasks/${taskId}/start`, { proposition_opening_input: true });
    return taskId;
  };
  const progress = (taskId: string, step: number, total: number) =>
    daemon(`/api/daemon/tasks/${taskId}/progress`, { summary: "working", step, total });
  const tree = async () => await (await api.authedFetch(`${base}/tree`)).json() as TreeSnapshot;

  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/${workspace.slug}/projects`);
  await page.getByRole("button", { name: "HUD fixture", exact: true }).first().click();
  const graph = page.getByRole("region", { name: "Proposition tree" });
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(8 + FILLER, { timeout: 90_000 });

  const hud = graph.getByRole("group", { name: "Active Front progress" });
  const markers = hud.locator("[data-front-marker]");
  const marker = (name: string) => hud.locator(`[data-front-marker="${ids[name]}"]`);
  const nextFront = hud.getByRole("button", { name: "Locate next Front" });
  const card = (name: string) => graph.locator(`[data-proposition-id="${ids[name]}"]`);
  const nameOf = (id: string | null) => Object.keys(ids).find((name) => ids[name] === id) ?? id;

  // The HUD agrees with GET /tree: summary, the four segments and the markers.
  const hudState = async () => ({
    summary: (await hud.locator("[data-front-hud-summary]").innerText()).trim(),
    segments: Object.fromEntries(await hud.locator("[data-hud-segment]").evaluateAll((elements) =>
      elements.map((element) => [element.getAttribute("data-hud-segment"), Number(element.getAttribute("data-count"))]))),
    markers: (await markers.evaluateAll((elements) => elements.map((element) => element.getAttribute("data-front-marker")))).map(nameOf),
  });
  const expectedHud = (server: TreeSnapshot) => {
    const { stats } = server;
    const front = server.front_node_ids ?? [];
    const closed = stats.pruned + stats.refuted;
    const segments: Record<string, number> = {
      proved: stats.proved, front: front.length, waiting: stats.total - stats.proved - closed - front.length, closed,
    };
    return {
      summary: `Progress ${stats.total_done}/${stats.total_steps} · ${front.length} active · ${stats.proved} proved · ${stats.pruned} pruned`,
      segments: Object.fromEntries(Object.entries(segments).filter(([, count]) => count > 0)),
      markers: front.map(nameOf),
    };
  };
  const expectHudMatchesApi = async (timeout = 10_000) => {
    let server = await tree();
    await expect.poll(async () => {
      server = await tree();
      return JSON.stringify(await hudState()) === JSON.stringify(expectedHud(server));
    }, { timeout }).toBe(true);
    return server;
  };

  // ── Empty Front: the HUD shows the tree, no markers, stepping disabled ──
  await expect(hud).toBeVisible();
  await expect(markers).toHaveCount(0);
  await expect(hud.locator("[data-front-hud-empty]")).toHaveText("No branch is advancing right now.");
  await expect(nextFront).toBeDisabled();
  const idle = await expectHudMatchesApi();
  expect(idle.stats).toMatchObject({ total: 8 + FILLER, proved: 1, pruned: 0 });
  expect(await hudState()).toMatchObject({ segments: { proved: 1, waiting: 8 + FILLER - 1 } });
  await graph.screenshot({ path: test.info().outputPath("hud-empty-light.png") });

  // ── Live Front: markers arrive over the project scope, in tree order ───
  const taskA1 = await startRun("Case A1");
  await progress(taskA1, 1, 10);
  const taskB1 = await startRun("Route B1");
  await progress(taskB1, 7, 10);
  const steps: Record<string, [string, number]> = { a1: [taskA1, 1], b1: [taskB1, 7] };
  let beating = true;
  const beats = new Set<Promise<unknown>>();
  const heartbeat = setInterval(() => {
    if (!beating) return;
    for (const [task, step] of Object.values(steps)) {
      const beat = progress(task, step, 10).catch(() => {});
      beats.add(beat);
      void beat.finally(() => beats.delete(beat));
    }
  }, Math.max(2_000, FRONT_WINDOW_MS / 5));
  const silence = async () => {
    beating = false;
    await Promise.all([...beats]);
  };

  await expect(markers).toHaveCount(2);
  const live = await expectHudMatchesApi();
  expect(live.front_node_ids).toEqual([ids["Case A1"], ids["Route B1"]]);
  expect(await hudState()).toMatchObject({ markers: ["Case A1", "Route B1"], segments: { proved: 1, front: 2 } });
  await expect(marker("Case A1")).toContainText("1.1");
  await expect(marker("Case A1")).toContainText("Case A1");
  await expect(marker("Case A1")).toContainText(/1\/10 steps · (just now|\dm ago)/);
  await expect(marker("Route B1")).toContainText("2.1");
  await expect(marker("Route B1")).toContainText(/7\/10 steps/);
  await expect(nextFront).toBeEnabled();
  // The Front segment carries the light sweep; the header dot pulses.
  await expect(hud.locator("[data-hud-segment=front] [data-front-shimmer]")).toHaveCount(1);
  expect(await hud.locator(".motion-safe\\:animate-ping").evaluate((element) => getComputedStyle(element).animationName)).toBe("ping");
  // The canvas label stays the only "Active Front (N)"; the HUD title is its own.
  await expect(graph.locator("[data-front-label]")).toHaveText("Active Front (2)");
  await expect(page.getByText(/Active Front \(\d+\)/)).toHaveCount(1);

  // The fitted tree sits above the HUD: no card is covered by it.
  await graph.getByRole("button", { name: "Fit tree to view" }).click();
  const hudBox = (await hud.boundingBox())!;
  const cardBottoms = await graph.locator("[data-proposition-id]").evaluateAll((elements) =>
    elements.map((element) => element.getBoundingClientRect().bottom));
  expect(Math.max(...cardBottoms)).toBeLessThanOrEqual(hudBox.y);
  await graph.screenshot({ path: test.info().outputPath("hud-live-light.png") });

  // ── Heartbeat: steps move in the marker and the summary ────────────────
  steps.a1 = [taskA1, 4];
  await progress(taskA1, 4, 10);
  await expect(marker("Case A1")).toContainText(/4\/10 steps/);
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "40");
  await expectHudMatchesApi();

  // ── Marker click: centre a node that starts outside the viewport ───────
  // Zoom in over the top-left corner so Route B1 is off screen.
  const region = (await graph.boundingBox())!;
  await zoomAway(page, graph, card("Route B1"));
  await expect.poll(async () => isInside((await card("Route B1").boundingBox())!, region)).toBe(false);
  const zoomBefore = (await layerTransform(graph)).zoom;
  await recordFrames(page, 700);
  await marker("Route B1").click();
  const frames = await recordedFrames(page);
  // A smooth pan: many distinct intermediate transforms, not one jump.
  expect(new Set(frames).size).toBeGreaterThanOrEqual(6);
  await expect.poll(async () => {
    const { dx, dy } = await offCentre(graph, card("Route B1"));
    return dx < 2 && dy < 2;
  }).toBe(true);
  expect((await layerTransform(graph)).zoom).toBeCloseTo(zoomBefore, 5);
  expect(isInside((await card("Route B1").boundingBox())!, region)).toBe(true);
  // It opens that node's own conversation.
  await expect(card("Route B1")).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("region", { name: "Route B1", exact: true })).toBeVisible();
  await expect(marker("Route B1")).toHaveAttribute("aria-current", "true");
  await graph.screenshot({ path: test.info().outputPath("hud-marker-centred-light.png") });

  // ── Same marker again: reopens Node conversation, keeps view and draft ──
  const conversationTab = page.getByRole("tab", { name: "Node conversation" });
  const overviewTab = page.getByRole("tab", { name: "Overview & scheduling" });
  const composer = page.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]");
  const openComposer = async () => {
    if (!(await composer.isVisible())) await page.getByTestId("comment-composer-shell").click();
    await expect(composer).toBeVisible();
  };
  await expect(conversationTab).toHaveAttribute("aria-selected", "true");
  await openComposer();
  await composer.fill("Draft kept for Route B1");
  await expect(page.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true })).toBeEnabled();
  await overviewTab.click();
  await expect(overviewTab).toHaveAttribute("aria-selected", "true");
  await page.waitForTimeout(600);
  const settledView = await layerTransform(graph);
  await marker("Route B1").click();
  await expect(conversationTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("region", { name: "Route B1", exact: true })).toBeVisible();
  await openComposer();
  await expect(composer).toHaveText("Draft kept for Route B1");
  await page.waitForTimeout(600);
  const reView = await layerTransform(graph);
  expect(reView.zoom).toBeCloseTo(settledView.zoom, 5);
  expect(Math.abs(reView.x - settledView.x)).toBeLessThan(1);
  expect(Math.abs(reView.y - settledView.y)).toBeLessThan(1);
  await composer.fill("");

  // ── Step to the next Front: wraps from Route B1 to Case A1 and back ────
  await nextFront.click();
  await expect(card("Case A1")).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("region", { name: "Case A1", exact: true })).toBeVisible();
  await expect(marker("Case A1")).toHaveAttribute("aria-current", "true");
  await expect.poll(async () => {
    const { dx, dy } = await offCentre(graph, card("Case A1"));
    return dx < 2 && dy < 2;
  }).toBe(true);
  await nextFront.click();
  await expect(page.getByRole("region", { name: "Route B1", exact: true })).toBeVisible();
  await expect.poll(async () => {
    const { dx, dy } = await offCentre(graph, card("Route B1"));
    return dx < 2 && dy < 2;
  }).toBe(true);
  await page.keyboard.press("Escape");
  await expect(card("Route B1")).toHaveAttribute("aria-pressed", "false");
  // Esc on the main view leaves stepping to start at the first Front again.
  await nextFront.click();
  await expect(page.getByRole("region", { name: "Case A1", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");

  // ── Existing canvas interactions on top of the HUD ─────────────────────
  // Filters: the HUD stays, and a marker still opens its node.
  await graph.getByRole("group", { name: "Canvas filter" }).getByRole("button", { name: "Focus Front 2" }).click();
  await expect(card("Idle survey")).toHaveAttribute("data-muted", "true");
  await expect(markers).toHaveCount(2);
  await marker("Route B1").click();
  await expect(page.getByRole("region", { name: "Route B1", exact: true })).toBeVisible();
  await expect(graph.locator("[data-front-filter][aria-pressed=true]")).toHaveAttribute("data-front-filter", "front");
  await page.keyboard.press("Escape");
  await graph.getByRole("group", { name: "Canvas filter" }).getByRole("button", { name: "All" }).click();
  await expect(graph.locator("[data-muted]")).toHaveCount(0);
  // Wheel and drag over the HUD do not move the canvas (once the centring
  // pan from the marker click above has finished).
  await page.waitForTimeout(600);
  const held = await layerTransform(graph);
  const hudNow = (await hud.boundingBox())!;
  await page.mouse.move(hudNow.x + 8, hudNow.y + hudNow.height / 2);
  await page.mouse.wheel(0, -300);
  await page.mouse.down();
  await page.mouse.move(hudNow.x + 8 - 80, hudNow.y + hudNow.height / 2 - 30, { steps: 5 });
  await page.mouse.up();
  expect(await layerTransform(graph)).toEqual(held);
  // Drag on empty canvas still pans; a drag interrupts nothing else.
  await graph.getByRole("button", { name: "Fit tree to view" }).click();
  const fitted = await layerTransform(graph);
  const emptySpot = await freeCanvasPoint(graph);
  await page.mouse.move(emptySpot.x, emptySpot.y);
  await page.mouse.down();
  await page.mouse.move(emptySpot.x - 120, emptySpot.y - 40, { steps: 6 });
  await page.mouse.up();
  await expect.poll(async () => Math.round((await layerTransform(graph)).x - fitted.x)).toBe(-120);
  // A pan started during the centring animation takes over from it.
  await recordFrames(page, 50);
  await marker("Case A1").click();
  const interruptSpot = await freeCanvasPoint(graph);
  await page.mouse.move(interruptSpot.x, interruptSpot.y);
  await page.mouse.down();
  const grabbed = await layerTransform(graph);
  await page.mouse.move(interruptSpot.x - 60, interruptSpot.y, { steps: 4 });
  await page.mouse.up();
  await page.waitForTimeout(600);
  expect(Math.round((await layerTransform(graph)).x - grabbed.x)).toBe(-60);
  await page.keyboard.press("Escape");
  // Card click and the branch dialog are unaffected.
  await graph.getByRole("button", { name: "Fit tree to view" }).click();
  await card("Lemma A").click();
  await expect(page.getByRole("region", { name: "Lemma A", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");

  // ── Prune: proving Route B2 prunes Route B1 and drops its marker ───────
  delete steps.b1;
  const pruned = await api.authedFetch(`${base}/nodes/${ids["Route B2"]}/status`, {
    method: "PATCH",
    body: JSON.stringify({ status: "proved", prune_open: true }),
  });
  expect(pruned.status, await pruned.clone().text()).toBe(200);
  await expect(card("Route B1")).toHaveAttribute("data-status", "pruned");
  await expect(markers).toHaveCount(1);
  const afterPrune = await expectHudMatchesApi();
  expect(afterPrune.stats.pruned).toBeGreaterThanOrEqual(1);
  expect(await hudState()).toMatchObject({ markers: ["Case A1"], segments: { front: 1, closed: afterPrune.stats.pruned } });
  await graph.screenshot({ path: test.info().outputPath("hud-after-prune-light.png") });

  // ── Single Front: stepping wraps to the selected node and reopens its
  // Node conversation from another inspector tab ─────────────────────────
  await marker("Case A1").click();
  await expect(conversationTab).toHaveAttribute("aria-selected", "true");
  await openComposer();
  await composer.fill("Draft kept for Case A1");
  await expect(page.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true })).toBeEnabled();
  await overviewTab.click();
  await expect(overviewTab).toHaveAttribute("aria-selected", "true");
  await page.waitForTimeout(600);
  const singleView = await layerTransform(graph);
  await nextFront.click();
  await expect(card("Case A1")).toHaveAttribute("aria-pressed", "true");
  await expect(conversationTab).toHaveAttribute("aria-selected", "true");
  await expect(page.getByRole("region", { name: "Case A1", exact: true })).toBeVisible();
  await openComposer();
  await expect(composer).toHaveText("Draft kept for Case A1");
  await page.waitForTimeout(600);
  expect((await layerTransform(graph)).zoom).toBeCloseTo(singleView.zoom, 5);
  await composer.fill("");
  await page.keyboard.press("Escape");

  // ── Expiry: silence takes Case A1 off the Front with no write ──────────
  await silence();
  await expect(markers).toHaveCount(0, { timeout: FRONT_WINDOW_MS + 20_000 });
  await expect(hud.locator("[data-front-hud-empty]")).toBeVisible();
  await expect(nextFront).toBeDisabled();
  await expect(hud.locator("[data-hud-segment=front]")).toHaveCount(0);
  const expired = await expectHudMatchesApi();
  expect(expired.front_node_ids ?? []).toEqual([]);

  // ── A heartbeat brings it back; reduced motion jumps without animating ─
  beating = true;
  steps.a1 = [taskA1, 6];
  await progress(taskA1, 6, 10);
  await expect(markers).toHaveCount(1);
  await expect(marker("Case A1")).toContainText(/6\/10 steps/);
  await expectHudMatchesApi();
  await page.emulateMedia({ reducedMotion: "reduce" });
  const motion = await hud.evaluate((element) => [
    ...element.querySelectorAll("[data-front-shimmer], .motion-safe\\:animate-ping"),
  ].map((node) => getComputedStyle(node).animationName));
  expect(motion.length).toBeGreaterThanOrEqual(1);
  expect(motion.every((name) => name === "none")).toBe(true);
  await zoomAway(page, graph, card("Case A1"));
  await expect.poll(async () => isInside((await card("Case A1").boundingBox())!, region)).toBe(false);
  await recordFrames(page, 400);
  await nextFront.click();
  const jump = await recordedFrames(page);
  // At most the start and the end: no intermediate frames.
  expect(new Set(jump).size).toBeLessThanOrEqual(2);
  const { dx, dy } = await offCentre(graph, card("Case A1"));
  expect(dx).toBeLessThan(2);
  expect(dy).toBeLessThan(2);
  await expect(page.getByRole("region", { name: "Case A1", exact: true })).toBeVisible();

  clearInterval(heartbeat);
  await silence();
});

test("the Front HUD fits a narrow canvas and dark theme", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  const email = `tree-hud-dark-${runId}@multica.ai`;
  await api.login(email, "HUD Dark E2E");
  const workspace = await api.ensureWorkspace("HUD Dark Workspace", `hud-dark-${runId}`);
  await api.markUserOnboarded();
  const res = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Dark HUD", mode: "research" }) });
  const projectId = (await res.json() as { id: string }).id;
  const base = `/api/projects/${projectId}`;
  const root = await api.authedFetch(`${base}/nodes`, { method: "POST", body: JSON.stringify({ title: "Dark root", relation_type: "ROOT" }) });
  const rootId = (await root.json() as { node: { id: string } }).node.id;
  for (const name of ["Dark A", "Dark B", "Dark C"]) {
    const branch = await api.authedFetch(`${base}/nodes/${rootId}/branches`, {
      method: "POST",
      body: JSON.stringify({ title: name, relation_type: "AND" }),
    });
    expect(branch.status).toBe(201);
  }

  await page.emulateMedia({ colorScheme: "dark" });
  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
    localStorage.setItem("theme", "dark");
  }, api.getToken());
  await page.setViewportSize({ width: 820, height: 760 });
  await page.goto(`/${workspace.slug}/projects`);
  await page.getByRole("button", { name: "Dark HUD", exact: true }).first().click();
  const graph = page.getByRole("region", { name: "Proposition tree" });
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(4, { timeout: 90_000 });
  await expect(page.locator("html")).toHaveClass(/dark/);
  const hud = graph.getByRole("group", { name: "Active Front progress" });
  await expect(hud).toBeVisible();
  // Inside the canvas with a gutter on both sides, translucent, not black.
  const region = (await graph.boundingBox())!;
  const box = (await hud.boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(region.x + 8);
  expect(box.x + box.width).toBeLessThanOrEqual(region.x + region.width - 8);
  expect(box.y + box.height).toBeLessThanOrEqual(region.y + region.height);
  expect(await hud.evaluate((element) => getComputedStyle(element).backdropFilter)).toMatch(/blur/);
  await expect(hud.locator("[data-front-hud-summary]")).toHaveText("Progress 0/4 · 0 active · 0 proved · 0 pruned");
  await graph.screenshot({ path: test.info().outputPath("hud-empty-dark-narrow.png") });
});
