// Browser probe for the proposition prune replay
// (proposition_prune_replay_test.go, MULTICA_REPLAY_WEB_URL). It opens the
// project's Tree tab in headless Chromium, waits until the given node's card is
// shown live and not greyed, prints READY, then prints
//   GREYED <dom epoch ms> <painted frame epoch ms>
// once the card is greyed (opacity 0.5) without a reload.
//
// usage: node prune_browser_probe.mjs <page url> <token> <node id>
import { chromium } from "playwright";

const [url, token, nodeId] = process.argv.slice(2);
if (!url || !token || !nodeId) {
  console.error("usage: prune_browser_probe.mjs <page url> <token> <node id>");
  process.exit(2);
}

const browser = await chromium.launch();
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  await page.addInitScript((t) => {
    localStorage.setItem("multica_token", t);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, token);
  await page.goto(url);
  const card = page.locator(`[data-proposition-id="${nodeId}"]`);
  try {
    await card.waitFor({ state: "visible", timeout: 170_000 });
  } catch (err) {
    if (process.env.PRUNE_PROBE_SCREENSHOT) {
      await page.screenshot({ path: process.env.PRUNE_PROBE_SCREENSHOT });
    }
    console.error(`card never shown at ${page.url()}`);
    throw err;
  }
  const before = await page.evaluate((id) => {
    const w = window;
    w.__pruneGreyed = null;
    const check = () => {
      if (w.__pruneGreyed || w.__pruneDomAt) return;
      const el = document.querySelector(`[data-proposition-id="${id}"]`);
      if (!el || getComputedStyle(el).opacity !== "0.5") return;
      w.__pruneDomAt = performance.timeOrigin + performance.now();
      // The next animation frame is the first one painted with the change.
      requestAnimationFrame(() => {
        w.__pruneGreyed = { dom: w.__pruneDomAt, paint: performance.timeOrigin + performance.now() };
      });
    };
    new MutationObserver(check).observe(document.body, { subtree: true, childList: true, attributes: true });
    const el = document.querySelector(`[data-proposition-id="${id}"]`);
    return { status: el?.getAttribute("data-status"), opacity: el ? getComputedStyle(el).opacity : null };
  }, nodeId);
  if (before.status === "pruned" || before.opacity !== "1") {
    console.error(`card already greyed before the proof: ${JSON.stringify(before)}`);
    process.exit(1);
  }
  console.log(`READY ${before.status}`);
  const handle = await page.waitForFunction(() => window.__pruneGreyed, null, { timeout: 15_000, polling: 5 });
  const greyed = await handle.jsonValue();
  const status = await card.getAttribute("data-status");
  console.log(`GREYED ${greyed.dom.toFixed(1)} ${greyed.paint.toFixed(1)} ${status}`);
} finally {
  await browser.close();
}
