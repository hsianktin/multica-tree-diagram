import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}

for (const research of [true, false]) {
  test(`follow ${research ? "a Research sibling" : "a Dev issue"} and receive online and offline progress`, async ({ page }) => {
    test.setTimeout(180_000);
    const api = new TestApiClient();
    type ProgressItem = { id: string; type: string; issue_id: string; details: Record<string, string> };
    const pushed: ProgressItem[] = [];
    let connected = false;
    page.on("websocket", (socket) => {
      if (!new URL(socket.url()).pathname.endsWith("/ws")) return;
      socket.on("framereceived", ({ payload }) => {
        const frame = JSON.parse(payload.toString());
        if (frame.type === "auth_ack" || frame.type === "subscribe_ack") connected = true;
        if (frame.type === "inbox:new" && frame.payload.item.type === "issue_progress") {
          pushed.push(frame.payload.item);
        }
      });
    });
    const suffix = crypto.randomUUID().slice(0, 8);
    await api.login(`node-progress-${suffix}@multica.ai`, "Researcher");
    const workspace = await api.ensureWorkspace("Sibling progress", `node-progress-${suffix}`);
    await api.markUserOnboarded();

    const post = async <T>(path: string, body: object): Promise<T> => {
      const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify(body) });
      expect(response.status, path).toBe(201);
      return response.json();
    };
    const project = await post<{ id: string }>("/api/projects", { title: "Sibling progress", mode: "development" });
    const endpoint = `/api/projects/${project.id}`;
    try {
      const source = await api.createIssue("Source issue", { project_id: project.id, status: "todo" });
      const recipient = await api.createIssue("Recipient issue", { project_id: project.id, status: "todo" });
      let nodeIds: string[] = [];
      if (research) {
        const moved = await api.authedFetch(endpoint, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
        expect(moved.ok).toBeTruthy();
        type NodeResponse = { node: { id: string } };
        const { node: root } = await post<NodeResponse>(`${endpoint}/nodes`, { title: "Root" });
        for (const [title, issue] of [["Source", source], ["Recipient", recipient]] as const) {
          const { node } = await post<NodeResponse>(`${endpoint}/nodes/${root.id}/branches`, {
            title, issue_id: issue.id, relation_type: "SUBSET",
          });
          nodeIds.push(node.id);
        }
      }
      await page.addInitScript((token) => {
        if (token) localStorage.setItem("multica_token", token);
        localStorage.setItem("i18nextLng", "en");
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.setViewportSize({ width: 1440, height: 950 });
      const openProgress = async (index: 0 | 1) => {
        const issue = index === 0 ? source : recipient;
        const path = research
          ? `/${workspace.slug}/projects/${project.id}?view=tree&node=${nodeIds[index]}`
          : `/${workspace.slug}/issues/${issue.identifier}`;
        await page.goto(path, { waitUntil: "domcontentloaded" });
        if (research) {
          await page.getByRole("tab", { name: "Progress", exact: true }).click({ timeout: 60_000 });
        } else {
          const toggle = page.getByRole("button", { name: /^(Show|Hide) issue details$/ });
          await expect(toggle).toBeVisible({ timeout: 60_000 });
          if (await toggle.getAttribute("aria-expanded") === "false") await toggle.click();
        }
      };
      const sourceTitle = research ? "Source" : "Source issue";

      await openProgress(1);
      await page.getByRole("button", { name: research ? "Link node" : "Link issue", exact: true }).click();
      await page.getByPlaceholder(research ? "Search sibling nodes" : "Search issues").fill(research ? sourceTitle : source.identifier);
      await page.getByRole("option", { name: /Source/ }).click();
      await expect(page.getByRole("button", { name: `Unlink ${sourceTitle}`, exact: true })).toBeVisible();
      connected = false;
      const inboxPath = `/${workspace.slug}/inbox`;
      await page.goto(inboxPath, { waitUntil: "domcontentloaded" });
      await expect.poll(() => connected, { timeout: 30_000 }).toBeTruthy();
      const sourceInboxRow = page.getByRole("button", { name: /Source issue/ });
      await expect(sourceInboxRow).toHaveCount(0);
      await api.updateIssue(source.id, { status: "blocked" });
      const blockedPushes = () => pushed.filter((item) => item.issue_id === source.id && item.details.progress_kind === "blocked");
      await expect.poll(() => blockedPushes().length).toBe(1);
      await sourceInboxRow.click();
      await expect(page.locator(`#activity-${blockedPushes()[0]!.details.activity_id}`)).toBeVisible();
      await openProgress(1);
      const blocked = page.getByRole("link", { name: research ? "Source’s issue blocked" : "Source issue blocked" });
      await expect(blocked).toBeVisible({ timeout: 20_000 });
      const statusHash = (await blocked.getAttribute("href"))!.split("#")[1]!;
      await blocked.click();
      await expect(page).toHaveURL(new RegExp(`#${statusHash}$`), { timeout: 20_000 });
      await expect(page.locator(`#${statusHash}`)).toBeVisible({ timeout: 20_000 });

      const comment = await post<{ id: string }>(`/api/issues/${source.id}/comments`, { content: "Milestone evidence" });
      connected = false;
      await openProgress(0);
      await expect.poll(() => connected, { timeout: 30_000 }).toBeTruthy();
      if (research) {
        await page.locator("summary").filter({ hasText: "Publish milestone" }).click();
        await page.getByLabel("Original comment link").fill(`/${workspace.slug}/issues/${source.identifier}#comment-${comment.id}`);
        await page.getByRole("button", { name: "Publish milestone", exact: true }).click();
      } else {
        const row = page.locator(`#comment-${comment.id}`);
        await row.hover();
        await row.getByRole("button", { name: "Comment actions" }).click();
        await page.getByRole("menuitem", { name: "Publish as milestone" }).click();
      }
      await expect(page.getByText("Milestone published.", { exact: true })).toBeVisible();
      await expect.poll(() => pushed.filter((item) => item.details.comment_id === comment.id).length).toBe(1);

      await openProgress(1);
      const milestone = page.getByRole("link", { name: `Milestone from ${sourceTitle}` });
      await expect(milestone).toHaveCount(1);
      await milestone.click();
      await expect(page).toHaveURL(new RegExp(`#comment-${comment.id}$`));
      await expect(page.locator(`#comment-${comment.id}`).getByText("Milestone evidence")).toBeVisible({ timeout: 20_000 });
      await page.goto("about:blank");
      await api.updateIssue(source.id, { status: "done" });
      await page.goto(inboxPath, { waitUntil: "domcontentloaded" });
      const inbox = await api.authedFetch("/api/inbox");
      const items: ProgressItem[] = await inbox.json();
      const completions = items.filter((item) => item.type === "issue_progress" && item.issue_id === source.id && item.details.progress_kind === "done");
      expect(completions).toHaveLength(1);
      expect(pushed.some((item) => item.id === completions[0]!.id)).toBeFalsy();
      await sourceInboxRow.click();
      await expect(page.locator(`#activity-${completions[0]!.details.activity_id}`)).toBeVisible();
      await openProgress(1);
      await page.getByRole("button", { name: `Unlink ${sourceTitle}` }).click();
      await expect(page.getByRole("button", { name: `Unlink ${sourceTitle}` })).toHaveCount(0);
      await expect(page.getByRole("button", { name: research ? "Link node" : "Link issue", exact: true })).toBeVisible();
    } finally {
      await api.authedFetch(endpoint, { method: "DELETE" });
      await api.cleanup();
    }
  });
}

test("linked progress keeps long source actions visible on tablets and phones", async ({ page }, info) => {
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`node-progress-${suffix}@multica.ai`, "Reviewer");
  const workspace = await api.ensureWorkspace("Progress", `node-progress-${suffix}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", {
    method: "POST", body: JSON.stringify({ title: "Field notes", mode: "development" }),
  });
  expect(response.status).toBe(201);
  const { id } = await response.json();
  const create = (title: string) => api.createIssue(title, { project_id: id, status: "todo" });
  try {
    const issue = await create("Prepare the next release");
    const titles = [
      "Audit the keyboard shortcuts for the workspace sidebar and navigation menus",
      "Check the figure captions and the two additional appendices",
      "Draft the research summary",
      "Review project permissions",
      "Test the tablet layout",
      "Verify " + "uninterrupted".repeat(12),
    ];
    for (const title of titles) await create(title);
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("i18nextLng", "en");
      localStorage.setItem("theme", "dark");
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1060, height: 662 });
    await page.goto(`/${workspace.slug}/issues/${issue.identifier}`);
    const show = page.getByRole("button", { name: "Show issue details" });
    const hide = page.getByRole("button", { name: "Hide issue details" });
    const more = page.getByRole("button", { name: "Issue actions", exact: true });
    const add = page.getByRole("button", { name: "Link issue", exact: true });
    const search = page.getByPlaceholder("Search issues");
    const actions = page.getByRole("button", { name: /^Unlink / });
    await expect(more).toBeInViewport({ timeout: 30_000 });
    if (await show.isVisible()) await show.click();
    await expect(add).toBeVisible();
    await expect(page.getByRole("button", { name: "Progress", exact: true })).toHaveCount(0);
    for (const [index, title] of titles.entries()) {
      await add.click();
      await search.fill(title.slice(0, 12));
      await expect(page.getByRole("option")).toHaveCount(1);
      if (index === 0) await page.screenshot({ path: info.outputPath("link-search.png") });
      await search.press("Enter");
      await expect(actions).toHaveCount(index + 1);
    }
    await page.getByTestId("comment-composer-shell").click({ timeout: 10000 });
    const editor = page.getByTestId("issue-comment-composer").locator('[contenteditable=true]').first();
    await editor.fill("Keep this draft", { timeout: 10000 });
    for (const width of [1060, 690, 390, 320, 1440]) {
      await page.setViewportSize({ width, height: width === 1060 ? 662 : 780 });
      await expect(more).toBeInViewport({ ratio: 1 });
      if (width < 900) {
        await expect(show).toBeInViewport({ ratio: 1 });
        await show.click();
      }
      await actions.last().scrollIntoViewIfNeeded();
      await expect(hide).toBeInViewport({ ratio: 1 });
      await expect(actions.last()).toBeInViewport({ ratio: 1 });
      await expect.poll(() => actions.evaluateAll(buttons => buttons.every(btn => {
        const bounds = btn.getBoundingClientRect();
        return bounds.right <= innerWidth && bounds.left >= 0;
      }))).toBe(true);
      await page.screenshot({ path: info.outputPath(`progress-${width}.png`) });
      await hide.click();
      await expect(show).toBeInViewport({ ratio: 1 });
      await expect(editor).toHaveText("Keep this draft");
      if (width >= 900) {
        await show.click();
        await expect(hide).toBeInViewport({ ratio: 1 });
      }
    }
    await hide.click();
    await more.click();
    await page.getByRole("menuitem", { name: "Link issue" }).click();
    await expect(search).toBeVisible();
    await search.press("Escape");
    await show.click();
    await actions.first().press("Enter");
    await expect(actions).toHaveCount(titles.length - 1);
    await page.getByRole("button", { name: "Undo", exact: true }).click();
    await expect(actions).toHaveCount(titles.length);
  } finally {
    await api.authedFetch(`/api/projects/${id}`, { method: "DELETE" });
    await api.cleanup();
  }
});
