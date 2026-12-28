import { test, expect as baseExpect } from "@playwright/test";
import pg from "pg";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}
test.use({ locale: "zh-CN" });
const expect = baseExpect.configure({ timeout: 30_000 });

test("workspace home follows issues, research and compute without duplicating work", async ({
  page,
}, info) => {
  test.setTimeout(240_000);
  if (!process.env.DATABASE_URL) throw new Error("Use a disposable replay database");
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  const user = await api.login(`home-${suffix}@multica.ai`, "Researcher");
  const ws = await api.ensureWorkspace("Observatory", "home-" + suffix);
  await api.markUserOnboarded();
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  const post = async (path: string, body: object) => {
    const response = await api.authedFetch(path, { method: "POST", body: JSON.stringify(body) });
    expect(response.ok, path + " " + response.status).toBe(true);
    return response.json();
  };
  const dev = await post("/api/projects", {
    title: "光谱观测站",
    mode: "development",
    description: "## 项目目标\n\n建立可复现的光谱观测与校准流程，发布可独立复核的分析结果。\n\n## 共享约定\n\n- 固定随机种子，保留输入数据版本。\n- 所有图表记录生成命令与参数。\n- 每项结论先由独立任务复核，再合并报告。\n\n本项目采用模拟观测数据，用于演示协作流程。",
  });
  const research = await post("/api/projects", { title: "风暴潮预测", mode: "development" });
  const quiet = await post("/api/projects", { title: "往期观测", mode: "development", status: "in_progress" });
  try {
    const lead = await api.seedProjectManager(dev.id);
    const parent = await api.createIssue("导出高清光谱图", { project_id: dev.id, status: "in_progress" });
    const child = await api.createIssue("复核导出分辨率", {
      project_id: dev.id,
      parent_issue_id: parent.id,
      status: "blocked",
      assignee_type: "member",
      assignee_id: user.user.id,
    });
    const task = await api.createIssue("模拟不同边界条件", { project_id: research.id, status: "todo" });
    expect(
      (
        await api.authedFetch("/api/projects/" + research.id, {
          method: "PUT",
          body: JSON.stringify({ mode: "research" }),
        })
      ).ok,
    ).toBe(true);
    const node = { node: await api.mappedNode(research.id, task.id, "检验近岸水位对潮差的敏感性") };
    const run = async (issueId: string, hours: number, end: number) => {
      await db.query(
        `INSERT INTO agent_task_queue(agent_id,issue_id,status,started_at,completed_at)
        VALUES ($1,$2,'completed',now()-$3::int*interval '1 hour',now()-$4::int*interval '1 hour')`,
        [lead.id, issueId, hours, end],
      );
    };
    await run(child.id, 22, 19);
    await run(parent.id, 11, 9);
    await run(task.id, 14, 11);
    const { rows: live } = await db.query<{ id: string }>(
      `INSERT INTO agent_task_queue(agent_id,runtime_id,issue_id,status,started_at)
       SELECT a.id,a.runtime_id,work.issue_id,'running',now()-work.elapsed
       FROM agent a CROSS JOIN (VALUES ($2::uuid, interval '15 minutes'), ($3::uuid, interval '1 hour'))
         AS work(issue_id, elapsed)
       WHERE a.id=$1
       RETURNING id`,
      [lead.id, child.id, task.id],
    );
    const waitId = crypto.randomUUID();
    await db.query(
      `INSERT INTO event_subscription(id,workspace_id,creator_user_id,agent_id,issue_id,condition,resource_key,created_at,next_check_at)
       VALUES ($1,$2,$3,$4,$5,'{"kind":"quota.available","provider":"codex","min_remaining":20}','quota:codex:e2e',
         now()-interval '1 hour',now()+interval '1 hour')`,
      [waitId, ws.id, user.user.id, lead.id, child.id],
    );
    const older = await api.createIssue("核对旧版图例", { project_id: dev.id, status: "done" });
    await run(older.id, 33, 31);
    for (const [i, title] of [
      "同步观测数据",
      "修复目录页断链",
      "更新观测站图标",
      "整理观测日志",
      "核对归档时间",
    ].entries()) {
      const entry = await api.createIssue(title, {
        project_id: dev.id,
        status: i % 2 ? "done" : "in_progress",
      });
      await run(entry.id, 17 - i * 2, 12 - i * 2);
    }
    const waiting = await api.createIssue("核对旧观测记录", {
      project_id: quiet.id,
      status: "in_review",
      assignee_type: "member",
      assignee_id: user.user.id,
    });
    await run(waiting.id, 481, 480);
    // Neither the blocked child nor this review needs the viewer. A mention does.
    const { rows: [asked] } = await db.query<{ id: string }>(
      `INSERT INTO comment(issue_id,workspace_id,author_type,author_id,content,created_at)
       VALUES ($1,$2,'agent',$3,$4,now()-interval '30 minutes') RETURNING id`,
      [child.id, ws.id, lead.id, `[@Researcher](mention://member/${user.user.id}) 导出用哪种分辨率？`],
    );
    const jobId = crypto.randomUUID();
    const started = new Date(Date.now() - 5 * 60000).toISOString();
    await post("/api/daemon/compute/report", {
      daemon_id: "station-" + suffix,
      workspace_id: ws.id,
      hostname: "reef",
      host: { cpus: 4, mem_total_bytes: 16 * 1024 ** 3, mem_available_bytes: 10 * 1024 ** 3, load1: 1.6, disk_total_bytes: 256 * 1024 ** 3, disk_free_bytes: 184 * 1024 ** 3, jobs_running: 1, jobs_rss_bytes: 3 * 1024 ** 3, jobs_cores: 2 },
      jobs: [
        {
          id: jobId,
          workload: "simulation",
          class: "production",
          status: "running",
          owner_issue_id: task.id,
          owner_agent_id: lead.id,
          created_at: started,
          started_at: started,
          progress: { done: 62, total: 100, percent: 62, unit: "steps", rate_short: 0.21, rate_long: 0.21, eta_seconds: 180, trend: "steady" },
          prediction: { peak_rss_bytes: 4 * 1024 ** 3, cores: 2, disk_bytes: 1024 ** 3, wall_seconds: 480, basis: "synthetic pilot" },
          resources: { cpu_util: 1.8, rss_bytes: 3 * 1024 ** 3, peak_rss_bytes: 3 * 1024 ** 3, wall_seconds: 300, cpu_seconds: 540, processes: 2 },
        },
      ],
    });
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      localStorage.setItem("theme", "light");
    }, api.getToken());
    await page.setViewportSize({ width: 1060, height: 700 });
    const path = "/" + ws.slug + "/home";
    await page.goto(path);
    const home = page.getByTestId("workspace-home");
    const group = home.locator(`[data-work-id="${parent.id}"]`);
    await expect(group).toHaveCount(1);
    const reminder = home.locator(`[data-stale-id="${quiet.id}"]`);
    await expect(reminder.getByRole("link")).toHaveAttribute("href", new RegExp("/issues/" + waiting.identifier + "$"));
    await expect(reminder).toContainText(/20\s*天/);
    await expect(group).toContainText("等你处理");
    const workflow = group.locator("[data-home-workflow]");
    const childAttention = group.locator("[data-home-attention]");
    await expect(workflow).toHaveAttribute("data-home-workflow", "in_progress");
    await expect(workflow).toHaveText("进行中");
    await expect(childAttention).toHaveText("关联任务 · 受阻");
    // Direct DB change emits no websocket event; the explicit Home refresh
    // must show the real root as blocked, even with a running child.
    await db.query("UPDATE issue SET status='blocked' WHERE id=$1", [parent.id]);
    await home.getByRole("button", { name: "刷新", exact: true }).click();
    await expect(workflow).toHaveAttribute("data-home-workflow", "blocked");
    await expect(workflow).toHaveText("受阻");
    await expect(group.locator("[data-home-state]")).toHaveAttribute("data-home-state", "running");
    await expect(childAttention).toHaveText("关联任务 · 受阻");
    // The normal issue update emits issue:updated. Verify the transition
    // arrives before the 15-second polling fallback.
    await api.updateIssue(parent.id, { status: "in_progress" });
    await expect(workflow).toHaveAttribute("data-home-workflow", "in_progress", { timeout: 12_000 });
    await expect(childAttention).toHaveText("关联任务 · 受阻");
    await expect(group).toContainText("等你处理");
    // A running sibling and the live wait have distinct tracks and reasons.
    await expect(group).toContainText("资源等待");
    await expect(group.locator("[data-home-state]")).toHaveAttribute("data-home-state", "running");
    await expect(group.getByRole("img", { name: /等待.*额度.*20%/ }).first()).toBeVisible();

    await expect(home.locator(`[data-work-id="${child.id}"]`)).toHaveCount(0);
    await expect(home.getByText(older.title)).toHaveCount(0);
    const nodeLine = home.locator(`[data-work-id="${node.node.id}"]`);
    await expect(nodeLine).toContainText("62%");
    await expect(nodeLine.getByRole("link", { name: /计算作业/ })).toHaveAttribute(
      "href",
      new RegExp("job=" + jobId),
    );
    await expect(nodeLine.getByText("已证明")).toHaveCount(0);
    // Both projects have a running task. The more recent Compute start breaks the tie.
    await expect
      .poll(() =>
        home.locator("[data-home-section]").evaluateAll((els) => els.map((el) => el.getAttribute("aria-label"))),
      )
      .toEqual(["风暴潮预测", "光谱观测站"]);
    await expect(nodeLine.getByText("检验近岸水位对潮差的敏感性")).toBeVisible();
    const running = home.getByRole("region", { name: "智能体正在执行" });
    await expect(running.getByRole("link")).toHaveCount(2);
    const bar = page.getByTestId("agent-status-bar");
    const jobs = home.getByRole("link", { name: /活跃作业/ });
    await expect(bar).toContainText("2 个任务运行中");
    await expect(bar).toContainText("计算 · 1");
    await expect(jobs).toContainText("1");
    const childLink = running.getByRole("link", { name: /复核导出分辨率/ });
    await expect(childLink).toHaveAttribute("href", new RegExp("/issues/" + child.identifier + "$"));
    await expect(childLink).toContainText("Tree test manager");
    await expect(childLink.locator("time")).toHaveText(/\d+m \d+s/);
    const toggle = running.getByRole("button", { name: /智能体正在执行/ });
    await toggle.click();
    await expect(childLink).toBeHidden();
    await toggle.click();
    await expect(childLink).toBeVisible();
    const scroll = home.locator('[data-tab-scroll-root="home"]');
    const launchers = page.getByRole("button", { name: /^(打开 ChatGPT|问 Multica)$/ });
    await expect(launchers).toHaveCount(1);
    await expect(launchers).toHaveAccessibleName("问 Multica");
    const sizes = [[1440, 850], [1060, 850], [768, 1024], [360, 740], [320, 568], [390, 850]] as const;
    for (const [width, height] of sizes) {
      await page.setViewportSize({ width, height });
      await expect.poll(() => home.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
      // At 360 × 740 the chat button used to intercept the second project's link.
      const bottom = await scroll.evaluate((el) => el.getBoundingClientRect().bottom);
      const barTop = await bar.evaluate((el) => el.getBoundingClientRect().top);
      for (const launcher of await launchers.all()) {
        const rect = await launcher.evaluate((el) => el.getBoundingClientRect().toJSON());
        expect(rect.top).toBeGreaterThanOrEqual(bottom);
        expect(rect.bottom).toBeLessThanOrEqual(barTop);
      }
      await page.screenshot({
        style: "nextjs-portal {display:none !important}",
        path: info.outputPath("home-" + width + ".png"),
      });
      if (width === 360) {
        await home.getByRole("link", { name: "光谱观测站", exact: true }).click({ trial: true });
        await scroll.evaluate((el) => { el.scrollTop = 0; });
      }
    }
    await page.emulateMedia({ reducedMotion: "reduce" });
    const fold = running.locator("[data-home-fold]").first();
    await expect(fold).toHaveCSS("transition-duration", "0s");
    await toggle.click();
    await expect(childLink).toHaveCount(0);
    await toggle.click();
    await expect(childLink).toBeVisible();
    await page.emulateMedia({ reducedMotion: "no-preference" });
    const mine = home.getByRole("group", { name: "状态" }).getByText("等你处理");
    const mentions = home.getByRole("region", { name: "等你处理" });
    await expect(mentions.getByRole("link")).toHaveCount(1);
    await expect(mentions.getByRole("link")).toContainText("Tree test manager @ 了你");
    await expect(mentions.getByRole("link")).toHaveAttribute("href", new RegExp(`/issues/${child.identifier}#comment-${asked!.id}$`));
    await mine.click();
    await expect(group).toBeVisible();
    await expect(home.locator(`[data-work-id="${waiting.id}"]`)).toHaveCount(0);
    await expect(reminder).toHaveCount(0);
    const all = home.getByRole("group", { name: "状态" }).getByText("全部");
    await all.click();
    await expect(all).toHaveAttribute("aria-pressed", "true");
    await expect(reminder).toBeVisible();
    await home.getByRole("button", { name: "3 天", exact: true }).click();
    await expect(home.getByRole("button", { name: "3 天", exact: true })).toHaveAttribute("aria-pressed", "true");
    await home.locator('section[aria-label="光谱观测站"]').getByRole("button", { name: /再显示/ }).click();
    await expect(home.getByText(older.title)).toBeVisible();
    await home.getByRole("combobox").selectOption(dev.id);
    await expect(nodeLine).toHaveCount(0);
    await expect(running.getByRole("link")).toHaveCount(1);
    await expect(childLink).toBeVisible();
    // The project filter narrows the timeline and its runs, while the bar stays workspace-wide.
    await expect(jobs).toContainText("0");
    await expect(bar).toContainText("2 个任务运行中");
    await expect(bar).toContainText("计算 · 1");
    await childLink.click();
    await expect(page).toHaveURL(new RegExp("/issues/" + child.identifier + "$"), { timeout: 100_000 });
    await page.goBack();
    await expect(childLink).toBeFocused();
    await group.getByRole("button", { name: /活动详情/ }).click();
    await expect(group.getByText(child.title, { exact: false })).toBeVisible();
    await expect(group.locator(`a[href$="/issues/${child.identifier}"]`)).toContainText("受阻");
    await page.setViewportSize({ width: 390, height: 540 });
    await scroll.evaluate((el) => {
      el.scrollTop = 90;
    });
    const parentTitle = group.getByText(parent.title, { exact: true });
    // The resource-wait panel changes how far down the parent is on small
    // screens. Capture the actual pre-navigation position after auto-scroll.
    await parentTitle.scrollIntoViewIfNeeded();
    const top = await scroll.evaluate((el) => el.scrollTop);
    expect(top).toBeGreaterThan(0);
    await parentTitle.click();
    await expect(page).toHaveURL(new RegExp("/issues/" + parent.identifier + "$"), {
      timeout: 100_000,
    });
    await page.goBack();
    await expect(home.getByRole("combobox")).toHaveValue(dev.id);
    await expect(home.getByRole("button", { name: "3 天", exact: true })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await expect(group.locator("[data-home-focus]")).toBeFocused();
    await expect(scroll).toHaveJSProperty("scrollTop", top);
    await expect(group.getByText(child.title, { exact: false })).toBeVisible();
    await home.getByRole("group", { name: "状态" }).getByText("等你处理").click();
    await expect(home.locator("[data-work-id]")).toHaveCount(1);
    await expect(group).toBeVisible();
    await db.query(
      "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id = ANY($1::uuid[])",
      [live.map((r) => r.id)],
    );
    await home.getByRole("button", { name: "刷新", exact: true }).click();
    await expect(group.locator("[data-home-state]")).toHaveAttribute("data-home-state", "resource_waiting");
    await db.query("UPDATE event_subscription SET status='cancelled', finished_at=now() WHERE id=$1", [waitId]);
    await home.getByRole("button", { name: "刷新", exact: true }).click();
    await expect(group.locator("[data-home-state]")).not.toHaveAttribute("data-home-state", "resource_waiting");
    await expect(group.getByRole("img", { name: /^等待.*额度.*20%/ })).toBeVisible();
    // The child is still blocked. The viewer's reply alone settles the request, live.
    await post(`/api/issues/${child.id}/comments`, { content: "用 300 dpi。" });
    await expect(home.getByRole("region", { name: "等你处理" })).toHaveCount(0, { timeout: 12_000 });
    await expect(home.getByText("暂时没有符合条件的进展")).toBeVisible({ timeout: 12000 });
    await expect(running).toHaveCount(0);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(`/${ws.slug}/projects/${dev.id}?view=home`);
    await expect(page.getByText("项目目标", { exact: true })).toBeVisible();
    await expect(page.getByText("共享约定", { exact: true })).toBeVisible();
    await page.getByText("项目目标", { exact: true }).evaluate(el => el.scrollIntoView({ block: "center" }));
    await page.screenshot({ path: info.outputPath("project-context.png"), animations: "disabled" });
    await page.goto(`/${ws.slug}/compute?job=${jobId}`);
    await expect(page.getByTestId("compute-page")).toContainText("62%");
    await expect(page.getByTestId("compute-page")).toContainText(/3m|3 分钟|3 分|3m 0s/);
    await page.screenshot({ path: info.outputPath("compute-estimates.png"), animations: "disabled" });
  } finally {
    await db.query("DELETE FROM event_subscription WHERE workspace_id=$1", [ws.id]);
    await db.end();
    await api.cleanup();
    for (const p of [dev, research, quiet])
      await api.authedFetch("/api/projects/" + p.id, { method: "DELETE" });
  }
});

