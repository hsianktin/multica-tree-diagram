import "./env";

import { expect, test, type Locator } from "@playwright/test";
import pg from "pg";
import { createTestApi } from "./helpers";

async function readingAnchor(list: Locator) {
  return list.evaluate((node) => {
    const top = node.getBoundingClientRect().top;
    const row = Array.from(node.querySelectorAll<HTMLElement>("[data-conversation-row]"))
      .find((item) => item.getBoundingClientRect().bottom > top);
    return row ? { key: row.dataset.conversationRow, offset: Math.max(0, top - row.getBoundingClientRect().top) } : null;
  });
}

// How far the anchored row moved. Asking which row is topmost instead fails on a
// 3px shift when the anchor sits at a row's last pixels.
async function anchorShift(list: Locator, anchor: { key?: string; offset: number }) {
  return list.evaluate((node, { key, offset }) => {
    const row = Array.from(node.querySelectorAll<HTMLElement>("[data-conversation-row]"))
      .find((item) => item.dataset.conversationRow === key);
    return row ? Math.abs(node.getBoundingClientRect().top - row.getBoundingClientRect().top - offset) : Infinity;
  }, anchor);
}

test("floating and full Chat share the session, draft and reading anchor", async ({ page }) => {
  const api = await createTestApi();
  const workspace = (await api.getWorkspaces())[0]!;
  api.setWorkspaceId(workspace.id);
  api.setWorkspaceSlug(workspace.slug);
  const db = new pg.Client(process.env.DATABASE_URL ?? "postgres://multica:multica@localhost:15432/multica?sslmode=disable");
  await db.connect();
  let runtimeId: string | undefined;
  let agentId: string | undefined;
  let sessionId: string | undefined;
  try {
    const user = (await db.query<{ id: string }>('SELECT id::text FROM "user" WHERE email=$1', [api.getEmail()])).rows[0]!;
    runtimeId = (await db.query<{ id: string }>(`INSERT INTO agent_runtime
      (workspace_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at)
      VALUES ($1, 'Chat continuity', 'cloud', 'e2e', 'online', 'E2E', '{}'::jsonb, now()) RETURNING id::text`, [workspace.id])).rows[0]!.id;
    agentId = (await db.query<{ id: string }>(`INSERT INTO agent
      (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
      VALUES ($1, 'Continuity assistant', '', '', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3) RETURNING id::text`, [workspace.id, runtimeId, user.id])).rows[0]!.id;
    const response = await api.authedFetch("/api/chat/sessions", { method: "POST", body: JSON.stringify({ agent_id: agentId, title: "Continuity conversation" }) });
    expect(response.ok).toBeTruthy();
    sessionId = (await response.json() as { id: string }).id;
    await db.query(`INSERT INTO chat_message (chat_session_id, role, content, created_at)
      SELECT $1, 'user', 'Reading row ' || n || E'\n\nAnother line for reading continuity.', now() + n * interval '1 second'
      FROM generate_series(1, 35) n`, [sessionId]);

    const token = api.getToken()!;
    await page.addInitScript(({ token, slug, session }) => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem(`multica:chat:activeSessionId:${slug}`, session);
      localStorage.setItem("multica:chat:isOpen", "true");
    }, { token, slug: workspace.slug, session: sessionId });
    await page.setViewportSize({ width: 1440, height: 960 });
    await page.goto(`/${workspace.slug}/issues`, { waitUntil: "domcontentloaded" });
    const openFull = page.getByRole("button", { name: "Open in Chat", exact: true });
    const list = page.locator("[data-tab-scroll-root]").filter({ has: page.locator("[data-conversation-row]") });
    const composer = page.locator(".ProseMirror[contenteditable=true]");
    await expect(openFull).toHaveCount(1, { timeout: 30000 });
    await expect(list).toContainText("Reading row 35", { timeout: 30000 });
    const distanceFromBottom = () => list.evaluate((node) => node.scrollHeight - node.scrollTop - node.clientHeight);
    await expect.poll(distanceFromBottom).toBeLessThan(10);
    await list.hover();
    await expect.poll(async () => {
      const distance = await distanceFromBottom();
      if (distance <= 200) await page.mouse.wheel(0, -650);
      return distance;
    }, { timeout: 15000 }).toBeGreaterThan(200);
    const anchor = await readingAnchor(list);
    expect(anchor?.key).toBeTruthy();
    await composer.fill("Half a thought from the floating window");
    await openFull.click();
    await expect(page).toHaveURL(new RegExp(`/chat\\?session=${sessionId}$`), { timeout: 60000 });
    await expect(openFull).toHaveCount(0);
    await expect(composer).toContainText("Half a thought from the floating window", { timeout: 30000 });
    await expect.poll(() => anchorShift(list, anchor!), { timeout: 15000 }).toBeLessThan(12);

    await page.getByRole("link", { name: "Issues", exact: true }).click();
    await expect(openFull).toHaveCount(1, { timeout: 30000 });
    await expect(composer).toContainText("Half a thought from the floating window", { timeout: 30000 });
    await page.getByRole("link", { name: "Chat", exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/chat\\?session=${sessionId}$`), { timeout: 60000 });
    await expect(openFull).toHaveCount(0);
    await expect(composer).toContainText("Half a thought from the floating window", { timeout: 30000 });
    await expect.poll(() => anchorShift(list, anchor!), { timeout: 15000 }).toBeLessThan(12);
  } finally {
    if (sessionId) {
      await db.query("DELETE FROM chat_message WHERE chat_session_id=$1", [sessionId]);
      await db.query("DELETE FROM chat_session WHERE id=$1", [sessionId]);
    }
    if (agentId) await db.query("DELETE FROM agent WHERE id=$1", [agentId]);
    if (runtimeId) await db.query("DELETE FROM agent_runtime WHERE id=$1", [runtimeId]);
    await db.end();
  }
});
