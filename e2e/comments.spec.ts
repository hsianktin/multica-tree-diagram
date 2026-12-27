import { test, expect } from "@playwright/test";
import { createTestApi, waitForPageText } from "./helpers";
import type { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}
test.use({ locale: "en-US" });

test.describe("Comments", () => {
  let api: TestApiClient;
  let issueId: string;
  let issueTitle: string;
  let workspaceSlug: string;

  test.beforeEach(async ({ page }) => {
    api = await createTestApi();
    issueTitle = "E2E Comment Test " + Date.now();
    const issue = await api.createIssue(issueTitle);
    // The canonical route: opening by UUID redirects and remounts the composer.
    issueId = issue.identifier;
    const workspace = (await api.getWorkspaces()).find((item) => item.id === issue.workspace_id);
    expect(workspace).toBeDefined();
    workspaceSlug = workspace!.slug;
    // The mobile Issues list has different controls. Navigate directly to
    // the fixture issue rather than waiting for the desktop list's toolbar.
    const token = api.getToken();
    expect(token).toBeTruthy();
    await page.addInitScript((value) => {
      if (value) localStorage.setItem("multica_token", value);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, token);
  });

  test.afterEach(async () => {
    if (api) {
      await api.cleanup();
    }
  });

  test("can add a comment on an issue", async ({ page }) => {
    await page.goto(`/${workspaceSlug}/issues/${issueId}`, { waitUntil: "domcontentloaded" });
    await waitForPageText(page, issueTitle);

    // Wait for issue detail to load
    await expect(page.locator("text=Properties")).toBeVisible();

    // The composer renders as a static shell until clicked (readonly-first);
    // clicking it mounts and focuses the real ProseMirror editor.
    const shell = page.getByTestId("comment-composer-shell");
    await expect(shell).toBeVisible();
    await shell.click();

    // Type a comment
    const commentText = "E2E comment " + Date.now();
    const editor = page
      .locator('.ProseMirror[data-placeholder="Leave a comment..."], .ProseMirror:has([data-placeholder="Leave a comment..."])')
      .first();
    await expect(editor).toBeVisible();
    await editor.click({ force: true });
    await editor.fill(commentText);

    await page.keyboard.press("ControlOrMeta+Enter");

    // Comment should appear in the activity section
    await expect(page.locator(`text=${commentText}`)).toBeVisible({
      timeout: 5000,
    });
  });

  for (const layout of [
    { name: "desktop", width: 1200, hasTouch: false, expectedSize: "14px" },
    { name: "narrow", width: 390, hasTouch: false, expectedSize: "16px" },
    { name: "touch tablet", width: 1024, hasTouch: true, expectedSize: "16px" },
  ]) {
    test.describe(layout.name, () => {
      test.use({ viewport: { width: layout.width, height: 844 }, hasTouch: layout.hasTouch });

      test("placeholder typography stays stable while activating the comment editor", async ({ page }) => {
        await page.goto(`/${workspaceSlug}/issues/${issueId}`, { waitUntil: "domcontentloaded" });
        const shell = page.getByTestId("comment-composer-shell");
        const placeholder = shell.locator("p");
        await expect(placeholder).toHaveText("Leave a comment...");

        const before = await placeholder.evaluate((element) => {
          const style = getComputedStyle(element);
          return { fontSize: style.fontSize, lineHeight: style.lineHeight, fontWeight: style.fontWeight };
        });
        await shell.click();
        const empty = page.getByTestId("issue-comment-composer").locator(".ProseMirror .is-editor-empty").first();
        await expect(empty).toBeVisible();
        const after = await empty.evaluate((element) => {
          const style = getComputedStyle(element, "::before");
          return { fontSize: style.fontSize, lineHeight: style.lineHeight, fontWeight: style.fontWeight };
        });
        expect(before.fontSize).toBe(layout.expectedSize);
        expect(after).toEqual(before);
      });
    });
  }

  test("comment submit button is disabled when empty", async ({ page }) => {
    await page.goto(`/${workspaceSlug}/issues/${issueId}`, { waitUntil: "domcontentloaded" });
    await waitForPageText(page, issueTitle);

    await expect(page.locator("text=Properties")).toBeVisible();

    // Submit button should be disabled when input is empty. The composer is a
    // static shell until clicked (readonly-first) — the disabled state must
    // hold in shell form too, no activation needed.
    const shell = page.getByTestId("comment-composer-shell");
    await expect(shell).toBeVisible();
    const composer = shell.locator("xpath=ancestor::div[contains(@class, 'rounded-lg')][1]");
    const submitBtn = composer.locator("button:has(svg.lucide-arrow-up)").last();
    await expect(submitBtn).toBeDisabled();
  });
});