test.describe("Home with no recent work", () => {
  test.use({ locale: "en-US", viewport: { width: 360, height: 740 } });
  test("empty and incompatible responses have distinct states", async ({ page }) => {
    test.setTimeout(150_000);
    const api = new TestApiClient();
    const suffix = crypto.randomUUID().slice(0, 8);
    await api.login(`empty-${suffix}@multica.ai`, "Reviewer");
    const ws = await api.ensureWorkspace("Empty", "empty-" + suffix);
    await api.markUserOnboarded();
    try {
      await page.addInitScript((token) => {
        if (token) localStorage.setItem("multica_token", token);
        localStorage.setItem("multica:chat:isOpen", "false");
      }, api.getToken());
      await page.goto("/" + ws.slug + "/home");
      const home = page.getByTestId("workspace-home");
      await expect(home.getByText("No matching activity")).toBeVisible();
      await expect.poll(() => home.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
      await page.route("**/api/workspace-progress?*", (route) => route.fulfill({ json: {} }));
      await page.reload();
      await expect(home.getByRole("alert")).toContainText("Couldn’t load progress");
      await page.unroute("**/api/workspace-progress?*");
      await home.getByRole("alert").getByRole("button").click();
      await expect(home.getByText("No matching activity")).toBeVisible();
    } finally {
      await api.cleanup();
    }
  });
});
