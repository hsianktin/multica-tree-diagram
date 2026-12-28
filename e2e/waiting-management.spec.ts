import { expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}
test.use({ locale: "en-US", viewport: { width: 390, height: 844 } });

test("manage subscription and retry from the narrow workspace status bar", async ({ page }, info) => {
  test.setTimeout(240_000);
  if (!process.env.DATABASE_URL) throw new Error("Use a disposable replay database");
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  const user = await api.login(`wait-${suffix}@multica.ai`, "Wait reviewer");
  const ws = await api.ensureWorkspace("Waiting", "wait-" + suffix);
  await api.markUserOnboarded();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  try {
    const projectResponse = await api.authedFetch("/api/projects", {
      method: "POST", body: JSON.stringify({ title: "Waiting project", mode: "development" }),
    });
    expect(projectResponse.ok).toBe(true);
    const project = await projectResponse.json();
    const agent = await api.seedProjectManager(project.id);
    const issue = await api.createIssue("Quota wait", { project_id: project.id, status: "in_progress" });
    const retryIssue = await api.createIssue("Retry wait", { project_id: project.id, status: "in_progress" });
    const subscription = crypto.randomUUID();
    await db.query(
      `INSERT INTO event_subscription(id,workspace_id,creator_user_id,agent_id,issue_id,condition,resource_key,next_check_at,priority)
       VALUES ($1,$2,$3,$4,$5,'{"kind":"quota.available","provider":"codex","min_remaining":20}','quota:e2e',now()+interval '1 hour',1)`,
      [subscription, ws.id, user.user.id, agent.id, issue.id],
    );
    const parent = await db.query<{ id: string }>(
      "INSERT INTO agent_task_queue(agent_id,runtime_id,issue_id,status,failure_reason,completed_at) SELECT id,runtime_id,$2,'failed','agent_error.provider_quota_limit',now() FROM agent WHERE id=$1 RETURNING id",
      [agent.id, retryIssue.id],
    );
    const retry = await db.query<{ id: string }>(
      "INSERT INTO agent_task_queue(agent_id,runtime_id,issue_id,status,retry_of_task_id,fire_at,priority) SELECT id,runtime_id,$2,'deferred',$3,now()+interval '1 hour',2 FROM agent WHERE id=$1 RETURNING id",
      [agent.id, retryIssue.id, parent.rows[0].id],
    );
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto("/" + ws.slug + "/inbox", { timeout: 180_000 });
    await page.getByTestId("agent-status-bar").click({ timeout: 120_000 });
    const panel = page.locator('[data-slot="popover-content"]').filter({ hasText: "Quota wait" });
    await expect(panel).toBeVisible();
    const row = panel.getByRole("listitem").filter({ hasText: "Quota wait" });
    await row.getByRole("combobox", { name: "Priority" }).selectOption("urgent");
    await expect.poll(async () => (await db.query("SELECT priority FROM event_subscription WHERE id=$1", [subscription])).rows[0]?.priority).toBe(4);
    const retryRow = panel.getByRole("listitem").filter({ hasText: "Retry wait" });
    await retryRow.getByRole("combobox", { name: "Priority" }).selectOption("high");
    await expect.poll(async () => (await db.query("SELECT priority FROM agent_task_queue WHERE id=$1", [retry.rows[0].id])).rows[0]?.priority).toBe(3);
    await panel.screenshot({ path: info.outputPath("waiting-management-narrow.png") });
    await row.getByRole("link").click();
    await expect(page).toHaveURL(new RegExp("/issues/" + issue.identifier + "$"), { timeout: 180_000 });
    const issueWait = page.getByRole("button", { name: /Resource waits.*Waiting for Codex quota/ }).first();
    await issueWait.click({ timeout: 120_000 });
    const issuePopover = page.locator('[data-slot="popover-content"]').filter({ hasText: "Waiting for Codex quota" });
    await issuePopover.getByRole("combobox", { name: "Priority" }).selectOption("medium");
    await expect.poll(async () => (await db.query("SELECT priority FROM event_subscription WHERE id=$1", [subscription])).rows[0]?.priority).toBe(2);
    await issuePopover.screenshot({ path: info.outputPath("waiting-management-issue.png") });
    await page.goto("/" + ws.slug + "/inbox", { timeout: 180_000 });
    await page.getByTestId("agent-status-bar").click({ timeout: 120_000 });

    page.once("dialog", async (dialog) => {
      expect(dialog.message()).toBe("Cancel all 2 manageable waiting events?");
      await dialog.accept();
    });
    await panel.getByRole("button", { name: "Cancel all manageable waits" }).click();
    await expect.poll(async () => (await db.query("SELECT status FROM event_subscription WHERE id=$1", [subscription])).rows[0]?.status).toBe("cancelled");
    await expect.poll(async () => (await db.query("SELECT status FROM agent_task_queue WHERE id=$1", [retry.rows[0].id])).rows[0]?.status).toBe("cancelled");
    await expect(page.getByRole("listitem").filter({ hasText: "Retry wait" })).toHaveCount(0);
  } finally {
    await db.end();
    await api.cleanup();
  }
});
