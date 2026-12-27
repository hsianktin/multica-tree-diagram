// Browser measurement of everyday use of the web app: loading, switching,
// typing and moving around a large Research tree.
//
//   node e2e/perf/web-ui.mjs <plan.json> <token> <runs> <normal|slow> <label=web-url>...
//
// Each web-url is a production build in front of the same database. plan.json
// names the pages to visit: { slug, tree, project, issues: [long, other] }, all
// IDs. Runs are interleaved across targets, each in a fresh browser context.
// `slow` is a remote connection: 300 ms round trips at 4 Mbit/s. Prints the
// median of every phase as JSON.
import { readFileSync } from "node:fs";
import { chromium } from "@playwright/test";

const [planFile, token, runs, network, ...specs] = process.argv.slice(2);
if (specs.length === 0) {
  console.error("usage: web-ui.mjs <plan.json> <token> <runs> <normal|slow> <label=web-url>...");
  process.exit(2);
}
const { slug, tree, project, issues } = JSON.parse(readFileSync(planFile, "utf8"));
const targets = specs.map((spec) => {
  const [label, base] = spec.split(/=(.*)/s);
  return { label, base, samples: [] };
});
const NETWORK = {
  normal: { offline: false, latency: 5, downloadThroughput: -1, uploadThroughput: -1 },
  slow: { offline: false, latency: 300, downloadThroughput: 500_000, uploadThroughput: 250_000 },
}[network];
const TREE = `/${slug}/projects/${tree}?view=tree`;
const issuePath = (id) => `/${slug}/issues/${id}`;
const NODES = "[data-proposition-id]";
const COMMENT = '[id^="comment-"]';
const ISSUE_ROW = `a[href*="/${slug}/issues/"]`;

const browser = await chromium.launch();

async function session({ base }) {
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: "en-US" });
  await context.addInitScript(([value, contents]) => {
    localStorage.setItem("multica_token", value);
    localStorage.setItem("multica:chat:isOpen", "false");
    window.__long = [];
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries()) window.__long.push(entry.duration);
    }).observe({ type: "longtask", buffered: true });
    // First frame that shows each kind of content, timed in the page: a check
    // from outside waits behind whatever long task comes next.
    window.__shown = {};
    const look = () => {
      for (const selector of contents) {
        if (!(selector in window.__shown) && document.querySelector(selector)) window.__shown[selector] = performance.now();
      }
      if (Object.keys(window.__shown).length === 0) requestAnimationFrame(look);
    };
    requestAnimationFrame(look);
  }, [token, [NODES, COMMENT]]);
  const page = await context.newPage();
  page.setDefaultTimeout(network === "slow" ? 60_000 : 10_000);
  const cdp = await context.newCDPSession(page);
  await cdp.send("Network.enable");
  await cdp.send("Network.emulateNetworkConditions", NETWORK);
  await cdp.send("Performance.enable");
  let wire = { requests: 0, bytes: 0, apiRequests: 0, apiBytes: 0 };
  const api = new Set();
  let last = performance.now();
  cdp.on("Network.responseReceived", ({ requestId, response }) => {
    if (new URL(response.url).pathname.startsWith("/api/")) api.add(requestId);
  });
  cdp.on("Network.requestWillBeSent", () => { last = performance.now(); });
  cdp.on("Network.loadingFinished", ({ requestId, encodedDataLength }) => {
    last = performance.now();
    wire.requests++;
    wire.bytes += encodedDataLength;
    if (api.has(requestId)) { wire.apiRequests++; wire.apiBytes += encodedDataLength; }
  });
  const cpu = async () => {
    const { metrics } = await cdp.send("Performance.getMetrics");
    return metrics.find((m) => m.name === "TaskDuration").value * 1000;
  };
  const quiet = async () => {
    last = performance.now();
    const limit = last + 20_000;
    while (performance.now() - last < 700 && performance.now() < limit) await page.waitForTimeout(100);
  };
  // Runs one step and everything it sets off, then reports what it cost.
  const phase = async (act) => {
    wire = { requests: 0, bytes: 0, apiRequests: 0, apiBytes: 0 };
    await page.evaluate(() => { window.__long = []; }).catch(() => {});
    const before = await cpu();
    const measured = await act();
    await quiet();
    const long = await page.evaluate(() => window.__long);
    return {
      ...measured,
      cpuMs: await cpu() - before,
      longTasks: long.length,
      longMs: long.reduce((sum, value) => sum + value, 0),
      longestMs: Math.max(0, ...long),
      requests: wire.requests, kB: wire.bytes / 1024, apiRequests: wire.apiRequests, apiKB: wire.apiBytes / 1024,
    };
  };
  const load = (go, ready) => phase(async () => {
    await go();
    await page.locator(ready).first().waitFor({ timeout: 60_000 });
    return { usableMs: await page.evaluate((selector) => window.__shown[selector], ready) };
  });
  // In-app navigation, timed inside the page from the click to the new content.
  const visit = (path, ready) => phase(() => page.evaluate(async ({ path, ready }) => {
    const started = performance.now();
    const from = location.pathname;
    window.dispatchEvent(new CustomEvent("multica:navigate", { detail: { path } }));
    // Not the exact path: the app replaces an issue's UUID with its key.
    const arrived = () => location.pathname !== from && !!document.querySelector(ready);
    const old = document.querySelector(ready);
    for (;;) {
      await new Promise(requestAnimationFrame);
      if (arrived() && document.querySelector(ready) !== old) break;
      if (performance.now() - started > 60_000) throw new Error(`no content at ${path}`);
    }
    return { usableMs: performance.now() - started };
  }, { path, ready }));
  const frames = (kind) => phase(() => page.evaluate(async (kind) => {
    const surface = document.querySelector("[data-graph-layer]").closest('[role="region"]');
    const rect = surface.getBoundingClientRect();
    const x = rect.left + rect.width / 2, y = rect.top + rect.height / 2;
    const times = [];
    if (kind === "pan") surface.dispatchEvent(new PointerEvent("pointerdown", { pointerId: 1, isPrimary: true, button: 0, buttons: 1, clientX: rect.left + 6, clientY: y, bubbles: true }));
    for (let i = 0; i <= 120; i++) {
      times.push(await new Promise(requestAnimationFrame));
      if (kind === "zoom") surface.dispatchEvent(new WheelEvent("wheel", { clientX: x, clientY: y, deltaY: i % 60 < 30 ? -20 : 20, bubbles: true, cancelable: true }));
      else surface.dispatchEvent(new PointerEvent("pointermove", { pointerId: 1, isPrimary: true, buttons: 1, clientX: rect.left + 6 + 3 * (i % 80), clientY: y + (i % 40), bubbles: true }));
    }
    if (kind === "pan") surface.dispatchEvent(new PointerEvent("pointerup", { pointerId: 1, isPrimary: true, clientX: x, clientY: y, bubbles: true }));
    const steps = times.slice(1).map((t, i) => t - times[i]).sort((a, b) => a - b);
    return { fps: 120_000 / (times.at(-1) - times[0]), p95FrameMs: steps[113] };
  }, kind));
  return { context, page, load, visit, frames, phase, quiet };
}

