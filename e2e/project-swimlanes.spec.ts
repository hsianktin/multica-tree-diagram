import { expect, test, type Locator } from "@playwright/test";
import pg from "pg";
import { TestApiClient, treeDaemonHeaders } from "./fixtures";

const databaseUrl = process.env.DATABASE_URL;

test("project telemetry drawer, swimlane filters and bidirectional Tree focus", async ({ page }) => {
  test.setTimeout(120_000);
  if (!databaseUrl) throw new Error("Set DATABASE_URL to the disposable replay database");
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const email = `swimlanes-${suffix}@multica.ai`;
  await api.login(email, "Swimlanes E2E");
  const workspace = await api.ensureWorkspace("Swimlanes E2E", `swimlanes-${suffix}`);
  await api.markUserOnboarded();

  async function write(path: string, body: unknown, status = 200, method = "POST") {
    const response = await api.authedFetch(path, { method, body: JSON.stringify(body) });
    expect(response.status, `${method} ${path}: ${await response.clone().text()}`).toBe(status);
    return response.json();
  }

  const { id: projectId } = await write("/api/projects", { title: "Swimlane replay", mode: "research" }, 201) as { id: string };
  const base = `/api/projects/${projectId}`;
  const db = new pg.Client(databaseUrl);
  await db.connect();
  try {
    const { rows: [runtime] } = await db.query<{ id: string }>(`
      INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, visibility, owner_id, device_info)
      SELECT $1, 'Swimlane runtime', 'cloud', 'e2e_swimlanes', 'online', 'private', id, ''
      FROM "user" WHERE email = $2 RETURNING id
    `, [workspace.id, email]);
    const runtimeId = runtime!.id;
    const { rows: [agent] } = await db.query<{ id: string }>(`
      INSERT INTO agent (workspace_id, name, runtime_mode, visibility, permission_mode, max_concurrent_tasks, owner_id, runtime_id)
      SELECT $1, 'Swimlane agent', 'cloud', 'private', 'private', 10, id, $3
      FROM "user" WHERE email = $2 RETURNING id
    `, [workspace.id, email, runtimeId]);

    async function node(title: string, parent: string | null, runnable = false) {
      const issue = runnable ? await api.createIssue(`Issue for ${title}`, {
        project_id: projectId, assignee_type: "agent", assignee_id: agent!.id, status: "backlog",
      }) : null;
      const response = await write(parent ? `${base}/nodes/${parent}/branches` : `${base}/nodes`, {
        title, relation_type: parent ? "AND" : "ROOT", ...(issue ? { issue_id: issue.id } : {}),
      }, 201) as { node: { id: string } };
      return response.node.id;
    }

    const root = await node("Root", null);
    const historical = await node("Completed attempt", root, true);
    const terminal = await node("Proved branch", root);
    const fanout = await node("Fan-out", root);
    let parent = fanout;
    for (let i = 0; i < 8; i++) parent = await node(`Branch ${i + 1}`, parent);
    const active = await node("Deep active run", parent, true);
    await write(`${base}/nodes/${terminal}/status`, { status: "proved" }, 200, "PATCH");

    async function startRun(nodeId: string) {
      const { task_id: task } = await write(`${base}/nodes/${nodeId}/runs`, {}, 201) as { task_id: string };
      const response = await api.authedFetch(`/api/daemon/runtimes/${runtimeId}/tasks/claim`, {
        method: "POST", headers: treeDaemonHeaders, body: "{}",
      });
      expect(response.status, await response.clone().text()).toBe(200);
      const claimed = await response.json() as { task?: { id: string } };
      expect(claimed.task?.id).toBe(task);
      await write(`/api/daemon/tasks/${task}/start`, { proposition_opening_input: true });
      return task;
    }

    const origin = Date.now() - 4 * 3_600_000;
    const span = (state_kind: string, start: number, end: number, extra = {}) => ({
      state_kind,
      started_at: new Date(origin + start * 1_000).toISOString(),
      ended_at: new Date(origin + end * 1_000).toISOString(),
      ...extra,
    });
    const record = (task: string, spans: ReturnType<typeof span>[]) => write(`/api/daemon/tasks/${task}/telemetry`, { spans });
    const finish = (task: string) => write(`/api/daemon/tasks/${task}/complete`, { output: "Finished this attempt." });

    const oldActiveTask = await startRun(active);
    await record(oldActiveTask, [span("wait_bg", -120, -60)]);
    await finish(oldActiveTask);
    const historicalTask = await startRun(historical);
    await record(historicalTask, [span("generating", 270, 330)]);
    await finish(historicalTask);
    const activeTask = await startRun(active);
    await write(`/api/daemon/tasks/${activeTask}/progress`, { summary: "working", step: 1, total: 3 });
    const kinds = ["queue_key", "wait_reply", "pending_sched", "wait_bg", "thinking", "generating", "exec_cmd", "tool"];
    await record(activeTask, [
      ...kinds.map((kind, i) => span(kind, i * 60, (i + 1) * 60)),
      span("exec_cmd", 430, 470, { parallelism: true, call_id: "parallel-command", tool_name: "Shell" }),
      span("tool", 435, 465, { parallelism: true, call_id: "parallel-tool", tool_name: "Read" }),
    ]);

    const response = await api.authedFetch(`${base}/telemetry/swimlanes?window=24h`);
    expect(response.status).toBe(200);
    expect(await response.json()).toMatchObject({
      task_statuses: { [activeTask]: "running", [historicalTask]: "completed", [oldActiveTask]: "completed" },
      parallel_ms: 70_000,
    });

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects/${projectId}`);
    const graph = page.getByRole("region", { name: "Proposition tree" });
    const card = graph.locator(`[data-proposition-id="${active}"]`);
    await expect(card).toHaveAttribute("data-front", "true");
    const drawer = page.locator("[data-telemetry-drawer]");
    const toggle = drawer.getByRole("button", { name: /Run time · Last 24h/ });
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    const foldedHeight = (await drawer.boundingBox())!.height;
    expect(foldedHeight).toBeLessThanOrEqual(36);
    await expect(toggle).toHaveAccessibleDescription(/Queue for key.*Wait for first reply.*Wait for slot.*Wait for background work.*Thinking.*Generating.*Run command.*Tool call/);
    await toggle.click();

    const timeline = page.getByRole("region", { name: "24-hour swimlanes" });
    const lane = (id: string) => timeline.locator(`[data-lane-node="${id}"]`);
    const totalFor = (state: string) => timeline.locator(`[data-telemetry-state="${state}"]`);
    const expected = [60_000, 60_000, 60_000, 120_000, 30_000, 90_000, 60_000, 60_000];
    for (const [index, kind] of kinds.entries()) {
      await expect(totalFor(kind)).toHaveAttribute("data-duration-ms", String(expected[index]));
    }
    await expect(lane(active).locator("[data-parallel=true]")).toHaveCount(2);
    await expect(lane(active)).toHaveAttribute("data-lane-depth", "10");

    // Allow the live project to receive an appended interval and refresh in
    // under the poll period, while the drawer is still open.
    await record(activeTask, [span("wait_reply", 540, 600)]);
    await expect(totalFor("wait_reply")).toHaveAttribute("data-duration-ms", "120000", { timeout: 8_000 });
    await drawer.getByRole("button", { name: "Open Swimlanes & Billing" }).click();
    await expect(page).toHaveURL(/view=swimlanes/);

    const frontOnly = timeline.getByRole("checkbox", { name: "Active Front only" });
    const hideFinished = timeline.getByRole("checkbox", { name: "Hide finished" });
    await frontOnly.click();
    await expect(frontOnly).toBeChecked();
    await expect(lane(active)).toBeVisible();
    await expect(lane(historical)).toHaveCount(0);
    await expect(lane(root)).toHaveCount(0);
    await expect(lane(active).locator('[data-lane-span="wait_bg"]')).toHaveCount(2);
    await frontOnly.click();
    await expect(lane(historical)).toBeVisible();
    await hideFinished.click();
    await expect(hideFinished).toBeChecked();
    await expect(lane(root)).toBeVisible();
    await expect(lane(historical)).toHaveCount(0);
    await expect(lane(terminal)).toHaveCount(0);
    await expect(lane(active).locator('[data-lane-span="wait_bg"]')).toHaveCount(1);
    await frontOnly.click();
    await expect(lane(root)).toHaveCount(0);
    await expect(lane(active)).toBeVisible();

    await lane(active).click();
    await expect(page).toHaveURL(new RegExp(`view=tree.*node=${active}`));
    await expect(card).toHaveAttribute("aria-pressed", "true");
    await expectCentered(graph, card);
    await expect(page.getByRole("heading", { name: "Deep active run" })).toBeVisible();
    await page.getByRole("button", { name: "View in swimlanes" }).click();
    await expect(page).toHaveURL(new RegExp(`view=swimlanes.*node=${active}`));
    await expect(lane(active)).toHaveAttribute("data-focused", "true");
    await expect(lane(active).locator('[data-lane-span="wait_bg"]')).toHaveCount(1);
    await expect(frontOnly).toBeChecked();
    await expect(hideFinished).toBeChecked();

    // Pan the selected node offscreen. Clicking its lane in the inline
    // drawer must center it again, even when the URL already targets it.
    await lane(active).click();
    await expectCentered(graph, card);
    await page.getByRole("tab", { name: "Overview & scheduling" }).click();
    const viewport = (await graph.boundingBox())!;
    const middleY = viewport.y + viewport.height * 0.55;
    for (let i = 0; i < 2; i++) {
      await page.mouse.move(viewport.x + viewport.width - 28, middleY);
      await page.mouse.down();
      await page.mouse.move(viewport.x + 28, middleY, { steps: 10 });
      await page.mouse.up();
    }
    expect((await card.boundingBox())!.x + (await card.boundingBox())!.width).toBeLessThan(viewport.x);
    await toggle.click();
    await lane(active).click();
    await expect(toggle).toHaveAttribute("aria-expanded", "false");
    await expectCentered(graph, card);
    await expect(page.getByRole("tab", { name: "Node conversation" })).toHaveAttribute("aria-selected", "true");
    console.log(`Folded drawer ${foldedHeight}px. Eight states accounted for 540,000 ms before the live append.`);
  } finally {
    await db.end();
    await api.authedFetch(base, { method: "DELETE" });
    await api.cleanup();
  }
});

async function expectCentered(graph: Locator, card: Locator) {
  await expect.poll(async () => {
    const canvas = (await graph.boundingBox())!;
    const hud = (await graph.locator("[data-front-hud]").boundingBox())!;
    const node = (await card.boundingBox())!;
    const openHeight = Math.max(hud.y - canvas.y - 12, canvas.height / 2);
    return Math.max(
      Math.abs(node.x + node.width / 2 - (canvas.x + canvas.width / 2)),
      Math.abs(node.y + node.height / 2 - (canvas.y + openHeight / 2)),
    );
  }).toBeLessThan(4);
}
