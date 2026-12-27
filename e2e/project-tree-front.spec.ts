import { expect, test, type Locator } from "@playwright/test";
import pg from "pg";
import { TestApiClient, treeDaemonHeaders } from "./fixtures";

// ISS-07: the Active Front layer of the proposition tree canvas.
//
// Runs are launched through the production node-run launcher and driven
// through the daemon endpoints a real daemon calls (claim, start, progress),
// so every Front change reaches the page as tree.front.updated over the
// project realtime scope. Expiry needs the server started with a short
// MULTICA_PROPOSITION_FRONT_WINDOW (FRONT_WINDOW_MS below; default 40s).
//
//   MULTICA_PROPOSITION_FRONT_WINDOW=40s <server>
//   pnpm exec playwright test e2e/project-tree-front.spec.ts

const DATABASE_URL = process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:15432/multica?sslmode=disable";
const FRONT_WINDOW_MS = Number(process.env.E2E_FRONT_WINDOW_MS ?? 40_000);
const FILLER = 36;

async function withDb<T>(fn: (client: pg.Client) => Promise<T>) {
  const client = new pg.Client(DATABASE_URL);
  await client.connect();
  try {
    return await fn(client);
  } finally {
    await client.end();
  }
}

function cardOpacity(card: Locator) {
  return card.evaluate((element) => Number(getComputedStyle(element).opacity));
}

async function pressedFilters(graph: Locator) {
  return graph.locator("[data-front-filter][aria-pressed=true]").evaluateAll((elements) =>
    elements.map((element) => element.getAttribute("data-front-filter")));
}

