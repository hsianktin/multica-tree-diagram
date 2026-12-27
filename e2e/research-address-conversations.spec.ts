import { expect as playwrightExpect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

const expect = playwrightExpect.configure({ timeout: 25_000 });

test("a member addresses a node from the @ menu and waiting nodes have their own colors", async ({ page }, info) => {
  test.setTimeout(150_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`address-${suffix}@multica.ai`, "Researcher");
  const workspace = await api.ensureWorkspace("Address", `address-${suffix}`);
  await api.markUserOnboarded();
  async function call<T>(method: string, path: string, body?: object): Promise<T> {
    const response = await api.authedFetch(path, { method, ...(body ? { body: JSON.stringify(body) } : {}) });
    expect(response.ok, `${method} ${path}: ${response.status}`).toBe(true);
    return response.json();
  }
  type Node = { node: { id: string; issue_id: string } };
  const { id } = await call<{ id: string }>("POST", "/api/projects", { title: "Growth bounds", mode: "development" });
  const issues: string[] = [];
  for (const title of ["Idle lemma", "Review lemma", "Blocked lemma"]) {
    issues.push((await api.createIssue(title, { project_id: id, status: "backlog" })).id);
  }
  await call("PUT", `/api/projects/${id}`, { mode: "research" });
  const { node: root } = await call<Node>("POST", `/api/projects/${id}/nodes`, { title: "Main bound" });
  const nodes: Node["node"][] = [];
  for (const [index, title] of ["Idle lemma", "Review lemma", "Blocked lemma"].entries()) {
    nodes.push((await call<Node>("POST", `/api/projects/${id}/nodes/${root.id}/branches`,
      { title, relation_type: "AND", issue_id: issues[index] })).node);
  }
  const manager = await api.seedProjectManager(id);
  for (const [index, status] of ["in_progress", "in_review", "blocked"].entries()) {
    await call("PUT", `/api/issues/${issues[index]}`, { status });
  }
  await call("PUT", `/api/issues/${issues[0]}`, { assignee_type: "agent", assignee_id: manager.id, suppress_run: true });

  // A node counts as idle only once its work has started.
  const client = new pg.Client(process.env.DATABASE_URL);
  await client.connect();
  await client.query("UPDATE proposition_nodes SET status = 'running' WHERE id = $1", [nodes[0]!.id]);
  await client.end();

  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  await page.setViewportSize({ width: 1600, height: 960 });
  await page.goto(`/${workspace.slug}/projects/${id}?view=tree`);
  const colors = new Set<string>();
  for (const [index, state] of ["idle", "review", "blocked"].entries()) {
    const card = page.locator(`[data-proposition-id="${nodes[index]!.id}"]`);
    await expect(card).toHaveAttribute("data-work-state", state);
    await expect(card.locator(`[data-waiting-glyph="${state}"]`)).toBeVisible();
    colors.add(await card.evaluate((element) => getComputedStyle(element).backgroundColor));
  }
  expect(colors.size).toBe(3);

  const composer = page.getByTestId("issue-comment-composer");
  await composer.getByTestId("comment-composer-shell").click();
  const editor = composer.locator(".ProseMirror[contenteditable=true]");
  await editor.click();
  await page.keyboard.type("@idle");
  const row = page.locator('[data-mention-address="node"]');
  await expect(row).toHaveText(/@Idle lemma/);
  await page.screenshot({ path: info.outputPath("menu.png") });
  await row.click();
  await page.keyboard.type("what is left?");
  const saved = page.waitForResponse((response) => response.url().endsWith("/comments") && response.request().method() === "POST");
  await composer.getByRole("button", { name: "Send", exact: true }).click();
  const comment = await (await saved).json();
  expect(comment.content).toContain(`[@Idle lemma](mention://node/${nodes[0]!.id})`);
  expect(comment.trigger_outcomes).toMatchObject([{ target_type: "node", status: "queued", delivered_issue_id: issues[0] }]);
  await expect(page.locator(`#comment-${comment.id}`)).toContainText("@Idle lemma");
  await page.screenshot({ path: info.outputPath("sent.png") });
});