// The network goes quiet while the graph is still moving. Work left over from
// one phase would be charged to the next.
async function settled(page) {
  await page.locator("[data-graph-layer]:not([data-simulating])").waitFor({ timeout: 30_000 }).catch(() => {});
  await page.waitForTimeout(1500);
}

async function run(target) {
  const { context, page, load, visit, frames, phase } = await session(target);
  const out = {};
  const [long, other] = issues;
  out.coldTree = await load(() => page.goto(target.base + TREE, { waitUntil: "commit" }), NODES);
  await settled(page);
  out.reloadTree = await load(() => page.reload({ waitUntil: "commit" }), NODES);
  await settled(page);
  if (network === "normal") {
    out.zoomTree = await frames("zoom");
    out.panTree = await frames("pan");
  }
  out.openLongIssue = await visit(issuePath(long), COMMENT);
  if (network === "normal") {
    await page.getByText("Leave a comment...").first().click();
    out.typing = await phase(async () => {
      await page.evaluate(() => {
        window.__keys = [];
        addEventListener("keydown", (event) => {
          const at = event.timeStamp;
          requestAnimationFrame(() => setTimeout(() => window.__keys.push(performance.now() - at)));
        }, { capture: true });
      });
      await page.keyboard.type("Measure how quickly this composer follows the keyboard, word by word.", { delay: 30 });
      const keys = (await page.evaluate(() => window.__keys)).sort((a, b) => a - b);
      return { keyMedianMs: keys[keys.length >> 1], keyP95Ms: keys[Math.floor(keys.length * 0.95)] };
    });
  }
  out.openOtherIssue = await visit(issuePath(other), COMMENT);
  out.returnToLongIssue = await visit(issuePath(long), COMMENT);
  out.openProject = await visit(`/${slug}/projects/${project}?view=issues`, ISSUE_ROW);
  out.returnToTree = await visit(TREE, NODES);
  out.reloadIssue = await load(async () => { await page.goto(target.base + issuePath(long), { waitUntil: "commit" }); }, COMMENT);
  await context.close();
  return out;
}

const median = (values) => [...values].sort((a, b) => a - b)[values.length >> 1];
for (let i = 0; i < Number(runs); i++) {
  for (const target of i % 2 ? [...targets].reverse() : targets) target.samples.push(await run(target));
}
await browser.close();
console.log(JSON.stringify(Object.fromEntries(targets.map(({ label, samples }) => [label,
  Object.fromEntries(Object.keys(samples[0]).map((phase) => [phase,
    Object.fromEntries(Object.keys(samples[0][phase]).map((key) => [key, Math.round(median(samples.map((s) => s[phase][key])) * 10) / 10]))]))])), null, 1));
