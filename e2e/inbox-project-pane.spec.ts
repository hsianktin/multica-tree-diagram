import { expect as playwrightExpect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

const expect = playwrightExpect.configure({ timeout: 25_000 });

test("a manager notification opens the tree and Main Agent beside the Inbox list", async ({ page }, info) => {
  test.setTimeout(240_000);
  if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to a disposable database");
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const email = `inbox-pane-${suffix}@multica.ai`;
  await api.login(email, "Researcher");
  const workspace = await api.ensureWorkspace("Inbox pane", `inbox-pane-${suffix}`);
  await api.markUserOnboarded();
  async function post<T>(path: string, body: object): Promise<T> {
    const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify(body) });
    expect(response.status, path).toBe(201);
    return response.json();
  }

  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  try {
    const { id } = await post<{ id: string }>("/api/projects", { title: "Pausing model", mode: "development" });
    const blocked = await api.createIssue("Collect the traces", { project_id: id, status: "blocked" });
    const idle = await api.createIssue("Fit the hazard", { project_id: id, status: "in_progress" });
    const switched = await api.authedFetch(`/api/projects/${id}`, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
    expect(switched.status).toBe(200);
    const { node: root } = await post<{ node: { id: string } }>(`/api/projects/${id}/nodes`, { title: "Pausing sets the flux" });
    const branch = async (title: string, issue_id: string) => (await post<{ node: { id: string } }>(
      `/api/projects/${id}/nodes/${root.id}/branches`, { title, relation_type: "AND", issue_id })).node.id;
    const blockedNode = await branch("Traces resolve the pauses", blocked.id);
    const idleNode = await branch("The hazard is constant", idle.id);
    await db.query("UPDATE proposition_nodes SET status = 'running' WHERE project_id = $1", [id]);
    await api.seedProjectManager(id);
    const { rows: [manager] } = await db.query<{ issue: string }>("SELECT manager_issue_id AS issue FROM project WHERE id = $1", [id]);
    await db.query(`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, issue_id, title, details)
      SELECT $1, 'member', id, 'new_comment', $2, 'Main Agent replied', jsonb_build_object('manager_project_id', $3::text)
      FROM "user" WHERE email = $4`, [workspace.id, manager!.issue, id, email]);

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    const inbox = `/${workspace.slug}/inbox`;
    const row = page.getByText("Main Agent replied").or(page.locator("[data-inbox-row]")).first();
    const split = page.locator("[data-tree-split]");
    const node = (nodeId: string) => page.locator(`[data-proposition-id="${nodeId}"]`);

    await page.setViewportSize({ width: 1720, height: 960 });
    await page.goto(`${inbox}?issue=${manager!.issue}`, { waitUntil: "domcontentloaded" });
    await expect(split).toHaveAttribute("data-tree-split", "horizontal", { timeout: 90_000 });
    expect(new URL(page.url()).pathname).toBe(inbox);
    await expect(node(blockedNode)).toHaveAttribute("data-work-state", "blocked");
    await expect(node(idleNode)).toHaveAttribute("data-work-state", "idle");
    await expect(node(root.id)).not.toHaveAttribute("data-work-state", "running");
    await expect(page.getByTestId("issue-comment-composer")).toBeVisible();
    await expect(row).toBeVisible();
    const canvas = page.locator("#canvas");
    const chat = page.locator("#conversations");
    const switcher = page.locator("[data-tree-mobile-panes]");
    const treeButton = switcher.getByRole("button", { name: "Tree" });
    const chatButton = switcher.getByRole("button", { name: "Chat" });
    await expect(switcher).toHaveCount(0);
    await expect.poll(async () => {
      const [left, middle, right] = await Promise.all([row.boundingBox(), canvas.boundingBox(), chat.boundingBox()]);
      return !!left && !!middle && !!right && left.x + left.width <= middle.x &&
        middle.x + middle.width <= right.x + 1 && middle.width >= 359 && right.width >= 399;
    }).toBe(true);
    await page.screenshot({ path: info.outputPath("wide.png") });

    // A landscape tablet needs the whole height for either pane.
    await page.setViewportSize({ width: 1060, height: 662 });
    await expect(split).toHaveAttribute("data-tree-split", "single");
    await expect(row).toBeVisible();
    await expect(chatButton).toHaveAttribute("aria-pressed", "true");
    await expect(canvas).toBeHidden();
    const editor = chat.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]");
    await chat.getByTestId("comment-composer-shell").click({ timeout: 10_000 });
    await editor.fill("Compare the two estimates", { timeout: 15_000 });
    const fullHeight = async (pane: typeof chat) => {
      const [area, visible] = await Promise.all([split.boundingBox(), pane.boundingBox()]);
      return !!area && !!visible && visible.height >= area.height - 48 && visible.width >= area.width - 2;
    };
    await expect.poll(() => fullHeight(chat)).toBe(true);
    // The floating launchers must not intercept Send. Trial avoids posting.
    await chat.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true })
      .click({ trial: true, timeout: 10_000 });
    await page.screenshot({ path: info.outputPath("conversation.png") });
    await treeButton.click();
    await expect(chat).toBeHidden();
    await expect.poll(() => fullHeight(canvas)).toBe(true);
    // The nodes are framed between the canvas controls and the Front panel.
    const front = page.getByText("Active Front", { exact: true });
    for (const id of [root.id, blockedNode, idleNode]) {
      await expect.poll(async () => {
        const [box, frame, below] = await Promise.all([node(id).boundingBox(), canvas.boundingBox(), front.boundingBox()]);
        return !!box && !!frame && !!below && box.y > frame.y && box.y + box.height < below.y;
      }).toBe(true);
    }
    await page.screenshot({ path: info.outputPath("tree.png") });

    await chatButton.click();
    await expect(editor).toHaveText("Compare the two estimates");
    await page.setViewportSize({ width: 1720, height: 960 });
    await expect(switcher).toHaveCount(0);
    await expect(canvas).toBeVisible();
    await expect(editor).toHaveText("Compare the two estimates");
    await page.setViewportSize({ width: 1060, height: 662 });
    await treeButton.click();

    // Picking a node opens its conversation and keeps the Inbox open.
    await node(blockedNode).click({ timeout: 5_000 });
    await expect(chatButton).toHaveAttribute("aria-pressed", "true");
    await expect(chat).toBeVisible();
    await expect(row).toBeVisible();
    await expect(node(blockedNode)).toHaveAttribute("aria-pressed", "true");
    expect(new URL(page.url()).pathname).toBe(inbox);

    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`${inbox}?issue=${manager!.issue}`, { waitUntil: "domcontentloaded" });
    await expect(page.locator("[data-tree-mobile-panes]")).toBeVisible();
    await page.screenshot({ path: info.outputPath("phone.png") });
    await page.getByRole("button", { name: "Inbox", exact: true }).first().click();
    await expect(split).toHaveCount(0);
  } finally {
    await db.end();
    await api.cleanup();
  }
});
