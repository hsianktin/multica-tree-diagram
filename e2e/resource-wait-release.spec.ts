import { createHash, randomBytes } from "node:crypto";
import { execFileSync } from "node:child_process";
import { expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}
test.use({ locale: "en-US", viewport: { width: 390, height: 844 } });

test("task-token resource waits reach Home and survive a failed refresh", async ({ page }) => {
  test.setTimeout(120_000);
  const dbURL = process.env.DATABASE_URL;
  const cli = process.env.MULTICA_TEST_CLI;
  const apiURL = process.env.NEXT_PUBLIC_API_URL;
  if (!dbURL || !cli || !apiURL || new URL(dbURL).port !== "15432" || !new URL(dbURL).pathname.startsWith("/multica_wait_")) {
    throw new Error("Use an isolated deployment database and the candidate CLI");
  }
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`wait-release-${suffix}@multica.ai`, "Wait reviewer");
  const ws = await api.ensureWorkspace("Wait release", `wait-${suffix}`);
  await api.markUserOnboarded();
  const db = new pg.Client({ connectionString: dbURL });
  await db.connect();
  let project: string | undefined;
  let task: string | undefined;
  let subscription: string | undefined;
  try {
    const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Resource wait project", mode: "development" }) });
    expect(response.ok, await response.clone().text()).toBeTruthy();
    project = (await response.json()).id;
    const agent = await api.seedProjectManager(project!);
    const issue = await api.createIssue("Waiting for an authorized runtime", { project_id: project, status: "backlog" });
    const token = `mat_${randomBytes(20).toString("hex")}`;
    const { rows: [record] } = await db.query<{ task: string; runtime: string }>(`
      WITH task AS (
        INSERT INTO agent_task_queue (agent_id,runtime_id,issue_id,status,priority,originator_user_id,accountable_user_id,originator_source)
        SELECT id,runtime_id,$2,'running',0,owner_id,owner_id,'direct_human' FROM agent WHERE id=$1 AND workspace_id=$3
        RETURNING id, runtime_id
      ), token AS (
        INSERT INTO task_token (task_id,agent_id,workspace_id,user_id,token_hash,expires_at)
        SELECT id,$1,$3,$4,$5,now()+interval '10 minutes' FROM task RETURNING task_id
      ) SELECT task.id AS task, task.runtime_id AS runtime FROM task JOIN token ON token.task_id=task.id`,
      [agent.id, issue.id, ws.id, agent.owner_id, createHash("sha256").update(token).digest("hex")]);
    task = record.task;
    await db.query("UPDATE agent_runtime SET status='offline' WHERE id=$1", [record.runtime]);
    const env = {
      PATH: process.env.PATH,
      HOME: process.env.HOME,
      MULTICA_TOKEN: token,
      MULTICA_AGENT_ID: agent.id,
      MULTICA_TASK_ID: task,
      MULTICA_WORKSPACE_ID: ws.id,
      MULTICA_SERVER_URL: apiURL,
      MULTICA_ISSUE_ID: issue.id,
    };
    const invoke = (...args: string[]) => JSON.parse(execFileSync(cli, ["event", ...args], { env, encoding: "utf8" }));
    subscription = invoke("subscribe", "runtime.online", "--runtime-id", record.runtime, "--idempotency-key", "release-wait").id;
    expect(subscription).toBeTruthy();
    const actual = invoke("waiting");
    expect(actual).toEqual(expect.arrayContaining([expect.objectContaining({ id: subscription, project_id: project, issue_id: issue.id, since: expect.any(String) })]));
    const coordination = JSON.parse(execFileSync(cli, ["project", "coordination", project!, "--all"], { env, encoding: "utf8" }));
    expect(coordination).toEqual(expect.objectContaining({ mode: "development", window: "24h", summary: expect.any(Object), exchanges: expect.any(Array), truncated: expect.any(Boolean), restricted: expect.any(Boolean) }));

    await page.addInitScript((value) => {
      if (value) localStorage.setItem("multica_token", value);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${ws.slug}/home`);
    const home = page.getByTestId("workspace-home");
    const panel = home.getByRole("button", { name: /Resource waits/ });
    await expect(panel).toBeVisible({ timeout: 30_000 });
    await expect(panel).toHaveAttribute("aria-expanded", "false");
    await panel.click();
    await expect(home.getByText(/Waiting for runtime/)).toBeVisible();

    await page.route("**/api/events/waiting", (route) => route.fulfill({ json: [...actual, { id: "malformed" }] }));
    await home.getByRole("button", { name: "Refresh" }).click();
    await expect(home.getByText("Some waiting records could not be read.")).toBeVisible();
    await expect(home.getByText(/Waiting for runtime/)).toBeVisible();
    await page.unroute("**/api/events/waiting");
    await page.route("**/api/events/waiting", (route) => route.fulfill({ status: 500, json: { error: "synthetic failure" } }));
    await home.getByRole("button", { name: "Refresh" }).click();
    await expect(home.getByText(/Waiting status temporarily unavailable/)).toBeVisible();
    await expect(home.getByText(/Waiting for runtime/)).toBeVisible();
    await page.unroute("**/api/events/waiting");
    expect(invoke("cancel", subscription!).status).toBe("cancelled");
    await home.getByRole("button", { name: "Refresh" }).click();
    await expect(panel).toHaveCount(0);
  } finally {
    if (subscription) await db.query("DELETE FROM event_subscription WHERE id=$1", [subscription]);
    if (task) {
      await db.query("DELETE FROM task_token WHERE task_id=$1", [task]);
      await db.query("DELETE FROM agent_task_queue WHERE id=$1", [task]);
    }
    await api.cleanup();
    if (project) await api.authedFetch(`/api/projects/${project}`, { method: "DELETE" });
    await db.end();
  }
});
