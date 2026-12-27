import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}
test.use({ locale: "en-US", viewport: { width: 390, height: 844 } });

test("quota groups never cover task counts in a narrow workspace", async ({ page }, info) => {
  test.setTimeout(150_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`bar-${suffix}@multica.ai`, "Reviewer");
  try {
    const ws = await api.ensureWorkspace("Status", "bar-" + suffix);
    await api.markUserOnboarded();
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      localStorage.setItem("theme", "dark");
    }, api.getToken());

    const now = new Date().toISOString();
    const agent = { id: crypto.randomUUID(), name: "Researcher", workspace_id: ws.id };
    await page.route("**/api/agents?*", (route) => route.fulfill({ json: [agent] }));
    await page.route("**/api/agent-task-snapshot", (route) => route.fulfill({
      json: ["running", "running", "failed"].map((status) => ({
        id: crypto.randomUUID(), agent_id: agent.id, status, started_at: now,
        created_at: now, completed_at: status === "failed" ? now : null,
      })),
    }));
    await page.route("**/api/compute?*", (route) => route.fulfill({
      json: { hosts: [], jobs: [{ id: "job", status: "running", workload: "simulation" }] },
    }));
    await page.route("**/api/agent-quota", (route) => route.fulfill({
      json: {
        configured: true, source: "bridge", fetched_at: now,
        accounts: [{
          provider: "opencode-go", name: "OpenCode Go", kind: "plan", read_at: now,
          windows: [{ name: "7 days", used: 99, remaining: 1, resets_at: null }],
        }],
        providers: {
          stepfun: {
            configured: true, fetched_at: now,
            usage: { remaining: 123.456, total: 500, cost_currency: "USD", period_key: "total", unlimited: false },
          },
          antigravity: {
            configured: true, fetched_at: now,
            groups: ["Gemini Models", "Claude and GPT models"].map((name, i) => ({
              name, windows: [{ window: "5h", remaining: 100 }, { window: "weekly", remaining: i ? 50 : 1 }],
            })),
          },
        },
      },
    }));
    await page.goto("/" + ws.slug + "/inbox");
    const bar = page.getByTestId("agent-status-bar");
    await expect(bar).toContainText("2 tasks running", { timeout: 30_000 });
    await expect(bar).toContainText("Compute · 1");
    await expect(bar).toContainText("1 failed (24h)");
    await expect(bar.getByTestId("agent-quota-chip")).toBeVisible();
    await expect(bar.getByTestId("agent-quota-chip")).toContainText("99% used");
    await expect(bar.getByTestId("antigravity-quota-group")).toHaveCount(1);
    await expect(bar.getByTestId("stepfun-quota-chip")).toHaveCount(0);
    await expect(bar.getByTestId("antigravity-quota-group").first()).toBeVisible();
    await page.evaluate(() => document.fonts.ready);

    for (const width of [390, 320, 768, 1024, 1440]) {
      await page.setViewportSize({ width, height: 844 });
      await bar.screenshot({
        path: info.outputPath(width + ".png"),
        style: "nextjs-portal { display:none !important }",
      });
      // A right-aligned, nowrap group can spill to the left without increasing scrollWidth.
      const collisions = await bar.evaluate((button) => {
        const bounds = button.getBoundingClientRect();
        const walker = document.createTreeWalker(button, NodeFilter.SHOW_TEXT);
        const boxes = Array.from(button.querySelectorAll('[role="meter"]'), meter => meter.getBoundingClientRect())
          .filter(rect => rect.width > 0 && rect.height > 0);
        const errors: string[] = [];
        if (boxes.some(rect => rect.left < bounds.left || rect.right > bounds.right)) errors.push("meter overflow");
        while (walker.nextNode()) {
          const node = walker.currentNode;
          if (!node.textContent?.trim()) continue;
          const range = document.createRange();
          range.selectNodeContents(node);
          for (const rect of range.getClientRects()) {
            if (!rect.width || !rect.height) continue;
            if (rect.left < bounds.left || rect.right > bounds.right ||
                boxes.some(b => b.left < rect.right - 1 && b.right > rect.left + 1 &&
                  b.top < rect.bottom - 1 && b.bottom > rect.top + 1)) {
              errors.push(node.textContent);
            }
            boxes.push(rect);
          }
        }
        return errors;
      });
      expect.soft(collisions, "viewport " + width).toEqual([]);
    }
    await expect(bar.getByTestId("stepfun-quota-chip")).toHaveCount(0);
    await expect(bar.getByTestId("antigravity-quota-group")).toHaveCount(1);
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ reducedMotion: "reduce" });
    const hasPulse = (el: Element) => el.getAnimations({ subtree: true })
      .some((a) => a instanceof CSSAnimation && a.animationName === "pulse");
    await expect.poll(() => bar.evaluate(hasPulse)).toBe(false);
    await bar.click();
    await expect(page.getByTestId("stepfun-quota-detail")).toBeVisible();
    await expect(page.getByTestId("stepfun-quota-detail")).toContainText("376.544 / 500 USD");
    await expect(page.getByTestId("antigravity-quota-section")).toContainText("Claude and GPT models");
    const details = page.locator('[data-slot="popover-content"]').filter({ has: page.getByTestId("stepfun-quota-detail") });
    await expect.poll(() => details.evaluate(hasPulse)).toBe(false);
  } finally {
    await api.cleanup();
  }
});
