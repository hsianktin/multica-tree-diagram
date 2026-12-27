import { expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient, treeDaemonHeaders } from "./fixtures";

for (const sameAgent of [true, false]) {
  test(`Research Main Chat receives explicit review and reply (same agent: ${sameAgent})`, async ({ page }, testInfo) => {
    test.setTimeout(300_000);
    if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to the disposable replay database");
    const api = new TestApiClient();
    const commentEvents = new Set<string>();
    let connected = false;
    page.on("websocket", socket => {
      if (!new URL(socket.url()).pathname.endsWith("/ws")) return;
      socket.on("framereceived", ({ payload }) => {
        const frame = JSON.parse(payload.toString());
        if (frame.type === "auth_ack" || frame.type === "subscribe_ack") connected = true;
        if (frame.type === "comment:created" && frame.payload?.comment?.id) {
          commentEvents.add(frame.payload.comment.id);
        }
      });
    });
    const suffix = Date.now().toString(36);
    await api.login(`main-delivery-${suffix}@multica.ai`, "Author");
    const workspace = await api.ensureWorkspace("Main delivery replay", `main-delivery-${suffix}`);
    await api.markUserOnboarded();
    async function request(path: string, body?: object, method = body ? "POST" : "GET", status = body ? 201 : 200) {
      const response = await api.authedFetch(path, {
        method, headers: treeDaemonHeaders, ...(body ? { body: JSON.stringify(body) } : {}),
      });
      expect(response.status, `${method} ${path}: ${await response.clone().text()}`).toBe(status);
      return response.json();
    }

    const { id } = await request("/api/projects", { title: "Author approval replay", mode: "development" });
    const project = `/api/projects/${id}`;
    const node = await api.createIssue("Manuscript node", { project_id: id, status: "backlog" });
    const worker = await api.createIssue("Independent proof review", { project_id: id, parent_issue_id: node.id, status: "backlog" });
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      await request(project, { mode: "research" }, "PUT", 200);
      await request(`${project}/nodes`, { title: "Manuscript", issue_id: node.id });
      const manager = await api.seedProjectManager(id);
      const { manager_issue_id: main } = await request(project);
      const { rows: [agent] } = await db.query("SELECT runtime_id FROM agent WHERE id=$1", [manager.id]);
      const runtime = agent.runtime_id;
      async function createAgent(name: string) {
        const { rows: [created] } = await db.query(`
          INSERT INTO agent (workspace_id, name, runtime_mode, visibility, permission_mode, owner_id, runtime_id)
          SELECT workspace_id, $2, runtime_mode, 'private', 'private', owner_id, runtime_id
          FROM agent WHERE id=$1 RETURNING id
        `, [manager.id, name]);
        return created.id as string;
      }
      const nodeManager = sameAgent ? manager.id : await createAgent("Node reviewer");
      const workerAgent = sameAgent ? manager.id : await createAgent("Proof worker");
      await db.query("UPDATE issue SET assignee_type='agent', assignee_id=$1,status='in_progress' WHERE id=$2", [nodeManager, node.id]);
      await db.query("UPDATE issue SET assignee_type='agent', assignee_id=$1,status='in_progress' WHERE id=$2", [workerAgent, worker.id]);
      const runs = (issue: string) => request(`/api/issues/${issue}/task-runs`);
      async function claim(issue: string, trigger?: string) {
        await expect.poll(async () => (await runs(issue)).filter((run: { status: string }) => run.status === "queued").length).toBe(1);
        const { task } = await request(`/api/daemon/runtimes/${runtime}/tasks/claim`, {}, "POST", 200);
        expect(task.issue_id).toBe(issue);
        if (trigger) expect(task.trigger_comment_id).toBe(trigger);
        await request(`/api/daemon/tasks/${task.id}/start`, {}, "POST", 200);
        return task.id as string;
      }
      const complete = (task: string, output: string) => request(`/api/daemon/tasks/${task}/complete`, { output }, "POST", 200);
      await request(`/api/issues/${worker.id}/comments`, { content: "Check the proof." });
      const workerTask = await claim(worker.id);
      await page.addInitScript(token => {
        if (token) localStorage.setItem("multica_token", token);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.goto(`/${workspace.slug}/projects/${id}?view=chat`, { timeout: 180_000 });
      const history = page.getByRole("log");
      await expect(history).toBeVisible({ timeout: 60_000 });
      await expect.poll(() => connected).toBe(true);
      await request(`/api/issues/${worker.id}`, { status: "in_review", suppress_run: true }, "PUT", 200);
      await complete(workerTask, "Proof checks passed.");
      const reviewTask = await claim(node.id);
      const review = "Proof review accepted. The author must sign before submission.";
      await complete(reviewTask, review);
      // The local review is not a project-level handoff.
      expect(await runs(main)).toEqual([]);
      await request(`/api/issues/${node.id}/comments`, { content: "Prepare the author approval handoff." });
      const nodeTask = await claim(node.id);
      await request(`/api/issues/${node.id}`, { status: "in_review", suppress_run: true }, "PUT", 200);
      await complete(nodeTask, review);
      await expect(history.getByText(/Research issue.*is ready for review/)).toBeVisible({ timeout: 30_000 });
      const { rows: [notice] } = await db.query("SELECT comment_id FROM decision_notice WHERE issue_id=$1 AND recipient_issue_id=$2", [node.id, main]);
      const noticeRow = history.locator(`#comment-${notice.comment_id}`);
      await expect(noticeRow).toContainText(review);
      await expect(noticeRow.getByRole("link", { name: /Manuscript node/ })).toHaveAttribute("href", `/${workspace.slug}/issues/${node.id}`);
      await expect.poll(() => commentEvents.has(notice.comment_id)).toBe(true);
      const mainTask = await claim(main, notice.comment_id);
      const reply = "Author, please confirm the manuscript before submission.";
      await complete(mainTask, reply);
      await expect(history.getByText(reply, { exact: true })).toBeVisible({ timeout: 30_000 });
      const { rows: [answer] } = await db.query("SELECT id FROM comment WHERE issue_id=$1 AND source_task_id=$2 AND author_type='agent'", [main, mainTask]);
      await expect.poll(() => commentEvents.has(answer.id)).toBe(true);
      console.log(JSON.stringify({ workerTask, reviewTask, nodeTask, mainTask, notice: notice.comment_id, reply: answer.id, realtime: true }));
      await complete(nodeTask, review);
      await expect.poll(async () => (await runs(main)).length).toBe(1);
      connected = false;
      await page.reload();
      await expect.poll(() => connected).toBe(true);
      await expect(history.getByText(reply, { exact: true })).toHaveCount(1);
      await expect(noticeRow).toHaveCount(1);
      await expect(noticeRow).toContainText(review);
      const { rows: [count] } = await db.query("SELECT count(*)::int AS count FROM decision_notice WHERE issue_id=$1 AND recipient_issue_id=$2", [node.id, main]);
      expect(count.count).toBe(1);
      const screenshot = testInfo.outputPath("main-chat-reconnected.png");
      await page.screenshot({ path: screenshot });
      await testInfo.attach("Main Chat after reconnect", { path: screenshot, contentType: "image/png" });
    } finally {
      await db.end();
      await api.cleanup();
      await api.authedFetch(project, { method: "DELETE" });
    }
  });
}
