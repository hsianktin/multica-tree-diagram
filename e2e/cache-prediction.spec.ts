import { expect, test } from "@playwright/test";
import pg from "pg";
import { gzipSync } from "node:zlib";
import { TestApiClient } from "./fixtures";

test("cache workspace view supports filters, charts and narrow layouts", async ({
  page,
}, info) => {
  test.setTimeout(360_000);
  const api = new TestApiClient();
  const suffix = crypto.randomUUID().slice(0, 8);
  await api.login(`cache-${suffix}@multica.ai`, "Cache reviewer");
  const ws = await api.ensureWorkspace("Cache", "cache-" + suffix);
  await api.markUserOnboarded();
  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
    localStorage.setItem("theme", "light");
  }, api.getToken());

  // One valid posterior cell from the compact wire format.
  const index = 128 * 89 + 48; // a = 0, b = 1
  const grid = gzipSync(
    Buffer.from([(index & 127) | 128, index >> 7, 0]),
  ).toString("base64");
  const now = Date.now();
  const prediction = {
    as_of: new Date(now).toISOString(),
    gap_basis: "last_request",
    measured_gap_bounds_seconds: [60, 300, 1800, 3600, 21600, 86400],
    models: [
      {
        path: {
          provider: "example",
          model: "a-very-long-model-name-for-narrow-screen-validation",
        },
        grid_weights: grid,
        step: 0.125,
        samples: 20,
        sessions: 5,
        effective_samples: 10,
        prior_only: false,
        prior_dominant: false,
        min_seconds: 1,
        max_seconds: 86400,
        curve: [60, 300, 3600, 86400].map((seconds, i) => ({
          seconds,
          p: 0.8 - i * 0.2,
          lower: 0.6 - i * 0.15,
          upper: 0.95 - i * 0.2,
          q: 0.7,
          confidence: 0.7,
          midpoint_seconds: [300, 3600, 86400],
          outside_range: false,
        })),
        measured_gap_bins: [
          [10, 8],
          [10, 3],
          [0, 0],
          [0, 0],
          [0, 0],
          [0, 0],
          [0, 0],
        ],
        measured_ratio_bins: [
          [0, 2, 0, 1, 0, 0, 5, 0, 0, 2],
          [2, 2, 1, 0, 0, 4, 0, 1, 0, 0],
        ],
        calibration: {
          n: 10,
          brier: 0.22,
          log_loss: 0.6,
          baseline_brier: 0.25,
          baseline_log_loss: 0.7,
          worse_than_baseline: false,
          p_bins: [
            [0, 0, 0],
            [10, 5.8, 7],
          ],
          q_bins: [],
          daily: [{ day: "2026-12-27", n: 10, brier: 0.22 }],
        },
      },
    ],
    agent_ids: ["a"],
    statuses: ["more_likely_reusable", "unknown"],
    sessions: [
      [
        "s1",
        "i1",
        "",
        0,
        0,
        0,
        now - 300000,
        [0.7, 0.4, 0.9, 0.8, [300, 3600, 86400], false],
      ],
      ["s2", "", "c1", 0, -1, 1],
    ],
  };
  await page.route("**/api/cache/status?*", (route) =>
    route.fulfill({ json: prediction }),
  );
  await page.route("**/api/issues/i1", (route) =>
    route.fulfill({ status: 404, json: { error: "not found" } }),
  );
  await page.route("**/api/chat/sessions/c1", (route) =>
    route.fulfill({ status: 404, json: { error: "not found" } }),
  );
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto("/" + ws.slug + "/cache");
  await expect(
    page.getByRole("heading", { name: "Cache predictions" }),
  ).toBeVisible({ timeout: 30_000 });
  await expect(page.getByText("Reuse probability unknown")).toBeVisible();
  await expect(page.getByText("Issue i1")).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-light.png") });
  await page.getByLabel("State", { exact: true }).selectOption("unknown");
  await expect(page.getByText("Issue i1")).toHaveCount(0);
  await page.getByRole("button", { name: "Models", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "Reuse by model and idle time" }),
  ).toBeVisible();
  await expect(
    page.getByRole("img", {
      name: "Reuse probability and 90% interval by idle time",
    }),
  ).toBeVisible();
  await expect(
    page.getByRole("rowheader", { name: "1m–5m", exact: true }),
  ).toBeVisible();
  await page.evaluate(() => {
    document.documentElement.classList.add("dark");
    document.documentElement.style.colorScheme = "dark";
    localStorage.setItem("theme", "dark");
  });
  await page.screenshot({ path: info.outputPath("cache-dark.png") });
  await page.getByRole("button", { name: "Accuracy", exact: true }).click();
  await expect(page.getByText("Daily Brier error (UTC)")).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-accuracy.png") });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.getByRole("button", { name: "Models", exact: true }).focus();
  await page.keyboard.press("Enter");
  await expect(
    page.getByRole("img", {
      name: "Reuse probability and 90% interval by idle time",
    }),
  ).toBeVisible();
  expect(
    await page
      .locator("main")
      .last()
      .evaluate((el) => el.scrollWidth <= el.clientWidth),
  ).toBeTruthy();
  await page.getByRole("button", { name: "Sessions", exact: true }).click();
  await expect(page.getByText("Reuse probability unknown")).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-narrow.png") });
  expect(
    await page
      .locator("main")
      .last()
      .evaluate((el) => el.scrollWidth <= el.clientWidth),
  ).toBeTruthy();
  // Real conversation routes and agent identities, with a deterministic cache response.
  const issue = await api.createIssue("缓存预测复核");
  const other = await api.createIssue("长上下文分析");
  const db = new pg.Client(process.env.DATABASE_URL);
  await db.connect();
  let agents: string[];
  try {
    const {
      rows: [runtime],
    } = await db.query(
      `INSERT INTO agent_runtime
      (workspace_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at)
      VALUES ($1, 'Cache test', 'cloud', 'e2e', 'online', 'E2E', '{}'::jsonb, now()) RETURNING id`,
      [ws.id],
    );
    const result = await db.query(
      `INSERT INTO agent
      (workspace_id, name, description, instructions, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
      SELECT $1, label, '', '', 'cloud', '{}'::jsonb, $2, 'workspace', 1, u.id
      FROM "user" u CROSS JOIN unnest($3::text[]) label WHERE u.email=$4 RETURNING id, name`,
      [ws.id, runtime.id, ["Atlas", "Nova"], api.getEmail()],
    );
    agents = ["Atlas", "Nova"].map(
      (name) => result.rows.find((row) => row.name === name)!.id,
    );
  } finally {
    await db.end();
  }
  const chatResponse = await api.authedFetch("/api/chat/sessions", {
    method: "POST",
    body: JSON.stringify({ agent_id: agents[0], title: "缓存观测会话" }),
  });
  expect(chatResponse.ok).toBeTruthy();
  const chat = await chatResponse.json();
  const forecast = [0.7, 0.4, 0.9, 0.8, [300, 3600, 86400], false];
  const rows = [
    ["old", other.id, "", 1, 1, 0, now - 3600000, forecast],
    ["active", issue.id, "", 1, 1, 2],
    ["recent", issue.id, "", 0, 0, 0, now - 60000, forecast],
    ["chat", "", chat.id, 0, 0, 0, now - 300000, forecast],
  ];
  await page.unroute("**/api/cache/status?*");
  await page.route("**/api/cache/status?*", (route) => {
    const params = new URL(route.request().url()).searchParams;
    const scoped = rows.filter(
      (row) =>
        (!params.has("issue") || row[1] === params.get("issue")) &&
        (!params.has("session") || row[2] === params.get("session")),
    );
    return route.fulfill({
      json: {
        ...prediction,
        models: [
          {
            ...prediction.models[0],
            path: { provider: "OpenAI", model: "gpt-5.6" },
          },
          {
            ...prediction.models[0],
            path: { provider: "Anthropic", model: "claude-sonnet" },
          },
        ],
        agent_ids: agents,
        statuses: [...prediction.statuses, "running"],
        sessions: scoped,
      },
    });
  });
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(`/${ws.slug}/issues/${issue.identifier}`);
  const issueTrigger = page.getByRole("button", { name: "Cache · Details" });
  await expect(issueTrigger).toBeVisible({ timeout: 60_000 });
  await issueTrigger.click();
  await expect(page.getByText("claude-sonnet · Nova")).toBeVisible();
  await expect(page.getByText("gpt-5.6 · Atlas")).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-issue-popover.png") });
  await page.goto(`/${ws.slug}/chat?session=${chat.id}`);
  const chatTrigger = page.getByRole("button", { name: /Cache · Likely/ });
  await expect(chatTrigger).toBeVisible({ timeout: 60_000 });
  await chatTrigger.click();
  await expect(page.getByText("gpt-5.6 · Atlas")).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-chat-popover.png") });

  expect(
    (
      await api.authedFetch("/api/me", {
        method: "PATCH",
        body: JSON.stringify({ language: "zh-Hans" }),
      })
    ).ok,
  ).toBeTruthy();
  await page.context().addCookies([
    {
      name: "multica-locale",
      value: "zh-Hans",
      url: new URL(page.url()).origin,
    },
  ]);
  await page.goto(`/${ws.slug}/cache`);
  await expect(page.getByRole("heading", { name: "缓存预测" })).toBeVisible({
    timeout: 60_000,
  });
  await expect(page.getByText(/OpenAI gpt-5.6 · Atlas/).first()).toBeVisible();
  await expect(
    page.getByText(/Anthropic claude-sonnet · Nova/).first(),
  ).toBeVisible();
  await page.screenshot({ path: info.outputPath("cache-zh-sessions.png") });
});
