import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Issue Graph opens and retains its force controls", async ({ page }) => {
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`issue-graph-${suffix}@multica.ai`, "Issue graph reviewer");
  const workspace = await api.ensureWorkspace("Issue graph", `issue-graph-${suffix}`);
  await api.markUserOnboarded();
  try {
    const root = await api.createIssue("Graph root");
    await api.createIssue("Graph child", { parent_issue_id: root.id });
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/issues`);
    await page.getByRole("button", { name: "Board", exact: true }).click();
    await page.getByRole("menuitemradio", { name: "Graph", exact: true }).click();
    await expect(page.getByLabel("Issue dependency graph")).toBeVisible();
    await page.getByRole("button", { name: "Graph settings" }).click();
    for (const [name, value] of [["Center force", "0.02"], ["Repel force", "1800"], ["Link force", "0.06"], ["Link distance", "130"]]) {
      await expect(page.getByRole("group", { name }).getByRole("slider")).toHaveAttribute("aria-valuenow", value);
    }
    await page.getByRole("group", { name: "Link distance" }).getByRole("slider").press("ArrowRight");
    await page.screenshot({ path: test.info().outputPath("issue-graph-settings.png") });
  } finally { await api.cleanup(); }
});
