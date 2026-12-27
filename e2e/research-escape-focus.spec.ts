import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Escape from an unbound Research node restores Main Agent composer focus", async ({ page }) => {
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`research-focus-${suffix}@multica.ai`, "Research focus");
  const workspace = await api.ensureWorkspace("Research focus", `research-focus-${suffix}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Escape focus", mode: "research" }) });
  expect(response.status).toBe(201);
  const { id } = await response.json();
  const endpoint = `/api/projects/${id}`;
  try {
    const created = await api.authedFetch(`${endpoint}/nodes`, { method: "POST", body: JSON.stringify({ title: "Boundary claim" }) });
    expect(created.status).toBe(201);
    const { node } = await created.json();
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${workspace.slug}/projects/${id}?view=tree`);
    const main = page.getByRole("textbox", { name: "Target: Main Agent · Global steer" });
    await main.fill("Main draft");
    const circle = page.locator(`[data-proposition-id="${node.id}"]`);
    await circle.click();
    await expect(page).toHaveURL(new RegExp(`node=${node.id}`));
    const nodeComposer = page.getByRole("textbox", { name: "Target: Boundary claim · Node steer" });
    await nodeComposer.fill("Node draft");
    await nodeComposer.press("Escape");
    await expect(main).toBeFocused();
    await expect(main).toHaveValue("Main draft");
    await expect(circle).toHaveAttribute("aria-pressed", "false");
    await expect(page).not.toHaveURL(/node=/);
    await expect(main).toBeFocused();
    await page.keyboard.press("End");
    await page.keyboard.type(" continued");
    await expect(main).toHaveValue("Main draft continued");
    await circle.click();
    await expect(nodeComposer).toHaveValue("Node draft");
    // Escape can arrive while the node route is still being replaced.
    await nodeComposer.press("Escape");
    await expect(main).toBeFocused();
    await expect(main).toHaveValue("Main draft continued");
    await expect(page).not.toHaveURL(/node=/);
    await expect(circle).toHaveAttribute("aria-pressed", "false");
    await page.screenshot({ path: test.info().outputPath("escape-focus.png") });
  } finally { await api.authedFetch(endpoint, { method: "DELETE" }); }
});
