import { randomUUID } from "node:crypto";
import { readFileSync } from "node:fs";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

interface LegacyFixture {
  email: string;
  workspaceSlug: string;
  projectId: string;
  issueId: string;
}

test("project modes preserve the Tree, Consensus and backing issue across a round trip", async ({ page, browser }) => {
  test.setTimeout(180000);
  const fixturePath = process.env.PROJECT_MODES_LEGACY_FIXTURE;
  const legacy: LegacyFixture | undefined = fixturePath
    ? JSON.parse(readFileSync(fixturePath, "utf8"))
    : undefined;
  const suffix = randomUUID().slice(0, 8);
  const api = new TestApiClient();
  await api.login(legacy?.email ?? `project-mode-${suffix}@multica.ai`, "Mode Replay");
  const workspace = await api.ensureWorkspace("Mixed Version Replay", legacy?.workspaceSlug ?? `mixed-mode-${suffix}`);
  await api.markUserOnboarded();

  const request = async (path: string, method: string, status: number, body?: object) => {
    const response = await api.authedFetch(path, { method, body: body && JSON.stringify(body) });
    const text = await response.text();
    expect(response.status, `${method} ${path} ${text}`).toBe(status);
    return text ? JSON.parse(text) : undefined;
  };
  const projectId = legacy?.projectId ?? (await request("/api/projects", "POST", 201, {
    title: "Project mode fixture",
    description: "Existing project Home",
  })).id;
  const originalIssueTitle = "Original backing issue";
  const issueId = legacy?.issueId ?? (await request("/api/issues", "POST", 201, {
    title: originalIssueTitle, project_id: projectId,
  })).id;
  const base = `/api/projects/${projectId}`;
  const path = `/${workspace.slug}/projects/${projectId}`;
  const issuePath = `/api/issues/${issueId}`;
  const originalIssue = await request(issuePath, "GET", 200);
  expect(originalIssue).toMatchObject({ id: issueId, project_id: projectId, title: originalIssueTitle });
  expect((await request(base, "GET", 200)).mode).toBe("development");
  await request(base, "PUT", 400, { mode: "unsupported" });
  await request(base, "PUT", 400, { mode: null });

  const setupPage = async (target: typeof page) => {
    await target.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
  };
  const tab = (name: string) => page.getByRole("tab", { name, exact: true });
  const swimlanesTab = page.getByRole("tab", { name: /Swimlanes/ });
  const active = async (name: string) => expect(tab(name)).toHaveAttribute("aria-selected", "true", { timeout: 20000 });
  const switchMode = async (mode: "Research" | "Development", landing: "Tree" | "Home") => {
    await page.getByRole("button", { name: "Toggle right sidebar" }).click();
    await page.getByRole("button", { name: "Mode", exact: true }).click();
    await page.getByRole("menuitem", { name: mode, exact: true }).click();
    await page.getByRole("button", { name: "Change mode", exact: true }).click();
    await active(landing);
  };

  try {
    await setupPage(page);
    await page.goto(path);
    await active("Home");
    await expect(page.getByText("Existing project Home").first()).toBeVisible();
    await expect(page.getByText("24h tokens", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Project usage", exact: true }).click();
    const billing = page.getByRole("dialog", { name: "Project usage" });
    await expect(billing.getByRole("rowheader", { name: "Ordinary runs" })).toBeVisible();
    await expect(billing.getByRole("rowheader", { name: "Project total" })).toBeVisible();
    await expect(billing.getByRole("columnheader", { name: "Branch" })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await expect(tab("Tree")).toHaveCount(0);
    await request(`${base}/tree`, "GET", 409);
    await request(`${base}/nodes`, "POST", 409, { title: "Direct write" });

    await switchMode("Research", "Tree");
    await expect(tab("Consensus")).toBeVisible();
    await expect(swimlanesTab).toBeVisible();
    expect((await request(base, "PUT", 200, { title: "Legacy title edit" })).mode).toBe("research");
    await page.reload();
    await active("Tree");

    const tree = await request(`${base}/tree`, "GET", 200);
    const mapped = tree.nodes.find((candidate: { issue_id?: string }) => candidate.issue_id === issueId);
    expect(mapped).toBeDefined();
    const { node } = await request(`${base}/nodes`, "POST", 201, { title: "Preserved root" });
    const entity = await request(`${base}/consensus`, "POST", 201, {
      entity_type: "LEMMA", title: "Preserved lemma", summary: "Original evidence", source_node_id: node.id,
    });
    const messageId = await api.seedPropositionReply(projectId, node.id, "Preserved node reply");
    const messagesPath = `${base}/messages?node_id=${node.id}`;
    await expect(tab("Issues")).toHaveCount(0);
    await page.getByRole("button", { name: "More actions", exact: true }).click();
    await page.getByRole("menuitem", { name: "Issues", exact: true }).click();
    await active("Issues");
    await expect(page.getByText(originalIssueTitle).first()).toBeVisible();
    await tab("Home").click();
    await active("Home");

    const legacyWeb = process.env.PROJECT_MODES_LEGACY_WEB_URL;
    if (legacyWeb) {
      const old = await browser.newPage();
      try {
        await setupPage(old);
        await old.goto(new URL(path, legacyWeb).href);
        const oldHome = old.getByRole("tab", { name: "Home", exact: true });
        const oldIssues = old.getByRole("tab", { name: "Issues", exact: true });
        await expect(oldHome).toHaveAttribute("aria-selected", "true");
        await expect(old.getByText("Existing project Home").first()).toBeVisible();
        await oldIssues.click();
        await expect(oldIssues).toHaveAttribute("aria-selected", "true");
        await expect(old.getByText(originalIssueTitle).first()).toBeVisible();
      } finally {
        await old.close();
      }
    }

    const searchPage = await page.context().newPage();
    try {
      await searchPage.goto(path);
      await expect(searchPage.getByRole("tab", { name: "Tree", exact: true })).toBeVisible();
      await searchPage.keyboard.press("Control+k");
      const palette = searchPage.getByRole("dialog");
      const search = palette.getByPlaceholder("Type a command or search...");
      const nodeHit = palette.getByText("Preserved root", { exact: true });
      const consensusHit = palette.getByText("Preserved lemma", { exact: true });
      await search.fill("Preserved");
      await expect(nodeHit).toBeVisible();
      await expect(consensusHit).toBeVisible();

      await switchMode("Development", "Home");
      await expect(nodeHit).toHaveCount(0);
      await expect(consensusHit).toHaveCount(0);
      await search.fill(originalIssueTitle);
      await expect(palette.getByText(originalIssueTitle, { exact: true })).toBeVisible();
      await search.fill("Legacy title edit");
      await expect(palette.getByText("Legacy title edit", { exact: true })).toBeVisible();
      await search.fill("Preserved");
      await expect(nodeHit).toHaveCount(0);
      await expect(consensusHit).toHaveCount(0);
      await switchMode("Research", "Tree");
      await expect(nodeHit).toBeVisible();
      await expect(consensusHit).toBeVisible();
    } finally {
      await searchPage.close();
    }

    await switchMode("Development", "Home");
    expect((await request(base, "GET", 200)).mode).toBe("development");
    await page.goto(`${path}?view=tree&node=${node.id}`);
    await active("Home");
    await expect(tab("Tree")).toHaveCount(0);
    await expect(tab("Consensus")).toHaveCount(0);
    await expect(swimlanesTab).toHaveCount(0);
    await request(messagesPath, "GET", 409);
    await request(`${base}/consensus/${entity.id}`, "GET", 409);
    await request(`${base}/telemetry/swimlanes`, "GET", 409);
    await request(`${base}/nodes/${node.id}/runs`, "POST", 409, {});
    await request(`${base}/steer`, "POST", 409, { node_id: node.id, message_id: randomUUID(), content: "Closed" });

    await switchMode("Research", "Tree");
    expect((await request(`${base}/tree`, "GET", 200)).nodes).toEqual(
      expect.arrayContaining([expect.objectContaining({ id: node.id }), expect.objectContaining({ id: mapped.id, issue_id: issueId })]),
    );
    expect(await request(`${base}/consensus/${entity.id}`, "GET", 200)).toMatchObject({
      id: entity.id, title: "Preserved lemma",
    });
    expect(await request(messagesPath, "GET", 200)).toEqual(
      expect.arrayContaining([expect.objectContaining({ id: messageId, content: "Preserved node reply" })]),
    );
    const issue = await request(issuePath, "GET", 200);
    expect(issue).toMatchObject({ id: issueId, project_id: projectId, number: originalIssue.number });
  } finally {
    if (!legacy) {
      await api.authedFetch(base, { method: "DELETE" });
      await api.authedFetch(issuePath, { method: "DELETE" });
    }
  }
});

test("large project mode preview fits a narrow browser", async ({ page }, testInfo) => {
  test.setTimeout(180000);
  const api = new TestApiClient();
  const suffix = randomUUID().slice(0, 8);
  await api.login(`mode-preview-${suffix}@multica.ai`, "Mode Preview");
  const workspace = await api.ensureWorkspace("Mode Preview", `mode-preview-${suffix}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Reading project", mode: "development" }) });
  expect(response.status).toBe(201);
  const project = await response.json();
  try {
    await api.seedTableIssues(Array.from({ length: 391 }, (_, index) => ({
      title: `Reading question ${index + 1}`,
      status: index < 360 ? "todo" : "done",
      priority: "none",
      projectId: project.id,
    })));
    await page.setViewportSize({ width: 390, height: 844 });
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${workspace.slug}/projects/${project.id}`);
    await page.getByRole("button", { name: "Toggle right sidebar" }).click();
    await page.getByRole("button", { name: "Mode", exact: true }).click();
    await page.getByRole("menuitem", { name: "Research", exact: true }).click();
    const dialog = page.getByRole("alertdialog");
    await expect(dialog).toContainText("392");
    await expect(dialog).toContainText("361");
    await expect(dialog).toContainText("31");
    await expect(dialog.getByText("Closed issue", { exact: true })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Change mode" })).toBeVisible();
    await dialog.screenshot({ path: testInfo.outputPath("mode-preview-392-narrow.png") });
    await dialog.getByText("New nodes", { exact: true }).click();
    await expect(dialog.getByText("Reading question 1", { exact: true })).toBeVisible();
    await expect(dialog.getByRole("button", { name: "Change mode" })).toBeVisible();
    await dialog.screenshot({ path: testInfo.outputPath("mode-preview-392-expanded.png") });
    expect((await (await api.authedFetch(`/api/projects/${project.id}`)).json()).mode).toBe("development");
  } finally {
    await api.authedFetch(`/api/projects/${project.id}`, { method: "DELETE" });
    await api.cleanup();
  }
});
