import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Research graph remembers per-project forces and personal defaults", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`research-forces-${suffix}@multica.ai`, "Graph reviewer");
  const workspace = await api.ensureWorkspace("Research forces", `forces-${suffix}`);
  await api.markUserOnboarded();
  const projects: string[] = [];
  async function createProject() {
    const response = await api.authedFetch("/api/projects", {
      method: "POST", body: JSON.stringify({ title: `Force project ${projects.length}`, mode: "research" }),
    });
    expect(response.status).toBe(201);
    const { id } = await response.json();
    projects.push(id);
    const root = await api.authedFetch(`/api/projects/${id}/nodes`, {
      method: "POST", body: JSON.stringify({ title: "Root", relation_type: "ROOT" }),
    });
    expect(root.status).toBe(201);
    const { node } = await root.json();
    const child = await api.authedFetch(`/api/projects/${id}/nodes/${node.id}/branches`, {
      method: "POST", body: JSON.stringify({ title: "Child", relation_type: "AND" }),
    });
    expect(child.status).toBe(201);
    return id;
  }
  const graph = page.getByRole("region", { name: "Proposition tree" });
  const sliders = graph.getByRole("slider");
  const open = async () => {
    await expect(graph.locator("[data-proposition-id]")).toHaveCount(2);
    await graph.getByRole("button", { name: "Forces" }).click();
    await expect(sliders).toHaveCount(6);
  };
  const goto = async (id: string) => {
    await page.goto(`/${workspace.slug}/projects/${id}?view=tree`);
    await open();
  };
  const values = async (expected: number[]) => {
    for (const [index, value] of expected.entries()) {
      await expect(sliders.nth(index)).toHaveAttribute("aria-valuenow", String(value));
    }
  };
  try {
    const a = await createProject(), b = await createProject();
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1440, height: 900 });
    await goto(a);
    const edge = graph.locator("path[data-edge-source][data-edge-target]").first();
    const initial = await edge.getAttribute("d");
    await values([0.005, 3200, 0.05, 40]);
    for (const [index, steps] of [2, 31, 7, 2].entries()) {
      const slider = sliders.nth(index);
      await slider.press("Home");
      for (let step = 0; step < steps; step++) await slider.press("ArrowRight");
    }
    const tuned = [0.01, 3100, 0.07, 50];
    await values(tuned);
    await expect(edge).not.toHaveAttribute("d", initial!);
    await graph.getByRole("button", { name: "Fit tree to view" }).click();
    await graph.getByRole("button", { name: "Reset layout" }).click();
    await values(tuned);
    await page.reload();
    await open();
    await values(tuned);
    await goto(b);
    await values([0.005, 3200, 0.05, 40]);
    await sliders.nth(3).press("End");
    await goto(a);
    await values(tuned);
    await graph.getByRole("button", { name: "Save as default" }).click();
    await goto(b);
    await values([0.005, 3200, 0.05, 400]);
    await graph.getByRole("button", { name: "Restore defaults" }).click();
    await values(tuned);
    await goto(await createProject());
    await values(tuned);
    await graph.getByRole("button", { name: "Reset to factory defaults" }).click();
    await values([0.005, 3200, 0.05, 40]);
    await goto(a);
    await values(tuned);
    await graph.getByRole("button", { name: "Restore defaults" }).click();
    await values([0.005, 3200, 0.05, 40]);
  } finally {
    for (const id of projects) await api.authedFetch(`/api/projects/${id}`, { method: "DELETE" });
    await api.cleanup();
  }
});
