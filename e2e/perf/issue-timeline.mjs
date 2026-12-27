// Browser measurement of opening an issue with a long conversation.
//
//   node e2e/perf/issue-timeline.mjs <workspace-slug> <issue-id> <token> <runs> <label=web-url[#full]>...
//
// Each web-url is a production web build whose backend holds the issue. `#full`
// rewrites that target's first timeline request to ask for the whole history,
// which isolates the page size from every other difference between builds. Runs
// are interleaved across targets, each in a fresh browser context (cold HTTP
// and query caches). Prints JSON: medians for the first screen, then the cost
// of paging back once and to the end where the build has that control.
import { chromium } from "@playwright/test";

const [slug, issueId, token, runs, ...specs] = process.argv.slice(2);
if (specs.length === 0) {
  console.error("usage: issue-timeline.mjs <slug> <issue-id> <token> <runs> <label=web-url[#full]>...");
  process.exit(2);
}
const targets = specs.map((spec) => {
  const [label, address] = spec.split(/=(.*)/s);
  const [base, mode] = address.split("#");
  return { label, base, full: mode === "full", samples: [] };
});
const timelinePath = `/api/issues/${issueId}/timeline`;
const loadButton = "Load previous conversation";
const median = (values) => [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)];

const browser = await chromium.launch();

async function open({ base, full }) {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "en-US" });
  await context.addInitScript((value) => {
    localStorage.setItem("multica_token", value);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  const page = await context.newPage();
  if (full) {
    await page.route(`**${timelinePath}?limit=60`, (route) =>
      route.continue({ url: route.request().url().replace("limit=60", "limit=2000") }));
  }
  const api = [];
  const timeline = [];
  page.on("requestfinished", async (request) => {
    const url = new URL(request.url());
    if (!url.pathname.startsWith("/api/")) return;
    api.push(url.pathname);
    if (url.pathname !== timelinePath) return;
    const body = await (await request.response()).body();
    timeline.push({ query: url.search, bytes: body.length });
  });
  const cdp = await context.newCDPSession(page);
  await cdp.send("Performance.enable");
  const started = performance.now();
  await page.goto(`${base}/${slug}/issues/${issueId}`, { waitUntil: "commit" });
  await page.getByTestId("issue-title-display").waitFor({ timeout: 30_000 });
  const issueReadyMs = performance.now() - started;
  await page.locator('[id^="comment-"]').first().waitFor({ timeout: 30_000 });
  const firstCommentMs = performance.now() - started;
  await page.waitForLoadState("networkidle");
  const { metrics } = await cdp.send("Performance.getMetrics");
  const metric = (name) => metrics.find((m) => m.name === name).value;
  return {
    context, page, timeline, issueReadyMs, firstCommentMs,
    firstTimeline: { requests: timeline.length, bytes: timeline.reduce((n, r) => n + r.bytes, 0) },
    apiRequests: api.length,
    scriptMs: metric("ScriptDuration") * 1000,
    taskMs: metric("TaskDuration") * 1000,
    heapMB: metric("JSHeapUsedSize") / 2 ** 20,
  };
}

// The first visit warms the web server and is not counted.
for (const target of targets) await (await open(target)).context.close();
for (let i = 0; i < Number(runs); i++) {
  for (const target of targets) {
    await target.last?.context.close();
    target.last = await open(target);
    target.samples.push(target.last);
  }
}

async function report({ label, samples, last: { page, timeline } }) {
  const summary = {
    label,
    runs: samples.length,
    timelineRequests: median(samples.map((s) => s.firstTimeline.requests)),
    timelineBytes: median(samples.map((s) => s.firstTimeline.bytes)),
    apiRequests: median(samples.map((s) => s.apiRequests)),
  };
  for (const key of ["issueReadyMs", "firstCommentMs", "scriptMs", "taskMs", "heapMB"]) {
    const values = samples.map((s) => Math.round(s[key]));
    summary[key] = { median: median(values), min: Math.min(...values), max: Math.max(...values) };
  }
  // Threads that are loaded but not rendered yet come first; the server is only
  // asked for more once they are all on screen.
  const earlier = page.getByRole("button", { name: "Show earlier" });
  while (await earlier.count()) {
    await earlier.evaluate((element) => element.click());
    await page.waitForTimeout(150);
  }
  const button = page.getByRole("button", { name: loadButton });
  if (await button.count()) {
    const before = timeline.length;
    const started = performance.now();
    // Two clicks in one task: the second must not send the same cursor again.
    await button.evaluate((element) => {
      element.click();
      element.click();
    });
    await page.waitForFunction(
      (name) => ![...document.querySelectorAll("button")].some((b) => b.textContent.startsWith(name)),
      "Loading previous",
    );
    await page.waitForLoadState("networkidle");
    summary.previous = {
      requestsForDoubleClick: timeline.length - before,
      bytes: timeline.slice(before).reduce((n, r) => n + r.bytes, 0),
      ms: Math.round(performance.now() - started),
    };
    while (await button.count()) {
      const seen = timeline.length;
      await button.evaluate((element) => element.click());
      while (timeline.length === seen) await page.waitForTimeout(20);
      await page.waitForTimeout(150);
    }
    const cursors = timeline.map((r) => new URLSearchParams(r.query).get("before"));
    summary.fullHistory = {
      requests: timeline.length,
      repeatedCursors: cursors.length - new Set(cursors).size,
      bytes: timeline.reduce((n, r) => n + r.bytes, 0),
    };
  }
  return summary;
}

const results = [];
for (const target of targets) results.push(await report(target));
console.log(JSON.stringify(results, null, 2));
await browser.close();
