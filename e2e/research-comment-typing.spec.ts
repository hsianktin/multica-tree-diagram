import { chromium, expect, test } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

test.use({ actionTimeout: 20_000 });

test("typing stays in the composer with long Research histories", async ({ page: webPage }) => {
  test.setTimeout(240_000);
  if (!process.env.DATABASE_URL) throw new Error("Set DATABASE_URL to the disposable benchmark database");
  const desktopEndpoint = process.env.PLAYWRIGHT_DESKTOP_CDP;
  const browser = desktopEndpoint ? await chromium.connectOverCDP(desktopEndpoint) : undefined;
  const page = browser?.contexts()[0]?.pages()[0] ?? webPage;
  page.on("pageerror", (error) => console.log("Browser page error:", error.stack));
  page.on("console", (message) => { if (message.type() === "error") console.log("Browser error:", message.text().slice(0, 450)); });
  const baseline = process.env.RESEARCH_TYPING_BASELINE === "1";
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`typing-${suffix}@multica.ai`, "Research typing");
  const workspace = await api.ensureWorkspace("Typing benchmark", `typing-${suffix}`);
  await api.markUserOnboarded();

  async function post(path: string, data: object) {
    const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify(data) });
    expect(response.status).toBe(201);
    return response.json();
  }
  const { id } = await post("/api/projects", { title: "Typing benchmark", mode: "development" });
  const project = `/api/projects/${id}`;
  try {
    const ordinary = await api.createIssue("Ordinary issue");
    const linked = await api.createIssue("Linked node", { project_id: id, status: "backlog" });
    const switched = await api.authedFetch(project, { method: "PUT", body: JSON.stringify({ mode: "research" }) });
    expect(switched.ok).toBe(true);
    const { node: unlinked } = await post(`${project}/nodes`, { title: "Unlinked node" });
    const { node } = await post(`${project}/nodes/${unlinked.id}/branches`, { title: "Linked node", relation_type: "AND", issue_id: linked.id });
    const manager = await api.seedProjectManager(id);
    const { manager_issue_id: main } = await (await api.authedFetch(project)).json();
    const { identifier: mainIdentifier } = await (await api.authedFetch(`/api/issues/${main}`)).json();

    const db = new pg.Client(process.env.DATABASE_URL);
    await db.connect();
    try {
      await db.query(`
        INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, created_at)
        SELECT workspace_id, id, 'agent', $2, 'Typing history ' || n, date_trunc('second', now()) - n * interval '1 second'
        FROM issue CROSS JOIN generate_series(1, 80) n WHERE id = ANY($1::uuid[])
      `, [[main, linked.id, ordinary.id], manager.id]);
      await db.query(`
        INSERT INTO node_messages (workspace_id, project_id, node_id, role, content, created_at)
        SELECT workspace_id, project_id, id, 'agent', 'Typing history ' || n, date_trunc('second', now()) - n * interval '1 second'
        FROM proposition_nodes CROSS JOIN generate_series(1, 80) n WHERE id = ANY($1::uuid[])
      `, [[unlinked.id, node.id]]);
      await db.query(`
        INSERT INTO node_messages (workspace_id, project_id, role, content, created_at)
        SELECT workspace_id, id, 'agent', 'Typing history ' || n, date_trunc('second', now()) - n * interval '1 second'
        FROM project CROSS JOIN generate_series(1, 80) n WHERE id = $1
      `, [id]);
    } finally {
      await db.end();
    }

    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      // React's development renderer reports committed fibers to DevTools.
      // PerformedWork marks a component that ran during this commit.
      type Fiber = { type?: { name?: string }; flags: number; child?: Fiber; sibling?: Fiber };
      const counts: Record<string, number> = {};
      const renderers = new Map<number, unknown>();
      const previous = new WeakMap<object, WeakSet<Fiber>>();
      Object.assign(window, {
        researchTypingCounts: counts,
        __REACT_DEVTOOLS_GLOBAL_HOOK__: {
          supportsFiber: true,
          renderers,
          inject: (renderer: unknown) => {
            const id = renderers.size + 1;
            renderers.set(id, renderer);
            return id;
          },
          onCommitFiberRoot: (_renderer: number, root: { current: Fiber }) => {
            const before = previous.get(root);
            const after = new WeakSet<Fiber>();
            function visit(fiber?: Fiber) {
              for (let current = fiber; current; current = current.sibling) {
                after.add(current);
                const name = current.type?.name;
                if (name && !before?.has(current) && (current.flags & 1) &&
                    ["IssueDetail", "ResearchChatWithoutIssue", "ProjectChatMessage", "ProjectTreeConversation"].includes(name)) {
                  counts[name] = (counts[name] ?? 0) + 1;
                }
                visit(current.child);
              }
            }
            visit(root.current);
            previous.set(root, after);
          },
        },
      });
    }, api.getToken());

    const issuePath = (issue: string) => `/${workspace.slug}/issues/${issue}`;
    const chat = `/${workspace.slug}/projects/${id}?view=chat`;
    const names = ["main", "linkedNode", "unlinkedNode", "ordinary"] as const;
    const paths = [issuePath(mainIdentifier), issuePath(linked.identifier), `${chat}&node=${unlinked.id}`, issuePath(ordinary.identifier)];
    let historyReads = 0;
    page.on("request", (request) => {
      if (request.method() === "GET" && /\/(messages|timeline)$/.test(new URL(request.url()).pathname)) historyReads++;
    });

    if (desktopEndpoint) {
      await page.reload();
      await expect(page.getByRole("link", { name: "Projects", exact: true }).first()).toBeVisible({ timeout: 90_000 });
    }
    async function navigate(path: string) {
      if (desktopEndpoint) {
        await page.evaluate((to) => {
          window.dispatchEvent(new CustomEvent("multica:navigate", { detail: { path: to } }));
        }, path);
      } else {
        await page.goto(path);
      }
    }

    for (const [index, name] of names.entries()) {
      await navigate(paths[index]!);
      await expect(page.getByRole("log").getByText("Typing history 1", { exact: true }).first()).toBeVisible({ timeout: 60_000 });
      const textarea = name === "unlinkedNode" || (baseline && name !== "ordinary");
      const shell = page.getByTestId("comment-composer-shell");
      if (baseline && !textarea) await shell.evaluate((element) => {
        element.parentElement?.setAttribute("data-testid", "issue-comment-composer");
      });
      const editor = textarea ? page.getByRole("textbox", { name: /^Target:/ }) :
        page.getByTestId("issue-comment-composer").locator(".ProseMirror[contenteditable=true]");
      if (!textarea) {
        await expect(shell.or(editor).first()).toBeVisible({ timeout: 30_000 });
        if (await shell.isVisible()) await shell.press("Enter");
      }
      await editor.focus();
      await editor.pressSequentially("ab");
      await editor.press("ControlOrMeta+A");
      await editor.press("Backspace");
      await page.evaluate(() => {
        const state = window as unknown as { researchTypingCounts: Record<string, number> };
        for (const key of Object.keys(state.researchTypingCounts)) delete state.researchTypingCounts[key];
      });
      historyReads = 0;
      const sample = "abcdefgh";
      const start = performance.now();
      await editor.pressSequentially(sample);
      const duration = Math.round(performance.now() - start);
      const renders = await page.evaluate(() => (window as unknown as { researchTypingCounts: Record<string, number> }).researchTypingCounts);
      console.log(JSON.stringify({ baseline, name, keys: sample.length, duration, renders, historyReads }));
      expect(historyReads).toBe(0);
      if (!baseline) expect.soft(Object.values(renders).reduce((sum, n) => sum + n, 0)).toBe(0);
      if (baseline && name !== "ordinary") expect(Object.values(renders).some((count) => count > 0)).toBe(true);
      if (name === "unlinkedNode") {
        await page.getByRole("button", { name: "Main Agent", exact: true }).click();
        await expect(page.getByRole("textbox", { name: /^Target: Unlinked node/ })).toHaveCount(0);
        await navigate(paths[index]!);
        await expect(editor).toHaveValue(sample);
      }
    }
  } finally {
    await api.cleanup();
    await api.authedFetch(project, { method: "DELETE" });
    await browser?.close();
  }
});
