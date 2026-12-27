import { chromium, expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Electron opens shared Research Chat on Main and Node Manager issue routes", async () => {
  test.setTimeout(240_000);
  const desktopEndpoint = process.env.PLAYWRIGHT_DESKTOP_CDP;
  test.skip(!desktopEndpoint, "Set PLAYWRIGHT_DESKTOP_CDP to an isolated Electron dev app");
  if (!desktopEndpoint) return;
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`desktop-chat-${suffix}@multica.ai`, "Desktop Researcher");
  await api.ensureWorkspace("Desktop Research", `desktop-${suffix}`);
  await api.markUserOnboarded();
  const browser = await chromium.connectOverCDP(desktopEndpoint);
  const page = browser.contexts()[0]!.pages()[0]!;
  const request = async (path: string, data?: object) => {
    const result = await api.authedFetch(path, data && { method: "POST", body: JSON.stringify(data) });
    expect(result.ok, path).toBe(true);
    return result.json();
  };
  const { id } = await request("/api/projects", { title: "Desktop shared research", mode: "development" });
  const project = `/api/projects/${id}`;
  try {
    const nodeIssue = await api.createIssue("Desktop node issue", { project_id: id, status: "backlog" });
    const switched = await api.authedFetch(project, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
    expect(switched.ok).toBe(true);
    const { node } = await request(`${project}/nodes`, { title: "Desktop node", issue_id: nodeIssue.id });
    const nodeNote = await request(`/api/issues/${nodeIssue.id}/comments`, { content: "Desktop node evidence" });
    await api.seedPropositionReply(id, node.id, "Scoped desktop result");
    const manager = await api.seedProjectManager(id);
    const { manager_issue_id: issue } = await request(project);
    const assignment = await api.authedFetch(`/api/issues/${nodeIssue.id}`, {
      method: "PUT", body: JSON.stringify({ assignee_type: "agent", assignee_id: manager.id, suppress_run: true }),
    });
    expect(assignment.ok).toBe(true);
    const note = "Desktop moderation note";
    const saved = await request(`/api/issues/${issue}/comments`, { content: note, suppress_agent_ids: [manager.id] });
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.reload({ waitUntil: "domcontentloaded" });
    const projects = page.getByRole("link", { name: "Projects", exact: true }).first();
    await expect(projects).toBeVisible({ timeout: 150_000 });
    await projects.click();
    await page.getByRole("button", { name: "Open project", exact: true }).first().click();
    const chat = page.getByRole("log");
    await expect(chat.getByText(note)).toBeVisible({ timeout: 45_000 });
    await expect(chat).toHaveCount(1);
    await expect(chat.locator(`#comment-${saved.id}`)).toBeVisible();
    expect(await request(`/api/issues/${issue}/task-runs`)).toEqual([]);

    await page.locator(`[data-proposition-id="${node.id}"]`).click();
    await expect(chat.getByText("Scoped desktop result", { exact: true })).toBeVisible();
    await expect(chat).not.toContainText(note);
    await page.getByRole("button", { name: "Main Agent", exact: true }).click();
    await expect(chat.getByText(note, { exact: true })).toBeVisible();
    expect(await request(`/api/issues/${issue}/task-runs`)).toEqual([]);

    await page.getByRole("link", { name: "Open manager log" }).click();
    const composer = page.getByTestId("issue-comment-composer");
    const shell = composer.getByTestId("comment-composer-shell");
    await expect(composer).toHaveCount(1, { timeout: 30_000 });
    await expect(page.getByTestId("conversations").getByRole("button", { name: /^(Show|Hide) issue details$/ })).toBeVisible();
    await expect(chat.getByText(note)).toBeVisible();
    let steerRequests = 0;
    page.on("request", (request) => {
      if (request.method() === "POST" && request.url().endsWith(`${project}/steer`)) steerRequests++;
    });
    async function commentAndVerify(content: string, expectedIssue: string) {
      expect(await request(`/api/issues/${expectedIssue}/task-runs`)).toEqual([]);
      await expect(composer).toHaveCount(1);
      if (await shell.isVisible()) await shell.click();
      await page.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]").fill(content);
      const saved = page.waitForResponse((response) => response.url().endsWith(`/api/issues/${expectedIssue}/comments`) && response.request().method() === "POST");
      await page.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true }).click();
      const response = await saved;
      expect(response.status()).toBe(201);
      const { id } = await response.json();
      const runs = await request(`/api/issues/${expectedIssue}/task-runs`);
      expect(runs).toMatchObject([{ agent_id: manager.id }]);
      await expect(chat.locator(`#comment-${id}`)).toBeVisible();
      await expect(chat.getByText(content, { exact: true })).toHaveCount(1);
      return runs[0].id;
    }

    const mainContent = "Check the desktop Main route";
    const mainRun = await commentAndVerify(mainContent, issue);
    await expect(page.getByRole("link", { name: "Open chat", exact: true })).toHaveCount(0);
    await page.goBack();
    await expect(chat.getByText(mainContent, { exact: true })).toBeVisible();
    await page.getByRole("tab", { name: "Tree", exact: true }).click();
    await page.locator(`[data-proposition-id="${node.id}"]`).click();
    await expect(chat.getByText("Scoped desktop result", { exact: true })).toBeVisible();
    await page.getByRole("link", { name: "Open linked issue" }).click();
    await expect(page.getByTestId("conversations").getByRole("button", { name: /^(Show|Hide) issue details$/ })).toBeVisible();
    await expect(composer).toHaveCount(1);
    await expect(chat.locator(`#comment-${nodeNote.id}`)).toBeVisible();
    await expect(chat.getByText("Scoped desktop result", { exact: true })).toBeVisible();
    await expect(chat).not.toContainText(note);
    await expect(chat).not.toContainText(mainContent);
    const nodeContent = "Check the desktop Node route";
    await commentAndVerify(nodeContent, nodeIssue.id);
    await expect(page.getByRole("link", { name: "Open chat", exact: true })).toHaveCount(0);
    await page.goBack();
    await expect(chat.getByText(nodeContent, { exact: true })).toBeVisible();
    await expect(chat).not.toContainText(mainContent);
    expect(steerRequests).toBe(0);
    const mainRuns = await request(`/api/issues/${issue}/task-runs`);
    expect(mainRuns.map((run: { id: string }) => run.id)).toEqual([mainRun]);
  } finally {
    await api.cleanup();
    await api.authedFetch(project, { method: "DELETE" });
    await browser.close();
  }
});
