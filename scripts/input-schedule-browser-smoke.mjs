// The real shared preview components use a test-only authenticated Go API.
import { resolve } from "node:path";
import { createServer } from "vite";
import { chromium, expect } from "@playwright/test";
import tailwind from "@tailwindcss/postcss";
const [apiUrl, issueId, agentId, screenshot] = process.argv.slice(2);
const root = resolve(import.meta.dirname, "..");
const fixture = resolve(root, "scripts/input-schedule-fixture");
let server, browser;
try {
  server = await createServer({
    root: fixture, configFile: false, esbuild: { jsx: "automatic" },
    resolve: { dedupe: ["react", "react-dom"], alias: [
      { find: /^@multica\/core\/agents$/, replacement: resolve(fixture, "presence.ts") },
      { find: /^@multica\/core\/paths$/, replacement: resolve(fixture, "paths.ts") },
    ] },
    css: { postcss: { plugins: [tailwind()] } },
    server: { host: "127.0.0.1", port: 0, fs: { allow: [root] } },
  });
  await server.listen();
  browser = await chromium.launch({ headless: true, executablePath: process.env.MULTICA_BROWSER_EXECUTABLE || undefined });
  const page = await browser.newPage({ viewport: { width: 1100, height: 760 } });
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  const query = new URLSearchParams({ api: apiUrl, issue: issueId, agent: agentId });
  await page.goto("http://127.0.0.1:" + server.httpServer.address().port + "/?" + query);
  await page.getByRole("button", { name: "Mention Codex with a 5h delay" }).click();
  await page.getByRole("button").filter({ hasText: "Scheduled for" }).waitFor();
  if (await page.getByText("Will start when sent", { exact: true }).count()) throw new Error("scheduled input promises immediate dispatch");
  await page.getByRole("button", { name: "Send comment", exact: true }).click();
  await page.getByText("Saved as delayed input", { exact: true }).waitFor();
  await page.screenshot({ path: screenshot, fullPage: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await page.screenshot({ path: screenshot.replace(/\.png$/, "-mobile.png"), fullPage: true });
  await page.getByRole("button", { name: "Use invalid delay" }).click();
  await page.getByRole("alert").first().waitFor();
  await expect(page.getByRole("button", { name: "Send comment", exact: true })).toBeDisabled();
  if (errors.length) throw new Error(errors.join("\n"));
  console.log("Chromium passed: scheduled recipient and description previews, deferred comment submission, invalid-schedule error, desktop/mobile screenshots");
} finally {
  await browser?.close();
  await server?.close();
}
