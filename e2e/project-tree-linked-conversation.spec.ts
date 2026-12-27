import { expect as playwrightExpect, test, type Locator } from "@playwright/test";
import pg from "pg";
import { TestApiClient, treeDaemonHeaders } from "./fixtures";

const expect = playwrightExpect.configure({ timeout: 25_000 });
test("Research chat and issue activity share scoped context without cross-posting", async ({ page }) => {
  test.setTimeout(480_000);
  if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to the disposable replay database");
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`linked-chat-${suffix}@multica.ai`, "Researcher");
  const workspace = await api.ensureWorkspace("Linked conversations", `linked-chat-${suffix}`);
  await api.markUserOnboarded();

  async function request<T>(path: string, body?: object): Promise<T> {
    const response = await api.authedFetch(path, body && { method: "POST", body: JSON.stringify(body) });
    expect(response.status, `${path} ${response.statusText}`).toBe(body ? 201 : 200);
    return response.json();
  }

  const { id } = await request<{ id: string }>("/api/projects", { title: "Boundary estimates", mode: "development" });
  const project = `/api/projects/${id}`;
  const tree = `/${workspace.slug}/projects/${id}?view=tree`;
  const issuePath = (issueId: string) => `/${workspace.slug}/issues/${issueId}`;
  const activity = (issueId: string) => `/api/issues/${issueId}/comments`;
  const runs = (issueId: string) => request<{ id: string; agent_id: string; runtime_id: string }[]>(`/api/issues/${issueId}/task-runs`);
  const contents = async (path: string) => (await request<{ content: string }[]>(path)).map((row) => row.content);

  try {
    // Research projects reject standalone issues. Link existing issues after switching modes.
    const leftIssue = await api.createIssue("Left estimate", { project_id: id, status: "backlog" });
    const rightIssue = await api.createIssue("Right estimate", { project_id: id, status: "backlog" });
    const switched = await api.authedFetch(project, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
    expect(switched.status).toBe(200);
    const { node: root } = await request<{ node: { id: string } }>(`${project}/nodes`, { title: "Estimates" });
    async function branch(title: string, issueId: string) {
      const { node } = await request<{ node: { id: string; issue_id: string } }>(`${project}/nodes/${root.id}/branches`, {
        title, relation_type: "AND", issue_id: issueId,
      });
      expect(node.issue_id).toBe(issueId);
      return { ...node, title };
    }

    const left = await branch("Left endpoint", leftIssue.id);
    const right = await branch("Right endpoint", rightIssue.id);
    const manager = await api.seedProjectManager(id);
    const { manager_issue_id: managerIssue } = await request<{ manager_issue_id: string }>(project);
    const leftNote = "The left endpoint is included.";
    const leftQuestion = "What does the left estimate assume?";
    const rightNote = "The right endpoint is excluded.";
    const rightReply = "The one-sided limit exists.";
    const mainQuestion = "Which assumptions are shared?";
    const managerNote = "Review both estimates before scheduling.";
    // Seed history without activating a management task that could absorb the question.
    const savedNote = await request<{ id: string }>(activity(managerIssue), {
      content: managerNote, suppress_agent_ids: [manager.id],
    });
    const savedRightNote = await request<{ id: string }>(activity(right.issue_id), { content: rightNote });
    await api.seedPropositionReply(id, right.id, rightReply);

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1600, height: 960 });
    const history = page.getByRole("log");
    const managerComment = history.locator(`#comment-${savedNote.id}`);
    const sends: { node_id?: string | null; message_id: string; content: string }[] = [];
    page.on("request", (request) => {
      if (request.url().endsWith(`${project}/steer`) && request.method() === "POST") sends.push(request.postDataJSON());
    });
    const card = (nodeId: string) => page.locator(`[data-proposition-id="${nodeId}"]`);
    const visible = async (scope: Locator, text: string) => {
      await expect(scope.getByText(text, { exact: true })).toHaveCount(1, { timeout: 60_000 });
      await expect(scope.getByText(text, { exact: true })).toBeVisible({ timeout: 60_000 });
    };
    const composer = page.getByTestId("issue-comment-composer");
    const shell = composer.getByTestId("comment-composer-shell");
    async function ask(question: string, issue: string) {
      await expect(composer).toHaveCount(1);
      if (await shell.isVisible()) await shell.click();
      await page.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]").fill(question);
      const saved = page.waitForResponse((response) =>
        response.url().endsWith(activity(issue)) && response.request().method() === "POST",
      );
      await page.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true }).click();
      const response = await saved;
      expect(response.status()).toBe(201);
      await visible(history, question);
      return (await response.json()).id as string;
    }
    const body = page.locator("body");
    const comments = body.locator('li[id^="comment-"]');
    await page.goto(tree);
    await expect(managerComment).toBeVisible({ timeout: 60_000 });
    await card(left.id).click();
    await expect(page).toHaveURL(new RegExp(`node=${left.id}`));
    await page.getByTestId("comment-composer-shell").click({ timeout: 35_000 });
    const editor = page.locator(
      '.ProseMirror[data-placeholder="Leave a comment..."], .ProseMirror:has([data-placeholder="Leave a comment..."])',
    );
    await editor.fill(leftNote);
    const posted = page.waitForResponse((response) =>
      response.url().endsWith(activity(left.issue_id)) && response.request().method() === "POST",
    );
    await page.keyboard.press("ControlOrMeta+Enter");
    expect((await posted).status()).toBe(201);
    await visible(comments, leftNote);

    await ask(leftQuestion, left.issue_id);
    await page.getByRole("button", { name: "Fit tree to view" }).click();
    await card(right.id).click();
    await visible(history, rightReply);
    await expect(history).not.toContainText(leftQuestion);
    await page.goto(tree);
    await expect(managerComment).toBeVisible();
    await expect(composer).toHaveCount(1);
    expect(await runs(managerIssue)).toEqual([]);
    await page.goto(issuePath(managerIssue) + `#comment-${savedNote.id}`);
    await expect(managerComment).toBeInViewport();
    expect(await runs(managerIssue)).toEqual([]);
    const mainCommentId = await ask(mainQuestion, managerIssue);
    // The fixture can queue a reply but never runs an agent.
    const reply = await runs(managerIssue);
    expect(reply).toMatchObject([{ agent_id: manager.id }]);
    await expect(history.locator(`#comment-${mainCommentId}`)).toBeVisible();

    await page.goto(tree);
    await visible(history, mainQuestion);
    await visible(history, managerNote);
    await expect(history).toHaveCount(1);
    await page.getByRole("tab", { name: "Home", exact: true }).click();
    await page.getByRole("button", { name: "Manager", exact: true }).click();
    await expect(page).toHaveURL(/view=chat$/);
    await visible(history, mainQuestion);
    await page.goBack();
    await expect(page).toHaveURL(/view=home$/);
    await page.goto(tree + "&chat=main");
    await visible(history, mainQuestion);

    const scopes = [
      { title: "Main Agent", issue: managerIssue, note: managerNote, message: mainQuestion, node: null },
      { title: left.title, issue: left.issue_id, note: leftNote, message: leftQuestion, node: left.id },
      { title: right.title, issue: right.issue_id, note: rightNote, message: rightReply, node: right.id },
    ];
    for (const scope of scopes) {
      // A slow browser replay can outlive the runtime freshness window.
      // Keep the fixture online until it claims the queued management turn.
      const heartbeat = await api.authedFetch("/api/daemon/heartbeat", {
        method: "POST", headers: treeDaemonHeaders, body: JSON.stringify({ runtime_id: reply[0]!.runtime_id }),
      });
      expect(heartbeat.status).toBe(200);
      const { title, issue, note, message, node } = scope;
      if (node) {
        await page.getByRole("button", { name: "Fit tree to view" }).click();
        await card(node).click();
      }
      const chat = page.getByRole("region", { name: title, exact: true });
      await visible(history, message);
      await visible(history, note);
      const others = scopes.filter((other) => other !== scope);
      for (const other of others) {
        await expect(chat).not.toContainText(other.note);
        await expect(chat).not.toContainText(other.message);
      }

      const issueLink = chat.getByRole("link", { name: node ? "Open linked issue" : "Open manager log" });
      await expect(issueLink).toHaveAttribute("href", issuePath(issue));
      await issueLink.click();
      await expect(page).toHaveURL(/\/issues\/[A-Z]+-\d+$/, { timeout: 60_000 });
      await visible(comments, note);
      await page.reload();
      await visible(comments, note);
      await visible(history, message);
      await expect(history).toHaveCount(1);
      await expect(composer).toHaveCount(1);
      await expect(page.getByRole("button", { name: /^(Show|Hide) issue details$/ }).first()).toBeVisible();
      expect((await runs(issue)).map((run) => run.id)).toEqual(node ? [] : [reply[0]!.id]);
      for (const other of others) {
        await expect(body).not.toContainText(other.note);
        await expect(body).not.toContainText(other.message);
      }

      if (node) {
        await expect(page.getByRole("link", { name: `Show ${title} in Tree` })).toHaveAttribute("href", new RegExp(`view=tree&node=${node}$`));
      }
      await expect(page.getByRole("link", { name: "Open chat", exact: true })).toHaveCount(0);
      await page.goto(tree.replace("view=tree", "view=chat") + (node ? `&node=${node}` : ""));
      await expect(page.getByRole("region", { name: title, exact: true })).toBeVisible({ timeout: 45_000 });
      await visible(history, message);
      await page.reload();
      await visible(history, message);
      await visible(history, note);
      await expect(page.getByRole("tab", { name: "Chat", exact: true })).toHaveAttribute("aria-selected", "true");
      await expect(page.getByRole("button", { name: "Fit tree to view" })).toBeHidden();
      await page.getByRole("tab", { name: "Tree", exact: true }).click();
      await visible(history, message);
    }

    for (const { issue, node, message, note } of scopes) {
      expect(await contents(`${project}/messages${node ? `?node_id=${node}` : ""}`)).toEqual(node === right.id ? [rightReply] : []);
      expect(await contents(activity(issue))).toEqual(node === right.id ? [note] : [note, message]);
      expect((await runs(issue)).map((run) => run.id)).toEqual(node ? [] : [reply[0]!.id]);
    }

    // A live issue thread appears without opening context or reloading.
    // Explicit replies use the issue composer, never the chat dispatch path.
    const incoming = await request<{ id: string }>(activity(right.issue_id), { content: "Check the boundary again." });
    await visible(history, "Check the boundary again.");
    const row = history.getByRole("listitem").filter({ hasText: "Check the boundary again." });
    await row.getByRole("button", { name: "Reply", exact: true }).click();
    const answer = "Checked at the endpoint.";
    await expect(row.locator(".ProseMirror")).toHaveCount(0);
    await expect(composer.locator("blockquote")).toContainText("Check the boundary again.");
    await expect(composer.locator(".ProseMirror")).toBeFocused();
    await page.keyboard.type(answer);
    const accepted = page.waitForResponse((response) =>
      response.url().endsWith(activity(right.issue_id)) && response.request().method() === "POST",
    );
    await composer.getByRole("button", { name: "Send", exact: true }).click();
    expect(await (await accepted).json()).toMatchObject({ content: answer, parent_id: incoming.id });
    await visible(history, answer);
    await page.reload();
    await visible(history, answer);
    expect(await contents(`${project}/messages?node_id=${right.id}`)).toEqual([rightReply]);
    expect(await runs(right.issue_id)).toEqual([]);

    // Inspect the reply as the fixture runtime. No provider or daemon is started.
    const claim = await api.authedFetch(`/api/daemon/runtimes/${reply[0]!.runtime_id}/tasks/claim`, {
      method: "POST", headers: treeDaemonHeaders, body: "{}",
    });
    expect(claim.status).toBe(200);
    expect(await claim.json()).toMatchObject({
      task: {
        id: reply[0]!.id,
        issue_id: managerIssue,
        trigger_comment_id: mainCommentId,
      },
    });

    // Only the issue records exist. Both surfaces should present them as
    // ordinary agent messages without asking the provider to send a copy.
    const database = new pg.Client(process.env.DATABASE_URL);
    await database.connect();
    try {
      for (const issue of [managerIssue, right.issue_id]) {
        await database.query(`
          INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
          SELECT workspace_id, id, 'agent', $2, $3 FROM issue WHERE id = $1 AND project_id = $4
        `, [issue, manager.id, "Review for " + issue, id]);
      }
    } finally {
      await database.end();
    }
    for (const { issue, node } of scopes.filter((scope) => scope.node !== left.id)) {
      await page.goto(tree + (node ? "&node=" + node : "&chat=main"));
      const agentMessages = history.locator('[data-message-role="agent"]');
      await visible(agentMessages, "Review for " + issue);
      await expect(history.locator('li[id^="comment-"]').first()).toBeVisible();
      await expect(history).not.toContainText("Review for " + (node ? managerIssue : right.issue_id));
      await page.reload();
      await visible(agentMessages, "Review for " + issue);
      expect(await contents(`${project}/messages${node ? `?node_id=${node}` : ""}`)).toEqual(node === right.id ? [rightReply] : []);
      expect((await runs(issue)).map((run) => run.id)).toEqual(node ? [] : [reply[0]!.id]);
    }
    // Make the original Manager comment older than both initial pages.
    const seeded = new pg.Client(process.env.DATABASE_URL);
    await seeded.connect();
    try {
      await seeded.query(`
        INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
        SELECT issue.workspace_id, issue.id, 'agent', $2, 'Manager history ' || entry.n
        FROM issue CROSS JOIN generate_series(1, 65) AS entry(n) WHERE issue.id = $1
      `, [managerIssue, manager.id]);
      await seeded.query(`
        INSERT INTO node_messages (workspace_id, project_id, role, content, created_at)
        SELECT workspace_id, id, 'agent', 'Research history ' || entry.n,
          now() - (66 - entry.n) * interval '1 millisecond'
        FROM project CROSS JOIN generate_series(1, 65) AS entry(n) WHERE id = $1
      `, [id]);
    } finally {
      await seeded.end();
    }
    const boundedReads: URL[] = [];
    page.on("request", (request) => {
      const url = new URL(request.url());
      if (request.method() === "GET" && [
        `${project}/messages`, `/api/issues/${managerIssue}/timeline`,
      ].includes(url.pathname)) boundedReads.push(url);
    });
    await page.goto(issuePath(managerIssue));
    await expect(history.getByText("Research history 65", { exact: true })).toBeVisible({ timeout: 45_000 });
    await expect(managerComment).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Load previous conversation" })).toBeVisible();
    expect(boundedReads.map((url) => url.pathname)).toEqual(expect.arrayContaining([
      `${project}/messages`, `/api/issues/${managerIssue}/timeline`,
    ]));
    expect(boundedReads.every((url) => url.searchParams.get("limit") === "60")).toBe(true);
    await page.goto(issuePath(rightIssue.identifier));
    await page.goto(issuePath(managerIssue) + `#comment-${savedNote.id}`);
    await expect(managerComment).toBeInViewport({ timeout: 45_000 });
    expect(boundedReads.some((url) => url.searchParams.has("before"))).toBe(true);
    expect((await runs(managerIssue)).map((run) => run.id)).toEqual([reply[0]!.id]);
    await page.goto(`/${workspace.slug}/issues`);
    await page.getByText(rightIssue.title, { exact: true }).first().click();
    await visible(history, rightReply);
    await expect(composer).toHaveCount(1);

    const assignment = await api.authedFetch(`/api/issues/${right.issue_id}`, {
      method: "PUT",
      body: JSON.stringify({ assignee_type: "agent", assignee_id: manager.id, suppress_run: true }),
    });
    expect(assignment.ok).toBe(true);
    await page.goto(issuePath(rightIssue.identifier) + `#comment-${savedRightNote.id}`);
    await expect(history.locator(`#comment-${savedRightNote.id}`)).toBeInViewport();
    await visible(history, rightReply);
    await expect(history).not.toContainText(mainQuestion);
    await expect(history).not.toContainText(leftQuestion);
    expect(await runs(right.issue_id)).toEqual([]);
    const nodeQuestion = "Ask the right endpoint manager";
    const nodeCommentId = await ask(nodeQuestion, right.issue_id);
    const nodeRuns = await runs(right.issue_id);
    expect(nodeRuns).toMatchObject([{ agent_id: manager.id }]);
    await expect(history.locator(`#comment-${nodeCommentId}`)).toBeVisible();
    expect(await contents(`${project}/messages?node_id=${right.id}`)).toEqual([rightReply]);
    expect(await contents(`${project}/messages`)).not.toContain(nodeQuestion);
    expect((await runs(managerIssue)).map((run) => run.id)).toEqual([reply[0]!.id]);
    expect(sends).toHaveLength(0);

    const commentsBeforeUpload = await contents(activity(right.issue_id));
    const file = { name: "node-evidence.txt", mimeType: "text/plain", buffer: Buffer.from("Node evidence") };
    await page.goto(issuePath(rightIssue.identifier));
    await expect(composer).toHaveCount(1);
    const fileInput = page.getByTestId("issue-comment-composer").locator('input[type="file"]');
    const draftEditor = page.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]");
    if (await shell.isVisible()) await shell.click();
    await fileInput.setInputFiles({ ...file, name: "discard-linked.txt" });
    await expect(page.locator(".file-card-node")).toContainText("discard-linked.txt");
    await draftEditor.focus();
    await draftEditor.press("ControlOrMeta+A");
    await draftEditor.press("Backspace");
    await expect(page.locator(".file-card-node")).toHaveCount(0);

    let finishUpload!: () => void;
    const finish = new Promise<void>((resolve) => { finishUpload = resolve; });
    await page.route("**/api/upload-file", async (route) => {
      await finish;
      await route.continue();
    }, { times: 1 });
    const started = page.waitForRequest("**/api/upload-file");
    try {
      await fileInput.setInputFiles(file);
      await started;
      await expect(page.getByTestId("issue-comment-composer").getByRole("button", { name: "Uploading…", exact: true })).toBeDisabled();
      await draftEditor.press("ControlOrMeta+Enter");
    } finally {
      finishUpload();
    }
    await expect(page.locator(".file-card-node")).toContainText(file.name);
    expect(await contents(activity(right.issue_id))).toEqual(commentsBeforeUpload);
    const attached = page.waitForResponse((response) =>
      response.url().endsWith(activity(right.issue_id)) && response.request().method() === "POST",
    );
    await page.getByTestId("issue-comment-composer").getByRole("button", { name: "Send", exact: true }).click();
    const savedAttachment = await (await attached).json();
    expect(savedAttachment.attachments).toMatchObject([{ filename: file.name, comment_id: savedAttachment.id }]);
    await page.reload();
    const linkedAttachment = history.locator(`#comment-${savedAttachment.id}`);
    await expect(linkedAttachment).toContainText(file.name);
    await expect(page.getByRole("link", { name: "Open chat", exact: true })).toHaveCount(0);
    await page.goto(tree.replace("view=tree", "view=chat") + `&node=${right.id}`);
    await expect(linkedAttachment).toContainText(file.name);
    await expect(linkedAttachment).toHaveCount(1);

    await page.goto(tree + `&node=${root.id}`);
    const unlinkedFile = { ...file, name: "unlinked-evidence.txt" };
    const unlinkedInput = page.getByTestId("research-comment-composer").locator('input[type="file"]');
    await unlinkedInput.setInputFiles({ ...file, name: "discard.txt" });
    await page.getByRole("button", { name: "Remove attachment discard.txt" }).click();
    await expect(page.getByRole("button", { name: "Send instruction" })).toBeDisabled();
    await unlinkedInput.setInputFiles(unlinkedFile);
    await page.getByRole("button", { name: "Send instruction" }).click();
    await visible(history, unlinkedFile.name);
    await page.reload();
    await visible(history, unlinkedFile.name);
    expect(await request(`${project}/messages?node_id=${root.id}`)).toMatchObject([
      { content: "", attachments: [{ filename: unlinkedFile.name }] },
    ]);
    await expect(page.getByRole("link", { name: "Open linked issue" })).toHaveCount(0);

  } finally {
    await api.cleanup();
    await api.authedFetch(project, { method: "DELETE" });
  }
});
