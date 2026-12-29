import { test, expect, type Page, type BrowserContext } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

test.use({ locale: "en-US" });

test("comment delivery reflects private agent admission and queued follow-ups", async ({ browser }, info) => {
  test.setTimeout(300_000);
  const suffix = crypto.randomUUID().slice(0, 8);
  const owner = new TestApiClient();
  const denied = new TestApiClient();
  const granted = new TestApiClient();
  const ownerUser = (await owner.login(`delivery-owner-${suffix}@multica.ai`, "Agent owner")).user;
  const workspace = await owner.ensureWorkspace("Delivery matrix", `delivery-${suffix}`);
  const deniedUser = (await denied.login(`delivery-denied-${suffix}@multica.ai`, "Uninvited member")).user;
  const grantedUser = (await granted.login(`delivery-granted-${suffix}@multica.ai`, "Specific member")).user;
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  const contexts: BrowserContext[] = [];
  try {
    for (const [api, user] of [[denied, deniedUser], [granted, grantedUser]] as const) {
      await db.query("INSERT INTO member (workspace_id,user_id,role) VALUES ($1,$2,'member')", [workspace.id, user.id]);
      api.setWorkspaceId(workspace.id);
      api.setWorkspaceSlug(workspace.slug);
    }
    for (const api of [owner, denied, granted]) await api.markUserOnboarded();
    const { rows: [agent] } = await db.query(`
      WITH runtime AS (
        INSERT INTO agent_runtime (workspace_id,name,runtime_mode,provider,status,visibility,owner_id,device_info)
        VALUES ($1,'Synthetic delivery runtime','cloud','e2e_delivery','online','private',$2,'') RETURNING id
      )
      INSERT INTO agent (workspace_id,name,description,runtime_mode,runtime_config,visibility,permission_mode,owner_id,runtime_id)
      SELECT $1,'MatrixAgent','', 'cloud','{}','private','private',$2,id FROM runtime RETURNING id
    `, [workspace.id, ownerUser.id]);
    const issue = await owner.createIssue("Comment delivery matrix", { status: "backlog", assignee_type: "agent", assignee_id: agent.id, suppress_run: true });
    const route = `/${workspace.slug}/issues/${issue.identifier}`;
    async function open(api: TestApiClient, width: number) {
      const context = await browser.newContext({ viewport: { width, height: 900 }, locale: "en-US" });
      contexts.push(context);
      const page = await context.newPage();
      await page.addInitScript((token) => {
        if (token) localStorage.setItem("multica_token", token);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.goto(new URL(route, String(info.project.use.baseURL)).href, { timeout: 180_000, waitUntil: "domcontentloaded" });
      await expect(page.getByTestId("comment-composer-shell")).toBeVisible({ timeout: 120_000 });
      return page;
    }
    async function post(page: Page, text: string, expected: string, mention = false) {
      const composer = page.getByTestId("issue-comment-composer");
      const shell = page.getByTestId("comment-composer-shell");
      if (await shell.isVisible()) await shell.click();
      const editor = composer.locator(".ProseMirror[contenteditable=true]");
      await editor.click();
      if (mention) {
        await page.keyboard.type("@MatrixAgent");
        await page.getByRole("button", { name: /MatrixAgent.*Agent/i }).click();
        await page.keyboard.type(text);
      } else await editor.fill(text);
      const preview = expected === "blocked" ? /No permission|Not found or no permission/ : /Will start when sent/;
      await expect(composer.getByText(preview).first()).toBeVisible({ timeout: 15_000 });
      if (expected === "blocked") {
        if (text === "Denied plain comment") {
          // A changed signature keeps the previous chip while checking the real server.
          let releasePreview!: () => void;
          const previewGate = new Promise<void>((resolve) => { releasePreview = resolve; });
          await page.route("**/comments/trigger-preview", async (route) => {
            const response = await route.fetch();
            if (route.request().postData()?.includes("#+1h")) await previewGate;
            await route.fulfill({ response });
          });
          await editor.fill(text + " #+1h");
          const rechecking = composer.getByTitle("Rechecking…");
          await expect(rechecking).toBeVisible();
          try {
            const bounds = await rechecking.boundingBox();
            expect(bounds).not.toBeNull();
            expect(bounds!.x).toBeGreaterThanOrEqual(0);
            expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(390);
            const clipped = await rechecking.locator("span").evaluate(el => el.scrollWidth > el.clientWidth);
            expect(clipped).toBe(false);
            await page.screenshot({ path: info.outputPath("narrow-rechecking.png") });
          } finally {
            releasePreview();
          }
          await editor.fill(text);
          await expect(rechecking).toBeHidden();
          await expect(composer.getByText(preview).first()).toBeVisible();
        }
        await composer.getByRole("button", { name: preview }).click();
        await expect(page.getByText(/Access → Specific people/)).toBeVisible();
        await page.screenshot({ path: info.outputPath("narrow-denial-guidance.png") });
        await page.keyboard.press("Escape");
      }
      const response = page.waitForResponse(r => r.url().endsWith("/comments") && r.request().method() === "POST");
      await composer.getByRole("button", { name: "Send", exact: true }).click();
      const saved = await response;
      expect(saved.status()).toBe(201);
      const comment = await saved.json();
      expect(comment.trigger_outcomes).toMatchObject([{ target_type: "agent", target_id: agent.id, status: expected }]);
      if (mention) expect(comment.content).toContain(`mention://agent/${agent.id}`);
      const card = page.locator(`#comment-${comment.id}`);
      await expect(card).toContainText(text);
      await expect(card.getByTestId("comment-delivery")).toContainText(expected === "blocked" ? "Not started" : expected === "coalesced" ? /Added to a queued run|Queued/ : "Queued");
      return comment;
    }
    async function tasks() {
      return (await db.query("SELECT id,status,trigger_comment_id FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 ORDER BY created_at", [issue.id, agent.id])).rows;
    }

    const deniedPage = await open(denied, 390);
    const refused = await post(deniedPage, "Denied plain comment", "blocked");
    expect(await tasks()).toHaveLength(0);
    await deniedPage.reload();
    await expect(deniedPage.locator(`#comment-${refused.id}`)).toContainText("Saved · no agent run recorded");
    const ownerPage = await open(owner, 1200);
    await post(ownerPage, "Owner plain comment", "queued");
    expect(await tasks()).toHaveLength(1);

    const grant = await owner.authedFetch(`/api/agents/${agent.id}`, {
      method: "PUT", body: JSON.stringify({ permission_mode: "public_to", invocation_targets: [{ target_type: "member", target_id: grantedUser.id }] }),
    });
    expect(grant.ok, await grant.text()).toBe(true);
    const grantedPage = await open(granted, 1200);
    const folded = await post(grantedPage, "Granted mention", "coalesced", true);
    const [task] = await tasks();
    expect(await tasks()).toHaveLength(1);
    expect(task.trigger_comment_id).toBe(folded.id);
    await db.query("UPDATE agent_task_queue SET status='running', started_at=now(), delivered_comment_ids=ARRAY[trigger_comment_id] WHERE id=$1", [task.id]);
    await post(deniedPage, "Denied while running", "blocked");
    expect(await tasks()).toHaveLength(1);
    await post(grantedPage, "Granted while running", "queued");
    const successor = await post(grantedPage, "Follow up again", "coalesced");
    expect((await tasks()).map(t => t.status)).toEqual(["running", "queued"]);
    await grantedPage.reload();
    await expect(grantedPage.locator(`#comment-${successor.id}`).getByTestId("comment-delivery")).toContainText("Queued");
    await grantedPage.screenshot({ path: info.outputPath("reloaded-queue.png") });
  } finally {
    for (const context of contexts) await context.close();
    await owner.cleanup();
    await db.end();
  }
});