test("the canvas draws the Active Front and its four filters from live runs", async ({ page }) => {
  test.setTimeout(300_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  const email = `tree-front-${runId}@multica.ai`;
  await api.login(email, "Front E2E");
  const workspace = await api.ensureWorkspace("Front E2E Workspace", `front-e2e-${runId}`);
  await api.markUserOnboarded();

  const createProject = async (title: string) => {
    const res = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title, mode: "research" }) });
    expect(res.status).toBe(201);
    return (await res.json() as { id: string }).id;
  };
  const title = "Front fixture";
  const projectId = await createProject(title);
  const otherTitle = "Front neighbour";
  const otherProjectId = await createProject(otherTitle);
  const base = `/api/projects/${projectId}`;

  // A runtime and an agent for the node runs, owned by the test user.
  const { runtimeId, agentId } = await withDb(async (db) => {
    const { rows: [user] } = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [email]);
    const { rows: [runtime] } = await db.query<{ id: string }>(`
      INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at, visibility, owner_id)
      VALUES ($1, NULL, 'Front runtime', 'cloud', 'e2e_front_runtime', 'online', '', '{}'::jsonb, now(), 'private', $2)
      RETURNING id`, [workspace.id, user!.id]);
    const { rows: [agent] } = await db.query<{ id: string }>(`
      INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, visibility, permission_mode, max_concurrent_tasks, owner_id, runtime_id)
      VALUES ($1, 'Front agent', '', 'cloud', '{}'::jsonb, 'private', 'private', 10, $2, $3)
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

  // root ─AND─ Lemma A ─AND─ Case A1      (live, slow: 1/10)
  //      ─AND─ Lemma B ─OR── Route B1     (live, fast: 7/10)
  //                    ─OR── Route B2     (proved later: proves B, prunes B1)
  //      ─OR── Stale lemma                (stale)
  //      ─OR── Idle survey ── 36 idle cases
  await node("Root theorem", null, "ROOT");
  await node("Lemma A", "Root theorem", "AND");
  await node("Case A1", "Lemma A", "AND", true);
  await node("Lemma B", "Root theorem", "AND");
  await node("Route B1", "Lemma B", "OR", true);
  await node("Route B2", "Lemma B", "OR");
  await node("Stale lemma", "Root theorem", "OR");
  await node("Idle survey", "Root theorem", "OR");
  for (let index = 0; index < FILLER; index++) {
    await node(`Idle case ${index + 1}`, index < 6 ? "Idle survey" : `Idle case ${index - 5}`, index % 2 ? "OR" : "SUBSET");
  }
  await withDb((db) => db.query(`UPDATE proposition_nodes SET status = 'stale' WHERE id = $1`, [ids["Stale lemma"]]));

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

  const front = async () => {
    const res = await api.authedFetch(`${base}/tree`);
    return await res.json() as { front_node_ids: string[] | null; critical_node_ids: string[] | null };
  };

  // Count WebSocket connections and let the test drop the live one.
  const sockets: { close: () => Promise<void> }[] = [];
  await page.routeWebSocket(/\/ws(\?|$)/, (ws) => {
    const server = ws.connectToServer();
    sockets.push({ close: () => server.close() });
  });
  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  await page.setViewportSize({ width: 1440, height: 900 });

  // After the first load, projects are opened through the app's own links,
  // so the page keeps one document and one query cache, as a user's would.
  const openProject = async (projectTitle: string) => {
    if (page.url().includes(`/${workspace.slug}/projects/`)) {
      await page.locator(`a[href="/${workspace.slug}/projects"]`).filter({ visible: true }).first().click();
      await expect(page).toHaveURL(new RegExp(`/${workspace.slug}/projects$`));
    } else {
      await page.goto(`/${workspace.slug}/projects`);
    }
    await page.getByRole("button", { name: projectTitle, exact: true }).first().click();
    await expect(page.getByRole("tab", { name: "Tree" })).toHaveAttribute("aria-selected", "true", { timeout: 90_000 });
  };
  await openProject(title);
  await page.evaluate(() => { document.documentElement.dataset.e2eDocument = "first"; });
  const expectSameDocument = () => expect(page.locator("html")).toHaveAttribute("data-e2e-document", "first");

  const graph = page.getByRole("region", { name: "Proposition tree" });
  // Nothing is live yet: no envelope until runs start, and it then arrives
  // over the project scope without a reload.
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(8 + FILLER);
  await expect(graph.locator("[data-front-envelope]")).toHaveCount(0);
  const taskA1 = await startRun("Case A1");
  await progress(taskA1, 1, 10);
  const taskB1 = await startRun("Route B1");
  await progress(taskB1, 7, 10);
  // Progress signals and the derived critical path are reconciled asynchronously.
  // Require both live leaves and the exact critical path in the same snapshot.
  await expect.poll(async () => {
    const initial = await front();
    return {
      front: [...(initial.front_node_ids ?? [])].sort(),
      critical: [...(initial.critical_node_ids ?? [])].sort(),
    };
  }, { timeout: 10_000 }).toEqual({
    front: [ids["Case A1"], ids["Route B1"]].sort(),
    critical: [ids["Lemma A"], ids["Case A1"]].sort(),
  });
  // Keep both runs live (well inside the window) until the expiry check.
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
  // Stops the heartbeats and waits out any still in flight.
  const silence = async () => {
    beating = false;
    await Promise.all([...beats]);
  };
  const card = (name: string) => graph.locator(`[data-proposition-id="${ids[name]}"]`);
  const envelope = graph.locator("[data-front-envelope]");
  const filterButton = (name: string) => graph.getByRole("group", { name: "Canvas filter" }).getByRole("button", { name });
  // The canvas agrees with GET /tree: the Front cards, the envelope and the
  // Focus Front / Critical path counts.
  const canvasState = async () => {
    const frontIds = await graph.locator("[data-proposition-id][data-front=true]").evaluateAll((elements) =>
      elements.map((element) => element.getAttribute("data-proposition-id")).sort());
    const envelopes = await envelope.evaluateAll((elements) => elements.map((element) => element.getAttribute("data-front-count")));
    const filters = await graph.getByRole("group", { name: "Canvas filter" }).getByRole("button").allInnerTexts();
    return { frontIds, envelopes, filters: filters.map((text) => text.replace(/\s+/g, " ").trim()) };
  };
  const expectCanvasMatchesApi = async (timeout = 5_000) => {
    const server = await front();
    const frontIds = [...(server.front_node_ids ?? [])].sort();
    const critical = server.critical_node_ids ?? [];
    await expect.poll(canvasState, { timeout }).toEqual({
      frontIds,
      envelopes: frontIds.length ? [String(frontIds.length)] : [],
      filters: ["All", `Focus Front ${frontIds.length}`, `Critical path ${critical.length}`, "STALE 1"],
    });
    return server;
  };

  // ── The Front on the canvas ────────────────────────────────────────────
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(8 + FILLER);
  await expect(envelope).toHaveAttribute("data-front-count", "2");
  await expect(graph.locator("[data-front-anchor]")).toHaveCount(2);
  await expect(graph.locator(`[data-front-anchor="${ids["Case A1"]}"]`)).toHaveCount(1);
  await expect(graph.locator(`[data-front-anchor="${ids["Route B1"]}"]`)).toHaveCount(1);
  await expect(graph.locator("[data-front-label]")).toHaveText("Active Front (2)");
  for (const name of ["Case A1", "Route B1"]) {
    await expect(card(name)).toHaveAttribute("data-front", "true");
    await expect(card(name).locator("..").locator("[data-front-badge]")).toContainText(/Front · (just now|\dm ago)/);
    await expect(card(name).locator("..").locator("[data-front-shimmer]")).toHaveCount(1);
    await expect(card(name).locator("..")).toContainText("Reasoning");
  }
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "10");
  await expect(card("Route B1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "70");
  await expect(graph.locator("[data-front-badge]")).toHaveCount(2);
  // The anchors sit just right of their cards, top to bottom along the envelope.
  for (const name of ["Case A1", "Route B1"]) {
    const cardBox = (await card(name).boundingBox())!;
    const anchorBox = (await graph.locator(`[data-front-anchor="${ids[name]}"] circle`).last().boundingBox())!;
    expect(anchorBox.x).toBeGreaterThan(cardBox.x + cardBox.width);
    expect(Math.abs(anchorBox.y + anchorBox.height / 2 - (cardBox.y + cardBox.height / 2))).toBeLessThan(4);
  }
  // No separate Front banner: "Active Front (N)" appears only as the canvas
  // label; the bottom HUD (ISS-08) carries its own title inside the canvas.
  await expect(page.getByText(/Active Front \(\d+\)/)).toHaveCount(1);
  await expect(page.locator("[data-front-banner]")).toHaveCount(0);

  // ── Filters: mutually exclusive, highlight + root path, mute the rest ──
  expect(await pressedFilters(graph)).toEqual(["all"]);
  for (const name of Object.keys(ids)) {
    // Pruned cards carry their own 0.5 opacity; nothing is muted below that.
    await expect.poll(() => cardOpacity(card(name))).toBeGreaterThanOrEqual(0.5);
  }

  const expectHighlight = async (filter: string, kept: string[], toned: Record<string, string>) => {
    expect(await pressedFilters(graph)).toEqual([filter]);
    for (const name of Object.keys(ids)) {
      const locator = card(name);
      if (kept.includes(name)) {
        await expect(locator).not.toHaveAttribute("data-muted", /.*/);
      } else {
        await expect(locator).toHaveAttribute("data-muted", "true");
        await expect.poll(() => cardOpacity(locator)).toBeCloseTo(0.25, 2);
      }
      if (toned[name]) await expect(locator).toHaveAttribute("data-tone", toned[name]!);
      else await expect(locator).not.toHaveAttribute("data-tone", /.*/);
    }
    // Every edge between two kept cards is drawn at full strength.
    const muted = await graph.locator("[data-graph-layer] > svg > path[data-child-id]").evaluateAll((paths) =>
      paths.map((path) => [path.getAttribute("data-child-id"), path.getAttribute("data-muted")]));
    for (const [child, isMuted] of muted) {
      const childName = Object.keys(ids).find((name) => ids[name] === child)!;
      expect(isMuted === "true", `edge to ${childName}`).toBe(!kept.includes(childName));
    }
  };

  await filterButton("Focus Front 2").click();
  await expectHighlight("front", ["Root theorem", "Lemma A", "Case A1", "Lemma B", "Route B1"],
    { "Case A1": "front", "Route B1": "front" });
  // Zoom in around the Front for a readable record of the layer.
  const zoomShot = async (file: string) => {
    const anchor = (await card("Case A1").boundingBox())!;
    await page.mouse.move(anchor.x + anchor.width, anchor.y + anchor.height / 2);
    for (let step = 0; step < 4; step++) await page.mouse.wheel(0, -260);
    await page.waitForTimeout(300);
    await graph.screenshot({ path: test.info().outputPath(file) });
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
  };
  await zoomShot("front-focus-light.png");

  await filterButton("Critical path 2").click();
  await expectHighlight("critical", ["Root theorem", "Lemma A", "Case A1"], { "Lemma A": "critical", "Case A1": "critical" });
  await expect(card("Case A1")).toHaveClass(/outline-destructive/);
  await zoomShot("front-critical-light.png");

  await filterButton("STALE 1").click();
  await expectHighlight("stale", ["Root theorem", "Stale lemma"], { "Stale lemma": "stale" });
  await expect(card("Stale lemma")).toHaveClass(/outline-warning/);
  await expect(card("Stale lemma")).toHaveAttribute("data-status", "stale");
  await zoomShot("front-stale-light.png");

  await filterButton("All").click();
  expect(await pressedFilters(graph)).toEqual(["all"]);
  await expect(graph.locator("[data-muted]")).toHaveCount(0);
  // The Front layer stays visible under every filter.
  await expect(envelope).toHaveAttribute("data-front-count", "2");
  await zoomShot("front-all-light.png");

  // ── Pan, zoom, inspector still work on top of the layer ────────────────
  const layer = graph.locator("[data-graph-layer]");
  const transform = () => layer.evaluate((element) => {
    const m = new DOMMatrixReadOnly(getComputedStyle(element).transform);
    return { x: m.e, y: m.f, zoom: m.a };
  });
  await graph.getByRole("button", { name: "Fit tree to view" }).click();
  const fitted = await transform();
  const regionBox = (await graph.boundingBox())!;
  // The fitted view keeps every card and the envelope's anchors on screen.
  for (const box of [
    ...(await graph.locator("[data-proposition-id]").evaluateAll((elements) => elements.map((element) => element.getBoundingClientRect().toJSON()))),
    ...(await graph.locator("[data-front-anchor] circle").evaluateAll((elements) => elements.map((element) => element.getBoundingClientRect().toJSON()))),
  ] as DOMRect[]) {
    expect(box.left).toBeGreaterThanOrEqual(regionBox.x - 1);
    expect(box.right).toBeLessThanOrEqual(regionBox.x + regionBox.width + 1);
  }
  await page.mouse.move(regionBox.x + regionBox.width / 2, regionBox.y + regionBox.height / 2);
  await page.mouse.wheel(0, -200);
  await expect.poll(async () => (await transform()).zoom).toBeGreaterThan(fitted.zoom);
  const zoomed = await transform();
  const emptySpot = await graph.evaluate(element => {
    const box = element.getBoundingClientRect();
    for (const y of [0.4, 0.5, 0.6]) for (const x of [0.7, 0.5, 0.3]) {
      const point = { x: Math.round(box.left + box.width * x), y: Math.round(box.top + box.height * y) };
      const hit = document.elementFromPoint(point.x, point.y);
      if (hit === element || hit?.matches("[data-tree-gesture-surface]")) return point;
    }
    throw new Error("No free canvas point");
  });
  await page.mouse.move(emptySpot.x, emptySpot.y);
  await page.mouse.down();
  await page.mouse.move(emptySpot.x - 120, emptySpot.y - 40, { steps: 6 });
  await page.mouse.up();
  await expect.poll(async () => Math.round((await transform()).x - zoomed.x)).toBe(-120);
  await graph.getByRole("button", { name: "Fit tree to view" }).click();
  await card("Case A1").click();
  await expect(card("Case A1")).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByRole("region", { name: "Case A1", exact: true })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(card("Case A1")).toHaveAttribute("aria-pressed", "false");

  // ── Live updates: heartbeat, reconnect, navigation, prune, expiry ──────
  steps.a1 = [taskA1, 4];
  await progress(taskA1, 4, 10);
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "40");

  // Drop the socket: the client reconnects and re-joins the project scope.
  const before = sockets.length;
  await sockets[sockets.length - 1]!.close();
  await expect.poll(() => sockets.length, { timeout: 30_000 }).toBeGreaterThan(before);
  await page.waitForTimeout(500);
  steps.a1 = [taskA1, 5];
  await progress(taskA1, 5, 10);
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "50");

  // Leave for another project and come back in the same document: the tree
  // re-joins its scope and keeps receiving the live Front.
  await openProject(otherTitle);
  await expect(graph.locator("[data-front-envelope]")).toHaveCount(0);
  await openProject(title);
  await expectSameDocument();
  await expect(envelope).toHaveAttribute("data-front-count", "2");
  await expectCanvasMatchesApi();
  steps.a1 = [taskA1, 6];
  await progress(taskA1, 6, 10);
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "60");

  delete steps.b1;
  // Proving Route B2 proves Lemma B (OR) and prunes Route B1 and its run.
  const pruned = await api.authedFetch(`${base}/nodes/${ids["Route B2"]}/status`, {
    method: "PATCH",
    body: JSON.stringify({ status: "proved", prune_open: true }),
  });
  expect(pruned.status, await pruned.clone().text()).toBe(200);
  await expect(card("Route B1")).toHaveAttribute("data-status", "pruned");
  await expect(envelope).toHaveAttribute("data-front-count", "1");
  await expect(graph.locator("[data-front-label]")).toHaveText("Active Front (1)");
  await expect(card("Route B1")).not.toHaveAttribute("data-front", /.*/);
  await expect(graph.locator("[data-front-badge]")).toHaveCount(1);
  await filterButton("Focus Front 1").click();
  await expectHighlight("front", ["Root theorem", "Lemma A", "Case A1"], { "Case A1": "front" });

  // Leave, let the Front expire while the tree is closed, and come back in
  // the same document: the cached tree is reconciled with the server, so the
  // expired Front is not drawn. Heartbeats stop before leaving: each progress
  // report also sends a workspace-wide tree.node.updated, which would mark the
  // closed tree's cache stale and hide a missing reconcile.
  await silence();
  await openProject(otherTitle);
  await expect(graph.locator("[data-front-envelope]")).toHaveCount(0);
  await expect.poll(async () => (await front()).front_node_ids ?? [], { timeout: FRONT_WINDOW_MS + 20_000 }).toEqual([]);
  await openProject(title);
  await expectSameDocument();
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(8 + FILLER);
  await expect(envelope).toHaveCount(0, { timeout: 5_000 });
  await expect(graph.locator("[data-front-anchor]")).toHaveCount(0);
  await expect(graph.locator("[data-front-badge]")).toHaveCount(0);
  expect(await expectCanvasMatchesApi()).toMatchObject({ front_node_ids: [], critical_node_ids: [] });

  // A new heartbeat brings Case A1 back over the re-joined scope.
  beating = true;
  await progress(taskA1, 7, 10);
  steps.a1 = [taskA1, 7];
  await expect(envelope).toHaveAttribute("data-front-count", "1");
  await expect(card("Case A1").locator("..").locator("[data-progress]")).toHaveAttribute("data-progress", "70");
  await expectCanvasMatchesApi();
  // The remount starts on All; the filters work on the reconciled tree.
  expect(await pressedFilters(graph)).toEqual(["all"]);
  await filterButton("Focus Front 1").click();
  await expectHighlight("front", ["Root theorem", "Lemma A", "Case A1"], { "Case A1": "front" });

  // Silence: Case A1 leaves the Front when its window expires, with no write.
  await silence();
  clearInterval(heartbeat);
  const silentSince = Date.now();
  await expect(envelope).toHaveCount(0, { timeout: FRONT_WINDOW_MS + 20_000 });
  expect(Date.now() - silentSince).toBeGreaterThan(FRONT_WINDOW_MS / 2);
  await expect(graph.locator("[data-front-badge]")).toHaveCount(0);
  await expect(filterButton("Focus Front 0")).toBeVisible();
  await expect(graph.getByRole("status")).toHaveText("No branch is advancing right now.");
  await filterButton("Critical path 0").click();
  await expect(graph.getByRole("status")).toHaveText("No AND gate is holding the tree back.");
  expect(await front()).toMatchObject({ front_node_ids: [], critical_node_ids: [] });
  await filterButton("All").click();
  await expectCanvasMatchesApi();

  // ── First load: a read begun before the scope joined never settles ─────
  // A fresh document (empty query cache) starts GET /tree while Case A1 is
  // live, but its project subscribe frame is held. The Front expires before
  // the room is joined, so no event can reach this client; the held snapshot
  // is delivered only after subscribe_ack. The confirmation must start a fresh
  // read, and the canvas must end on it.
  await progress(taskA1, 8, 10);
  await expect.poll(async () => (await front()).front_node_ids ?? []).toEqual([ids["Case A1"]]);
  const fresh = await page.context().newPage();
  await fresh.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  await fresh.setViewportSize({ width: 1440, height: 900 });
  let heldSubscribe: (() => void) | null = null;
  let projectAcked = false;
  await fresh.routeWebSocket(/\/ws(\?|$)/, (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      const frame = typeof message === "string" ? JSON.parse(message) as { type?: string; payload?: { scope?: string; id?: string } } : null;
      if (frame?.type === "subscribe" && frame.payload?.scope === "project" && frame.payload.id === projectId && !projectAcked) {
        heldSubscribe = () => server.send(message);
        return;
      }
      server.send(message);
    });
    server.onMessage((message) => {
      const frame = typeof message === "string" ? JSON.parse(message) as { type?: string; payload?: { scope?: string; id?: string } } : null;
      if (frame?.type === "subscribe_ack" && frame.payload?.scope === "project" && frame.payload.id === projectId) projectAcked = true;
      ws.send(message);
    });
  });
  const treeReads: string[][] = [];
  let releaseFirstRead: () => void = () => {};
  const firstReadReleased = new Promise<void>((resolve) => { releaseFirstRead = resolve; });
  await fresh.route(`**/api/projects/${projectId}/tree`, async (route) => {
    const response = await route.fetch();
    const body = await response.json() as { front_node_ids: string[] | null };
    treeReads.push(body.front_node_ids ?? []);
    if (treeReads.length === 1) await firstReadReleased;
    await route.fulfill({ response, json: body }).catch(() => {});
  });
  await fresh.goto(`/${workspace.slug}/projects`);
  await fresh.getByRole("button", { name: title, exact: true }).first().click();
  await expect.poll(() => treeReads, { timeout: 90_000 }).toEqual([[ids["Case A1"]]]);
  await expect.poll(() => heldSubscribe !== null, { timeout: 30_000 }).toBe(true);
  await expect.poll(async () => (await front()).front_node_ids ?? [], { timeout: FRONT_WINDOW_MS + 20_000 }).toEqual([]);
  heldSubscribe!();
  await expect.poll(() => projectAcked, { timeout: 10_000 }).toBe(true);
  releaseFirstRead();
  const freshGraph = fresh.getByRole("region", { name: "Proposition tree" });
  await expect(freshGraph.locator("[data-proposition-id]")).toHaveCount(8 + FILLER, { timeout: 30_000 });
  // The read started after the ack reports the expired Front.
  await expect.poll(() => treeReads.length).toBeGreaterThanOrEqual(2);
  expect(treeReads.at(-1)).toEqual([]);
  // The old snapshot never lands: no Front for the next five seconds.
  for (let second = 0; second <= 5; second++) {
    if (second) await fresh.waitForTimeout(1_000);
    await expect(freshGraph.locator("[data-front-envelope]")).toHaveCount(0, { timeout: 100 });
    await expect(freshGraph.locator("[data-front-anchor]")).toHaveCount(0, { timeout: 100 });
    await expect(freshGraph.locator("[data-proposition-id][data-front=true]")).toHaveCount(0, { timeout: 100 });
  }
  await expect(freshGraph.getByRole("group", { name: "Canvas filter" }).getByRole("button", { name: "Focus Front 0" })).toBeVisible();
  console.log("First load after pre-ack expiry:", {
    server: (await front()).front_node_ids ?? [],
    reads: treeReads,
    browserEnvelopes: await freshGraph.locator("[data-front-envelope]").count(),
  });
  await fresh.close();
});

test("the Front layer holds up in dark theme and under reduced motion", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const runId = Date.now().toString(36);
  const email = `tree-front-dark-${runId}@multica.ai`;
  await api.login(email, "Front Dark E2E");
  const workspace = await api.ensureWorkspace("Front Dark Workspace", `front-dark-${runId}`);
  await api.markUserOnboarded();
  const res = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Dark front", mode: "research" }) });
  const projectId = (await res.json() as { id: string }).id;
  const base = `/api/projects/${projectId}`;

  const { runtimeId, agentId } = await withDb(async (db) => {
    const { rows: [user] } = await db.query<{ id: string }>(`SELECT id FROM "user" WHERE email = $1`, [email]);
    const { rows: [runtime] } = await db.query<{ id: string }>(`
      INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at, visibility, owner_id)
      VALUES ($1, NULL, 'Dark runtime', 'cloud', 'e2e_front_runtime', 'online', '', '{}'::jsonb, now(), 'private', $2)
      RETURNING id`, [workspace.id, user!.id]);
    const { rows: [agent] } = await db.query<{ id: string }>(`
      INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, visibility, permission_mode, max_concurrent_tasks, owner_id, runtime_id)
      VALUES ($1, 'Dark agent', '', 'cloud', '{}'::jsonb, 'private', 'private', 10, $2, $3)
      RETURNING id`, [workspace.id, user!.id, runtime!.id]);
    return { runtimeId: runtime!.id, agentId: agent!.id };
  });
  const ids: string[] = [];
  const root = await api.authedFetch(`${base}/nodes`, { method: "POST", body: JSON.stringify({ title: "Dark root", relation_type: "ROOT" }) });
  ids.push((await root.json() as { node: { id: string } }).node.id);
  for (const name of ["Dark A", "Dark B"]) {
    const issueId = await withDb(async (db) => (await db.query<{ id: string }>(`
      INSERT INTO issue (workspace_id, project_id, title, status, priority, creator_type, creator_id, position, assignee_type, assignee_id, number)
      SELECT $1, $2, $3, 'todo', 'none', 'member', u.id, 0, 'agent', $4, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1)
      FROM "user" u WHERE u.email = $5 RETURNING id`, [workspace.id, projectId, name, agentId, email])).rows[0]!.id);
    const branch = await api.authedFetch(`${base}/nodes/${ids[0]}/branches`, {
      method: "POST",
      body: JSON.stringify({ title: name, relation_type: "AND", issue_id: issueId }),
    });
    ids.push((await branch.json() as { node: { id: string } }).node.id);
  }
  // Start the runs once the tree is open, so a slow first page compile cannot
  // outlast the Front window.
  const startRuns = async () => {
    for (const nodeId of ids.slice(1)) {
      const run = await api.authedFetch(`${base}/nodes/${nodeId}/runs`, { method: "POST", body: "{}" });
      expect(run.status, await run.clone().text()).toBe(201);
      const { task_id: taskId } = await run.json() as { task_id: string };
      expect((await api.authedFetch(`/api/daemon/runtimes/${runtimeId}/tasks/claim`, {
        method: "POST", headers: treeDaemonHeaders, body: "{}",
      })).ok).toBe(true);
      expect((await api.authedFetch(`/api/daemon/tasks/${taskId}/start`, {
        method: "POST",
        body: JSON.stringify({ proposition_opening_input: true }),
      })).ok).toBe(true);
    }
  };

  await page.emulateMedia({ colorScheme: "dark", reducedMotion: "reduce" });
  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
    localStorage.setItem("theme", "dark");
  }, api.getToken());
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto(`/${workspace.slug}/projects`);
  await page.getByRole("button", { name: "Dark front", exact: true }).first().click();
  const graph = page.getByRole("region", { name: "Proposition tree" });
  await expect(graph.locator("[data-proposition-id]")).toHaveCount(3, { timeout: 90_000 });
  await startRuns();
  await expect(graph.locator("[data-front-envelope]")).toHaveAttribute("data-front-count", "2");
  await expect(page.locator("html")).toHaveClass(/dark/);

  // Reduced motion: the envelope, anchors and shimmer hold still.
  const animations = await graph.evaluate((element) => [
    ...element.querySelectorAll(".animate-front-envelope, .animate-front-anchor, [data-front-shimmer]"),
  ].map((node) => getComputedStyle(node).animationName));
  expect(animations.length).toBeGreaterThanOrEqual(5);
  expect(animations.every((name) => name === "none")).toBe(true);
  const ping = await graph.locator("[data-front-badge] .rounded-full.opacity-75").first().evaluate((node) => getComputedStyle(node).animationName);
  expect(ping).toBe("none");

  // Dark theme: the envelope and badges keep a visible, non-black tone.
  const stroke = await graph.locator(".animate-front-envelope").evaluate((node) => getComputedStyle(node).stroke);
  expect(stroke).not.toBe("none");
  expect(stroke).not.toMatch(/^rgb\(0, 0, 0\)$/);
  await graph.getByRole("button", { name: "Focus Front 2" }).click();
  await graph.getByRole("button", { name: "Zoom in" }).click();
  await graph.getByRole("button", { name: "Zoom in" }).click();
  await graph.screenshot({ path: test.info().outputPath("front-focus-dark.png") });
});
