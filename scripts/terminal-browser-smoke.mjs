// Browser fixture runner invoked by TestTaskTerminalBrowserIntegration.
// It renders the real shared component against an isolated Go/DB/tmux fixture.
import { mkdtemp, writeFile, rm } from "node:fs/promises";
import { resolve } from "node:path";
import { createServer } from "vite";
import { chromium } from "@playwright/test";
import tailwind from "@tailwindcss/postcss";
const [apiUrl, taskId, screenshot] = process.argv.slice(2);
const root = resolve(import.meta.dirname, "..");
const dir = await mkdtemp(resolve(root, ".terminal-browser-"));
let server, browser;
try {
  await writeFile(resolve(dir, "index.html"), '<html style="--font-inter: Arial; --font-mono: monospace"><head><meta name="viewport" content="width=device-width, initial-scale=1"></head><body class="font-sans"><div id="root"></div><script type="module" src="/entry.tsx"></script></body></html>');
  await writeFile(resolve(dir, "entry.tsx"), `import {ApiClient,setApiInstance} from ${JSON.stringify(resolve(root,"packages/core/api/index.ts"))}; setApiInstance(new ApiClient(${JSON.stringify(apiUrl)})); import React from "react"; import {createRoot} from "react-dom/client"; import {QueryClient, QueryClientProvider} from "@tanstack/react-query"; import ${JSON.stringify(resolve(root,"apps/web/app/globals.css"))}; import {TaskTerminalButton} from ${JSON.stringify(resolve(root,"packages/views/common/task-transcript/task-terminal.tsx"))}; createRoot(document.getElementById("root")).render(<QueryClientProvider client={new QueryClient()}><div className="p-8"><TaskTerminalButton task={{id:${JSON.stringify(taskId)},status:"running"}} agentName="Terminal verification"/></div></QueryClientProvider>);`);
  server = await createServer({
    root: dir, configFile: false, esbuild: { jsx: "automatic" },
    resolve: { dedupe: ["react","react-dom"] },
    css: { postcss: { plugins: [tailwind()] } },
    server: { host:"127.0.0.1", port:Number(process.env.MULTICA_TERMINAL_FIXTURE_UI_PORT || 0), strictPort:true, fs:{allow:[root]}, watch:null },
  });
  await server.listen();
  const address=server.httpServer.address();
  browser = await chromium.launch({headless:true,executablePath:process.env.MULTICA_BROWSER_EXECUTABLE || undefined});
  const page = await browser.newPage({viewport:{width:1280,height:900}});
  page.setDefaultTimeout(15000); page.setDefaultNavigationTimeout(30000);
  await page.addInitScript(() => {
    const NativeWebSocket = window.WebSocket;
    window.__terminalSockets = [];
    window.WebSocket = class extends NativeWebSocket {
      constructor(...args) { super(...args); window.__terminalSockets.push(this); }
    };
  });
  const errors=[];page.on("pageerror",e=>errors.push(e.message));
  await page.goto(`http://127.0.0.1:${address.port}`);
  await page.getByRole("button",{name:"Open terminal"}).click();
  await page.getByRole("status").filter({hasText:"Connected"}).waitFor();
  await page.locator(".xterm-helper-textarea").focus();
  await page.keyboard.type("printf '\\130\\131\\132-browser-terminal\\n'");
  await page.keyboard.press("Enter");
  await page.waitForFunction(()=>document.querySelector(".xterm")?.textContent?.includes("XYZ-browser-terminal"),{timeout:10000});
  if (await page.getByRole("button", { name:"Reconnect terminal" }).count()) throw new Error("Healthy connection shows reconnect action");
  await page.evaluate(() => window.__terminalSockets.at(-1).close());
  await page.getByRole("button", { name:"Reconnect terminal" }).waitFor();
  await page.getByRole("status").filter({hasText:"Connected",exact:true}).waitFor();
  if (await page.getByRole("button", { name:"Reconnect terminal" }).count()) throw new Error("Recovered connection still shows reconnect action");
  if (await page.evaluate(() => window.__terminalSockets.length) < 2) throw new Error("Transport did not reconnect");
  await page.setViewportSize({width:900,height:700});
  await page.locator(".xterm-helper-textarea").focus();
  await page.keyboard.type("printf '\\101\\102\\103-after-resize\\n'");
  await page.keyboard.press("Enter");
  await page.waitForFunction(()=>document.querySelector(".xterm")?.textContent?.includes("ABC-after-resize"));
  await page.waitForFunction(()=>{const r=document.querySelector("[role=dialog]")?.getBoundingClientRect();return r && r.left>=0 && r.right<=window.innerWidth;});
  // Copying: Ctrl+C over a selection copies; without one it interrupts the CLI.
  // The second round turns on any-motion mouse tracking, where Shift+drag selects.
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  for (const modifier of [null, "Shift"]) {
    await page.locator(".xterm-helper-textarea").focus();
    await page.keyboard.type(`clear; printf '${modifier ? "\\033[?1003h\\033[?1006h" : ""}\\143opy-this-text\\n'; sleep 60`);
    await page.keyboard.press("Enter");
    const line = page.locator(".xterm-rows > div").filter({ hasText: /^copy-this-text\s*$/ });
    await line.waitFor();
    if (modifier) await page.getByText("+drag to select text").waitFor();
    const box = await line.boundingBox();
    const cell = await line.locator("span").first().evaluate(span => span.getBoundingClientRect().width / span.textContent.length);
    const y = box.y + box.height / 2;
    // The button round selects the same range again, which xterm does not announce.
    for (const copy of [() => page.keyboard.press("Control+c"), () => page.getByRole("button", { name: "Copy selection" }).click()]) {
      await page.evaluate(() => navigator.clipboard.writeText("stale"));
      if (modifier) await page.keyboard.down(modifier);
      await page.mouse.move(box.x + 1, y); await page.mouse.down();
      await page.mouse.move(box.x + cell * 14 - 1, y, { steps: 5 }); await page.mouse.up();
      if (modifier) await page.keyboard.up(modifier);
      await page.mouse.move(box.x + cell * 20, y + 60, { steps: 5 });
      await copy();
      await page.waitForFunction(async () => await navigator.clipboard.readText() !== "stale");
      const copied = await page.evaluate(() => navigator.clipboard.readText());
      if (copied !== "copy-this-text") throw new Error(`Clipboard holds ${JSON.stringify(copied)}`);
    }
    if ((await page.locator(".xterm-rows").textContent()).includes("^C")) throw new Error("Copying interrupted the CLI");
    await page.keyboard.press("Control+c");
    await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("^C"));
    if (modifier) { await page.keyboard.type("printf '\\033[?1003l\\033[?1006l'"); await page.keyboard.press("Enter"); await page.getByText("+drag to select text").waitFor({ state: "detached" }); }
  }
  await page.locator(".xterm-helper-textarea").focus();
  await page.keyboard.type("i=0; while [ \"$i\" -lt 80 ]; do printf 'history-%03d\\n' \"$i\"; i=$((i+1)); done");
  await page.keyboard.press("Enter");
  await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("history-079"));
  if (await page.locator(".xterm-rows").textContent().then(text => text.includes("history-000"))) throw new Error("History fixture did not exceed viewport");
  await page.locator(".xterm-screen").hover();
  await page.mouse.wheel(0, -1200);
  await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("history-000"));
  // History is served by tmux; xterm must not keep a local buffer with its own scrollbar.
  if (await page.locator(".xterm-scrollable-element .scrollbar.vertical .slider").evaluateAll(sliders => sliders.some(slider => slider.getBoundingClientRect().height > 0))) throw new Error("Terminal shows a local scrollbar");
  await page.mouse.wheel(0, 2400);
  await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("history-079"));
  await page.mouse.wheel(0, -1200);
  await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("history-000"));
  await page.locator(".xterm-helper-textarea").focus();
  await page.keyboard.type("printf '\\114\\111\\126\\105-after-history\\n'");
  await page.keyboard.press("Enter");
  await page.waitForFunction(() => document.querySelector(".xterm-rows")?.textContent?.includes("LIVE-after-history"));
  const lightTheme = await page.evaluate(() => {
    const viewport = document.querySelector(".xterm-scrollable-element");
    const actual = getComputedStyle(viewport).backgroundColor;
    if (actual === "rgb(0, 0, 0)") throw new Error("Terminal still uses pure black");
    return actual;
  });
  if (lightTheme === "rgb(0, 0, 0)") throw new Error("Terminal still uses pure black");
  await page.screenshot({path:screenshot,fullPage:true,animations:"disabled"});
  await page.evaluate(() => document.documentElement.classList.add("dark"));
  await page.waitForFunction((light) => getComputedStyle(document.querySelector(".xterm-scrollable-element")).backgroundColor !== light, lightTheme);
  const darkColor = await page.locator(".xterm-scrollable-element").evaluate(element => getComputedStyle(element).backgroundColor);
  const channels = darkColor.match(/\d+/g).slice(0,3).map(Number);
  if (Math.min(...channels) < 25) throw new Error(`Dark terminal is still too dark: ${darkColor}`);
  const darkScreenshot = screenshot.replace(/\.png$/, "-dark.png");
  await page.screenshot({path:darkScreenshot,fullPage:true,animations:"disabled"});
  await page.evaluate(() => document.documentElement.classList.remove("dark"));
  await page.waitForFunction((light) => getComputedStyle(document.querySelector(".xterm-scrollable-element")).backgroundColor === light, lightTheme);
  const mobile = await browser.newPage({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
  mobile.on("pageerror", e => errors.push(e.message));
  const mobileInputs = [];
  mobile.on("websocket", ws => ws.on("framesent", ({payload}) => {
    try { const frame = JSON.parse(String(payload)); if (frame.type === "input") mobileInputs.push(frame); } catch {}
  }));
  await mobile.goto(`http://127.0.0.1:${address.port}`);
  await mobile.getByRole("button", { name: "Open terminal" }).tap();
  await mobile.getByRole("status").filter({ hasText: "Connected" }).waitFor();
  if (await mobile.locator(".xterm-helper-textarea").evaluate(element => element === document.activeElement)) throw new Error("Opening a mobile terminal focuses the keyboard");
  const cdp = await mobile.context().newCDPSession(mobile);
  const swipe = async (direction) => {
    const box = await mobile.locator(".xterm-screen").boundingBox();
    const x = box.x + box.width / 2;
    const top = box.y + 40, bottom = box.y + box.height - 40;
    const start = direction === "older" ? top : bottom;
    const end = direction === "older" ? bottom : top;
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y: start, id: 1 }] });
    for (let step = 1; step <= 12; step++) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x, y: start + (end - start) * step / 12, id: 1 }] });
    }
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
  };
  const mobileRows = mobile.locator(".xterm-rows");
  for (let i=0; i<8 && !(await mobileRows.textContent()).includes("history-000"); i++) {
    const before = await mobileRows.textContent();
    await swipe("older");
    await mobile.waitForFunction(before => document.querySelector(".xterm-rows")?.textContent !== before, before);
  }
  if (!(await mobileRows.textContent()).includes("history-000")) throw new Error("Finger swipes cannot reach host history");
  for (let i=0; i<8 && !(await mobileRows.textContent()).includes("LIVE-after-history"); i++) {
    const before = await mobileRows.textContent();
    await swipe("newer");
    await mobile.waitForFunction(before => document.querySelector(".xterm-rows")?.textContent !== before, before);
  }
  if (!(await mobileRows.textContent()).includes("LIVE-after-history")) throw new Error("Finger swipes cannot return to live output");
  if (mobileInputs.length) throw new Error("Swiping sent input to the agent");
  if (await mobile.locator(".xterm-helper-textarea").evaluate(element => element === document.activeElement)) throw new Error("Swiping opened the keyboard");
  await mobile.locator(".xterm-screen").tap();
  await mobile.waitForFunction(() => document.activeElement?.classList.contains("xterm-helper-textarea"));
  await mobile.waitForFunction(() => { const r=document.querySelector("[role=dialog]")?.getBoundingClientRect(); return r && r.left>=0 && r.right<=window.innerWidth; });
  await mobile.screenshot({ path:screenshot.replace(/\.png$/, "-mobile.png"), fullPage:true, animations:"disabled" });
  await mobile.close();
  if(errors.length)throw new Error(errors.join("\n"));
  console.log("Browser terminal passed: direct input, real tmux input/output, automatic reconnect, resize, wheel/touch history scrolling, mobile tap-to-type, copy and interrupt with and without mouse tracking, live light/dark colors.");
} catch (error) {
  const pages = browser?.contexts()[0]?.pages();
  if (pages?.[0]) { await pages[0].screenshot({path:screenshot,fullPage:true,animations:"disabled"}); console.error(await pages[0].evaluate(()=>document.body.innerText)); }
  throw error;
} finally {
  await browser?.close();await server?.close();await rm(dir,{recursive:true,force:true});
}
