import { expect, test, type Locator, type Page } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

// DEMO1-2821: plain-text consensus and report references in an issue comment
// and in its Tree conversation open the exact record.
test("plain-text consensus and report references open the exact record", async ({ page }) => {
  test.setTimeout(300_000);
  if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to the disposable replay database");
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`research-refs-${suffix}@multica.ai`, "Researcher");
  const workspace = await api.ensureWorkspace("Research references", `research-refs-${suffix}`);
  await api.markUserOnboarded();

  async function request<T>(path: string, body?: object, status = body ? 201 : 200): Promise<T> {
    const response = await api.authedFetch(path, body && { method: "POST", body: JSON.stringify(body) });
    expect(response.status, `${path} ${response.statusText}`).toBe(status);
    return response.json();
  }

  const { id } = await request<{ id: string }>("/api/projects", { title: "Reference links", mode: "development" });
  const project = `/api/projects/${id}`;
  try {
    // Research projects reject standalone issues: link an existing issue to a branch.
    const issue = await api.createIssue("Boundary lemma", { project_id: id, status: "backlog" });
    const switched = await api.authedFetch(project, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
    expect(switched.status).toBe(200);
    const { node: root } = await request<{ node: { id: string } }>(`${project}/nodes`, { title: "Main claim" });
    const { node: branch } = await request<{ node: { id: string } }>(`${project}/nodes/${root.id}/branches`, {
      title: "Boundary branch", relation_type: "AND", issue_id: issue.id,
    });
    const entry = await request<{ id: string }>(`${project}/consensus`, {
      entity_type: "LEMMA", title: "Boundary bound", summary: "Bounded at the edge",
      source_node_id: root.id, cited_node_ids: [root.id],
    });

    // status v1, status v2, then final v1 after a verdict: two kinds share v1,
    // and a newer status report exists when status v1 is opened.
    await request(`${project}/reports`, { kind: "status", base_version: 0 }, 200);
    await request(`${project}/reports`, { kind: "status", base_version: 1 }, 200);
    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      await db.query("UPDATE proposition_nodes SET status = 'proved' WHERE id = $1", [root.id]);
    } finally {
      await db.end();
    }
    await request(`${project}/reports`, { kind: "final", base_version: 0 }, 200);

    const text = `Relies on consensus ${entry.id}; compare status report v1 with final report v1. Not saved: final report v7.`;
    await request(`/api/issues/${issue.id}/comments`, { content: text });
    await api.seedPropositionReply(id, branch.id, text);

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1600, height: 960 });
    const projectPath = `/${workspace.slug}/projects/${id}`;

    // The Tree log shows both the issue comment and the node reply, so every
    // rendered copy must carry the same links.
    async function expectLinks(scope: Locator) {
      const consensus = scope.getByRole("link", { name: `consensus ${entry.id}` }).first();
      await expect(consensus).toHaveAttribute("href", `${projectPath}?view=consensus&entity=${entry.id}`, { timeout: 60_000 });
      for (const [name, href] of [
        [`consensus ${entry.id}`, `${projectPath}?view=consensus&entity=${entry.id}`],
        ["status report v1", `${projectPath}?view=reports&report=status-1`],
        ["final report v1", `${projectPath}?view=reports&report=final-1`],
      ] as const) {
        const links = scope.getByRole("link", { name });
        expect(await links.count()).toBeGreaterThan(0);
        for (const link of await links.all()) await expect(link).toHaveAttribute("href", href);
      }
      // Never saved: stays the author's text.
      await expect(scope.getByRole("link", { name: "final report v7" })).toHaveCount(0);
      await expect(scope.getByText(/Not saved: final report v7\./).first()).toBeVisible();
    }
    const pressedReport = (target: Page) => target.locator('button[aria-pressed="true"]');

    // Linked issue.
    await page.goto(`/${workspace.slug}/issues/${issue.identifier}`);
    const comment = page.locator('li[id^="comment-"]').filter({ hasText: "Relies on consensus" });
    await expectLinks(comment);
    await page.screenshot({ path: "test-results/research-refs-issue.png" });
    await comment.getByRole("link", { name: `consensus ${entry.id}` }).click();
    await expect(page).toHaveURL(new RegExp(`view=consensus&entity=${entry.id}`), { timeout: 60_000 });
    await expect(page.getByTestId("consensus-workspace")).toBeVisible({ timeout: 60_000 });
    await expect(page.getByTestId("consensus-workspace")).toContainText("Boundary bound");

    await page.goto(`/${workspace.slug}/issues/${issue.identifier}`);
    await comment.getByRole("link", { name: "final report v1" }).click();
    await expect(page).toHaveURL(/view=reports&report=final-1/, { timeout: 60_000 });
    await expect(pressedReport(page)).toHaveCount(1, { timeout: 60_000 });
    await expect(pressedReport(page)).toContainText("Final v1");

    // Tree conversation of the same branch.
    await page.goto(`${projectPath}?view=tree&node=${branch.id}`);
    const history = page.getByRole("log");
    await expect(history).toContainText("Relies on consensus", { timeout: 60_000 });
    await expectLinks(history);
    await page.screenshot({ path: "test-results/research-refs-tree.png" });
    await history.getByRole("link", { name: "status report v1" }).first().click();
    await expect(page).toHaveURL(/view=reports&report=status-1/, { timeout: 60_000 });
    await expect(pressedReport(page)).toHaveCount(1, { timeout: 60_000 });
    // Status v2 is newer, but the link pins status v1.
    await expect(pressedReport(page)).toContainText("Status S1");
    await page.screenshot({ path: "test-results/research-refs-report.png" });
  } finally {
    await api.authedFetch(project, { method: "DELETE" });
  }
});
