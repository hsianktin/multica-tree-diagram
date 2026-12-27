import { expect, test, type Page } from "@playwright/test";
import pg from "pg";
import { createTestApi, loginAsDefault } from "./helpers";
import type { TestApiClient } from "./fixtures";

// The issue page, the inbox and deep links all open the same conversation.
test.describe("Issue chat view", () => {
  let api: TestApiClient;
  let issue: { id: string; identifier: string };
  let slug: string;
  let ids: string[];

  const post = async (content: string, parent_id?: string) => {
    const res = await api.authedFetch(`/api/issues/${issue.id}/comments`, {
      method: "POST",
      body: JSON.stringify({ content, ...(parent_id && { parent_id }) }),
    });
    expect(res.status).toBe(201);
    return (await res.json()).id as string;
  };
  const fromEnd = (page: Page) =>
    page.getByRole("log").evaluate((el) => el.scrollHeight - el.scrollTop - el.clientHeight);
  const row = (page: Page, id: string) => page.locator(`#comment-${id}`);
  const topOf = async (page: Page, id: string) => (await row(page, id).boundingBox())!.y;

  test.beforeEach(async ({ page }) => {
    test.setTimeout(150_000);
    api = await createTestApi();
    issue = await api.createIssue("Chat view " + Date.now(), { description: "What this issue asks for." });
    ids = [];
    for (let i = 0; i < 90; i++) ids.push(await post(`Message ${i}\n\nSecond paragraph of ${i}.`));
    slug = await loginAsDefault(page);
  });
  test.afterEach(async () => api?.cleanup());

  test("opens at the newest message and keeps older ones on demand", async ({ page }) => {
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await expect(row(page, ids[89]!)).toBeInViewport({ timeout: 30_000 });
    expect(await fromEnd(page)).toBeLessThan(24);
    await expect(row(page, ids[0]!)).toHaveCount(0);

    // Live: a message from elsewhere lands at the bottom, in view.
    const live = await post("A live message");
    await expect(row(page, live)).toBeInViewport({ timeout: 10_000 });

    // Reading back: revealing older messages does not move what is on screen.
    const earlier = page.getByRole("button", { name: /^(Show earlier|Load previous)/ }).first();
    while ((await row(page, ids[0]!).count()) === 0) {
      await page.getByRole("log").evaluate((el) => { el.scrollTop = 0; });
      const first = (await page.locator('li[id^="comment-"]').first().getAttribute("id"))!.slice("comment-".length);
      const before = await topOf(page, first);
      await earlier.click();
      await expect(page.locator('li[id^="comment-"]').first()).not.toHaveAttribute("id", `comment-${first}`);
      await page.waitForTimeout(400);
      expect(Math.abs((await topOf(page, first)) - before)).toBeLessThan(8);
    }

    // Away from the end, new messages wait behind a button.
    const later = await post("Another live message");
    await expect(row(page, later)).toHaveCount(1, { timeout: 10_000 });
    await expect(row(page, later)).not.toBeInViewport();
    await page.getByRole("button", { name: "Jump to latest" }).click();
    await expect(row(page, later)).toBeInViewport();
  });

  test("keeps the first visible comment in place when paging after deletion", async ({ page }) => {
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await expect(row(page, ids[89]!)).toBeInViewport({ timeout: 30_000 });

    // Crossing back to 60 loaded messages reveals the whole page. The next
    // fetch must not briefly shrink it to the default 40 and lose the anchor.
    const live = await post("Temporary message");
    await expect(row(page, live)).toBeInViewport({ timeout: 10_000 });
    await row(page, live).getByRole("button", { name: "Comment actions" }).click();
    await page.getByRole("menuitem", { name: "Delete" }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
    await expect(row(page, live)).toHaveCount(0);
    await expect.poll(() => fromEnd(page)).toBeLessThan(24);

    await page.getByRole("log").evaluate((el) => { el.scrollTop = 0; });
    const first = ids[30]!;
    await expect(row(page, first)).toBeInViewport();
    const before = await topOf(page, first);
    await page.getByRole("button", { name: "Load previous conversation" }).click();
    await expect(row(page, ids[0]!)).toHaveCount(1);
    // Match the existing history check after the new rows finish settling.
    await page.waitForTimeout(400);
    const drift = Math.abs((await topOf(page, first)) - before);
    expect(drift).toBeLessThan(8);
  });

  test("lands a comment link on an unloaded message", async ({ page }) => {
    await page.goto(`/${slug}/issues/${issue.identifier}#comment-${ids[2]}`);
    await expect(row(page, ids[2]!)).toBeInViewport({ timeout: 45_000 });
    await page.waitForTimeout(1_000);
    await expect(row(page, ids[2]!)).toBeInViewport();
  });

  test("follows a reply fragment to older history in place", async ({ page }) => {
    const reply = await post(
      `Reply [earlier comment](#comment-${ids[1]}) · [Docs](https://example.org/docs)\n\n` +
      `[${"long label ".repeat(9)}](/projects)`,
    );
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    const link = row(page, reply).getByRole("link", { name: "earlier comment" });
    await expect(link).toBeInViewport({ timeout: 30_000 });
    await expect(link).toHaveAttribute("href", `/${slug}/issues/${issue.identifier}#comment-${ids[1]}`);
    await expect(row(page, ids[1]!)).toHaveCount(0);
    await expect(link).toHaveCSS("text-decoration-line", "none");
    await expect(row(page, reply).getByRole("link", { name: "Docs" })).toHaveAttribute("href", "https://example.org/docs");
    await page.setViewportSize({ width: 390, height: 830 });
    const content = row(page, reply).locator(".rich-text-editor").first();
    await expect.poll(() => content.evaluate((el) => el.scrollWidth - el.clientWidth)).toBe(0);
    await link.focus();
    await link.press("Enter");
    await expect(row(page, ids[1]!)).toBeInViewport();
    expect(page.context().pages()).toHaveLength(1);
  });

  // A click inside the app changes the URL without a page load.
  test("lands comment links clicked in another issue and in the same one", async ({ page }) => {
    const link = (n: number, segment = issue.identifier) => `/${slug}/issues/${segment}#comment-${ids[n]}`;
    const other = await api.createIssue("Holds links " + Date.now());
    const res = await api.authedFetch(`/api/issues/${other.id}/comments`, {
      method: "POST",
      body: JSON.stringify({ content: `[by key](${link(2)}) and [by id](${link(4, issue.id)})` }),
    });
    expect(res.status).toBe(201);
    const inner = await post(`[same issue](${link(6)})`);

    // Already read once: its rows are cached when the link opens it.
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await expect(row(page, inner)).toBeInViewport({ timeout: 30_000 });
    for (const [name, n] of [["by key", 2], ["by id", 4]] as const) {
      await page.getByRole("link", { name: "Issues", exact: true }).first().click();
      await page.getByText("Holds links").first().click();
      await page.getByRole("log").getByRole("link", { name }).click({ timeout: 30_000 });
      await expect(row(page, ids[n]!)).toBeInViewport({ timeout: 45_000 });
      await expect(page).toHaveURL(new RegExp(`${issue.identifier}#comment-${ids[n]}$`));
    }
    await page.reload();
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await row(page, inner).getByRole("link", { name: "same issue" }).click({ timeout: 30_000 });
    await expect(row(page, ids[6]!)).toBeInViewport({ timeout: 45_000 });
  });

  test("replies from the main composer and keeps the issue's properties beside the chat", async ({ page }) => {
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    const target = row(page, ids[88]!);
    await target.getByRole("button", { name: "Reply" }).click({ timeout: 30_000 });
    const composer = page.getByTestId("issue-comment-composer");
    const editor = composer.locator(".ProseMirror");
    await expect(target.locator(".ProseMirror")).toHaveCount(0);
    await expect(composer.locator("blockquote")).toContainText("Message 88");
    await expect(editor).toBeFocused();
    await page.keyboard.type("Answering this one");
    await composer.getByRole("button", { name: "Cancel", exact: true }).click();
    await expect(composer.locator("blockquote")).toHaveCount(0);
    await expect(editor).toContainText("Answering this one");

    await target.getByText("Second paragraph of 88.", { exact: true }).evaluate((el) => {
      const range = document.createRange();
      range.selectNodeContents(el);
      window.getSelection()!.removeAllRanges();
      window.getSelection()!.addRange(range);
    });
    await target.getByRole("button", { name: "Reply" }).click();
    await expect(composer.locator("blockquote")).toHaveText("Second paragraph of 88.");
    await expect(editor).toBeFocused();
    const sent = page.waitForResponse((response) =>
      response.url().endsWith(`/api/issues/${issue.id}/comments`) && response.request().method() === "POST",
    );
    await page.keyboard.press("ControlOrMeta+Enter");
    expect(await (await sent).json()).toMatchObject({
      parent_id: ids[88],
      content: "Answering this one\n\n> Second paragraph of 88.",
    });
    const reply = page.locator('li[id^="comment-"]').last();
    await expect(reply).toContainText("Answering this one");
    await expect(reply.locator("blockquote")).toHaveText("Second paragraph of 88.");
    await expect(composer.locator("blockquote")).toHaveCount(0);
    await expect(reply).toBeInViewport();
    await reply.getByRole("button", { name: /Message 88/ }).click();
    await expect(target).toBeInViewport();

    for (const name of ["Properties", "Description", "Details"])
      await expect(page.getByRole("button", { name, exact: true })).toBeVisible();
  });

  test("opens the same chat from the inbox", async ({ page }) => {
    const me = await (await api.authedFetch("/api/me")).json();
    const { workspace_id } = await (await api.authedFetch(`/api/issues/${issue.id}`)).json();
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      await db.query(
        `INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, issue_id, title, actor_type, actor_id)
         VALUES ($1, 'member', $2, 'new_comment', $3, 'Inbox chat', 'member', $2)`,
        [workspace_id, me.id, issue.id],
      );
    } finally {
      await db.end();
    }
    await page.goto(`/${slug}/inbox?issue=${issue.id}`);
    await expect(row(page, ids[89]!)).toBeInViewport({ timeout: 30_000 });
    await expect(page.getByTestId("comment-composer-shell")).toBeVisible();
  });

  test("reaches status and assignee from the panel on a phone", async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/${slug}/issues/${issue.identifier}`);
    await expect(row(page, ids[89]!)).toBeInViewport({ timeout: 30_000 });
    await page.getByRole("button", { name: "Show issue details" }).click();
    const panel = page.getByRole("dialog");
    for (const label of ["Status", "Assignee"]) await expect(panel.getByText(label, { exact: true })).toBeInViewport();
  });
});
