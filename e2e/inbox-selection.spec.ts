import { expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

test("Inbox slides a single selection for clicks and arrow keys and respects reduced motion", async ({ page }) => {
  test.setTimeout(150_000);
  if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to a disposable database");
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const email = `selection-${suffix}@multica.ai`;
  await api.login(email, "Reader");
  const workspace = await api.ensureWorkspace("Inbox", `selection-${suffix}`);
  await api.markUserOnboarded();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  try {
    for (const title of ["Alpha", "Beta", "Gamma"]) {
      const issue = await api.createIssue(title);
      await db.query(`INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, issue_id, title)
        SELECT $1, 'member', id, 'new_comment', $2, $3 FROM "user" WHERE email = $4`,
        [workspace.id, issue.id, title, email]);
    }
  } finally {
    await db.end();
  }

  try {
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      // Record the real browser animations, including ones that finish before
      // Playwright receives the new selection.
      const animate = Element.prototype.animate;
      Element.prototype.animate = function (...args) {
        const animation = animate.apply(this, args);
        if (this.matches("[data-selection-highlight]")) {
          this.setAttribute("data-slide", String((animation.effect as KeyframeEffect).getKeyframes()[0]?.transform));
        }
        return animation;
      };
    }, api.getToken());
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await page.goto(`/${workspace.slug}/inbox`);
    const list = page.locator('[data-tab-scroll-root="list"]');
    const rows = list.locator('[role="button"][tabindex="0"]');
    const highlight = list.locator("[data-selection-highlight]");
    await expect(rows.nth(2)).toBeVisible({ timeout: 45_000 });
    await rows.first().click();
    await expect(rows.first()).toHaveAttribute("aria-current", "true");
    await rows.nth(1).click();
    await expect(rows.nth(1)).toHaveAttribute("aria-current", "true");
    await expect(highlight).toHaveAttribute("data-slide", /^translateY\(-/);
    await highlight.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)).then(() => undefined));
    await list.press("ArrowUp");
    await expect(rows.first()).toHaveAttribute("aria-current", "true");
    await expect(highlight).toHaveAttribute("data-slide", /^translateY\([1-9]/);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await list.press("ArrowDown");
    await expect(rows.nth(1)).toHaveAttribute("aria-current", "true");
    await expect(highlight).toHaveCount(1);
    await expect(highlight).not.toHaveAttribute("data-slide");
  } finally {
    await api.cleanup();
  }
});
