import { mkdir, rm, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { expect as playwrightExpect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

if (process.env.PLAYWRIGHT_CHROMIUM_PATH) {
  test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_PATH } });
}

const expect = playwrightExpect.configure({ timeout: 20_000 });

test("pin dock slides without losing reading position and follows the workspace theme", async ({ page }) => {
  test.setTimeout(180_000);
  page.setDefaultNavigationTimeout(120_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`dock-motion-${suffix}@multica.ai`, "Reader");
  const ws = await api.ensureWorkspace("Dock motion", `dock-motion-${suffix}`);
  await api.markUserOnboarded();
  const response = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Paper", mode: "development" }) });
  expect(response.ok).toBeTruthy();
  const project = (await response.json()).id;
  try {
    const issue = await api.createIssue("Discussion", { project_id: project, status: "backlog" });
    const reviewNotes = [
      "Please compare the baseline and refined model on the same synthetic dataset. Keep the random seed fixed for reproducibility.",
      "Reviewed the baseline. The error is 0.18. Please publish the complete comparison with the experimental command so the result can be replayed.",
      "The refined model reaches 0.12. Check whether a final pass improves it further without changing the input data.",
      "The final trial is promising. Pin the comparison report and the interactive preview beside this conversation for the next review.",
    ];
    for (let i = 0; i < 16; i++) {
      const comment = await api.authedFetch(`/api/issues/${issue.id}/comments`, {
        method: "POST", body: JSON.stringify({ content: reviewNotes[i - 12] ?? (`Comment ${i}. ` + "A longer research conversation. ".repeat(20)) }),
      });
      expect(comment.ok).toBeTruthy();
    }
    async function pin(name: string, content: string, type: string) {
      const form = new FormData();
      form.set("file", new Blob([content], { type }), name);
      form.set("issue_id", issue.id);
      const origin = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
      const uploaded = await fetch(origin + "/api/upload-file", {
        method: "POST", body: form,
        headers: { Authorization: "Bearer " + api.getToken(), "X-Workspace-ID": ws.id },
      });
      expect(uploaded.ok, await uploaded.clone().text()).toBeTruthy();
      const pinned = await api.authedFetch(`/api/conversations/issue/${issue.id}/pins`, {
        method: "PUT", body: JSON.stringify({ label: name, attachment_id: (await uploaded.json()).id }),
      });
      expect(pinned.ok).toBeTruthy();
    }
    await pin("sample.html", '<p id="sample">Preview</p><style>@media(prefers-color-scheme:dark){#sample{color:rgb(238,238,238)}}</style>', "text/html");
    await pin("notes.md", "# Observations\n\n**Confirmed** · three reproducible trials\n\n| Trial | Error | Status |\n| --- | ---: | --- |\n| Baseline | 0.18 | Complete |\n| Refined | 0.12 | Complete |\n| Final | 0.08 | Complete |\n\n## Reproduce\n\n```sh\npython experiment.py --seed 42\n```\n\n> Verify the result before scaling to production.\n\n*Illustrative data for the demo workspace.*", "text/markdown");
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
      localStorage.setItem("theme", "system");
    }, api.getToken());
    await page.setViewportSize({ width: 1600, height: 960 });
    await page.emulateMedia({ colorScheme: "light", reducedMotion: "no-preference" });
    await page.goto(`/${ws.slug}/issues/${issue.identifier}`, { waitUntil: "domcontentloaded" });
    const dock = page.getByRole("complementary", { name: "Pinned files" });
    const trigger = page.locator("[data-file-dock-layout]").getByRole("button", { name: "Pinned files", exact: true });
    const slide = page.locator("[data-file-dock-slide]");
    await dock.getByRole("button", { name: "notes.md" }).click();
    await expect(dock.getByRole("heading", { name: "Observations" })).toBeVisible();
    const markdown = dock.locator("[data-rich-content]");
    await expect(markdown).toHaveClass(/rich-text-editor/);
    await page.screenshot({ path: test.info().outputPath("dock-light.png"), animations: "disabled" });
    const lightColor = await markdown.evaluate(el => getComputedStyle(el).color);
    await page.emulateMedia({ colorScheme: "dark" });
    await expect(page.locator("html")).toHaveClass(/dark/);
    await expect.poll(() => markdown.evaluate(el => getComputedStyle(el).color)).not.toBe(lightColor);
    await expect.poll(() => markdown.evaluate(el => getComputedStyle(el).color === getComputedStyle(el.closest("aside")!).color)).toBe(true);
    await page.screenshot({ path: test.info().outputPath("dock-dark.png"), animations: "disabled" });
    await dock.getByRole("button", { name: "sample.html" }).click();
    const sample = dock.frameLocator('iframe[title="sample.html"]').locator("#sample");
    await expect(sample).toHaveCSS("color", "rgb(238, 238, 238)");
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(slide).toHaveCount(0);
    const row = page.getByRole("log").locator("[data-conversation-row]").nth(6);
    await row.evaluate(el => el.scrollIntoView({ block: "start" }));
    const top = (await row.boundingBox())!.y;
    const animation = await trigger.evaluate(async (button: HTMLButtonElement) => {
      button.click();
      await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
      const panel = document.querySelector<HTMLElement>("[data-file-dock-slide]")!;
      return panel.getAnimations().some(animation => animation instanceof CSSTransition && animation.transitionProperty === "width");
    });
    expect(animation).toBe(true);
    await expect.poll(async () => Math.abs((await row.boundingBox())!.y - top)).toBeLessThan(2);
    await expect.poll(() => slide.evaluate(el => el.getAnimations().length)).toBe(0);
    await expect.poll(async () => Math.abs((await row.boundingBox())!.y - top)).toBeLessThan(2);
    // Sample actual layout on every animation frame, including the frame
    // after the exiting preview is removed. The properties panel and preview
    // must trade space without temporarily squeezing the chat between both.
    const sampleMotion = (button: typeof trigger) => button.evaluate(async el => {
      const log = document.querySelector<HTMLElement>('[role="log"]')!;
      const panel = document.querySelector<HTMLElement>('[data-right-sidebar-panel]')!;
      const row = log.querySelectorAll<HTMLElement>('[data-conversation-row]')[6];
      const column = log.firstElementChild!;
      const maxColumn = parseFloat(getComputedStyle(column).maxWidth);
      const measure = () => ({
        time: performance.now(),
        chat: log.getBoundingClientRect().width,
        column: column.getBoundingClientRect().width,
        expectedColumn: Math.min(log.clientWidth, maxColumn),
        dock: document.querySelector('[data-file-dock-slide]')?.getBoundingClientRect().width ?? 0,
        details: panel.getBoundingClientRect().width,
        anchor: row.getBoundingClientRect().top - log.getBoundingClientRect().top,
        bottom: log.scrollHeight - log.scrollTop - log.clientHeight,
      });
      const transitions = new Set<string>();
      const onTransition = (event: TransitionEvent) => {
        if (event.target instanceof Element && event.target.matches("[data-file-dock-slide]") && event.propertyName === "width") transitions.add("dock");
        if (event.target === panel && event.propertyName === "flex-grow") transitions.add("details");
      };
      document.addEventListener("transitionrun", onTransition);
      const frames = [measure()];
      (el as HTMLButtonElement).click();
      const start = performance.now();
      do {
        await new Promise<void>(resolve => requestAnimationFrame(() => setTimeout(resolve, 0)));
        frames.push(measure());
      } while (performance.now() - start < 600);
      document.removeEventListener("transitionrun", onTransition);
      return { frames, transitions: [...transitions] };
    });
    const verifyMotion = async (button: typeof trigger, following = false) => {
      const { frames, transitions } = await sampleMotion(button);
      const first = frames[0];
      const last = frames.at(-1)!;
      await test.info().attach("pin-layout-frames", { body: JSON.stringify(frames), contentType: "application/json" });
      console.log("Pin widths", { first, last, minChat: Math.min(...frames.map(frame => frame.chat)), maxChat: Math.max(...frames.map(frame => frame.chat)), samples: frames.length });
      // A busy headless renderer can skip an entire 220 ms transition.
      // Require the real CSS transition event in that case, and still check
      // every displayed frame for incorrect width, overflow or scroll jumps.
      const missedFrames = frames.some((frame, index) => index > 0 && frame.time - frames[index - 1].time >= 220);
      const intermediateDock = frames.some(frame => frame.dock > 1 && frame.dock < Math.max(first.dock, last.dock) - 1);
      expect(intermediateDock || (missedFrames && transitions.includes("dock")), JSON.stringify(frames)).toBeTruthy();
      if (Math.max(first.details, last.details) > 5) {
        const intermediateDetails = frames.some(frame => frame.details > 1 && frame.details < Math.max(first.details, last.details) - 1);
        expect(intermediateDetails || (missedFrames && transitions.includes("details"))).toBeTruthy();
      }
      const scrollDrift = (frame: typeof first) => following ? Math.abs(frame.bottom) : Math.abs(frame.anchor - first.anchor);
      for (const [index, frame] of frames.entries()) {
        expect(Math.abs(frame.column - frame.expectedColumn)).toBeLessThan(2);
        expect(frame.chat).toBeGreaterThanOrEqual(Math.min(first.chat, last.chat) - 15);
        expect(frame.chat).toBeLessThanOrEqual(Math.max(first.chat, last.chat) + 15);
        expect(Math.abs(frame.chat + frame.dock + frame.details - first.chat - first.dock - first.details)).toBeLessThan(3);
        if (scrollDrift(frame) >= 3) {
          // Reading a moving bounding box can force layout before the app's
          // ResizeObserver runs. Only accept a correction at that same width,
          // within the next rendering interval.
          const next = frames[index + 1];
          expect(next && next.time - frame.time < 34 && Math.abs(next.chat - frame.chat) < 1 && scrollDrift(next) < 3).toBeTruthy();
        }
      }
      return { first, last, intermediateDock };
    };
    const withDetails = await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }));
    expect(withDetails.last.details).toBeGreaterThan(280);
    await expect(trigger).toBeFocused();
    await verifyMotion(trigger);
    await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await page.getByRole("button", { name: "Hide issue details" }).click();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBe(0);
    await expect(page.locator('[data-right-sidebar-motion="enabled"]')).toHaveCount(0);
    await row.evaluate(el => el.scrollIntoView({ block: "start" }));
    const openingWithoutDetails = await verifyMotion(trigger);
    const withoutDetails = await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }));
    expect(openingWithoutDetails.intermediateDock || withoutDetails.intermediateDock).toBeTruthy();
    expect(withoutDetails.last.details).toBe(0);
    await expect(page.getByRole("button", { name: "Show issue details" })).toBeVisible();
    await page.getByRole("log").evaluate(el => { el.scrollTop = el.scrollHeight; });
    await verifyMotion(trigger, true);
    await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }), true);
    await verifyMotion(trigger, true);
    await verifyMotion(page.getByRole("button", { name: "Show issue details" }), true);
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeFocused();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBeCloseTo(withDetails.last.details, 0);
    await expect(page.locator('[data-right-sidebar-motion="enabled"]')).toHaveCount(0);
    // Dispatch reversals during the transition itself. A regular Playwright
    // click on the moving close button would wait until its position is stable.
    const reversals = await trigger.evaluate(async (button: HTMLButtonElement) => {
      const widths: number[] = [];
      for (let i = 0; i < 3; i++) {
        button.click();
        await new Promise<void>(resolve => requestAnimationFrame(() => requestAnimationFrame(() => resolve())));
        widths.push(document.querySelector("[data-file-dock-slide]")?.getBoundingClientRect().width ?? 0);
      }
      const expandedWidth = button.closest<HTMLElement>("[data-file-dock-container]")!.clientWidth * 0.4;
      return { widths, expandedWidth };
    });
    expect(reversals.widths[0]).toBeGreaterThan(0);
    expect(reversals.widths[0]).toBeLessThan(reversals.expandedWidth);
    await expect(dock).toBeVisible();
    await expect.poll(() => slide.evaluate(el => el.getAnimations().length)).toBe(0);
    await dock.press("Escape");
    await expect(trigger).toBeFocused();
    await expect(slide).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeVisible();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBeCloseTo(withDetails.last.details, 0);
    // The medium layout replaces conversation content but keeps a desktop
    // Details panel. Its return must not instantly clip the exiting overlay.
    await page.setViewportSize({ width: 1000, height: 960 });
    const pane = page.locator("[data-file-dock-container]");
    await expect.poll(() => pane.evaluate(el => el.clientWidth)).toBeGreaterThanOrEqual(900);
    const paneWidth = await pane.evaluate(el => el.clientWidth);
    expect(paneWidth).toBeGreaterThanOrEqual(900);
    expect(paneWidth).toBeLessThan(1080);
    await trigger.click();
    await expect(trigger).toBeHidden();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBe(0);
    await expect(dock).toHaveCSS("opacity", "1");
    const { frames: overlayFrames } = await sampleMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await test.info().attach("medium-pin-layout-frames", { body: JSON.stringify(overlayFrames), contentType: "application/json" });
    expect(overlayFrames.some(frame => frame.details > 1 && frame.details < withDetails.last.details - 1)).toBeTruthy();
    for (const frame of overlayFrames) {
      expect(Math.abs(frame.chat + frame.details - paneWidth)).toBeLessThan(3);
      if (frame.dock > 0) expect(Math.abs(frame.dock - frame.chat)).toBeLessThan(3);
    }
    await expect(trigger).toBeFocused();
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeVisible();
    await page.setViewportSize({ width: 1600, height: 960 });
    await trigger.click();
    await expect(dock).toBeVisible();
    await page.setViewportSize({ width: 420, height: 800 });
    await expect(trigger).toBeHidden();
    await expect(dock).toBeVisible();
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(trigger).toBeFocused();
    await expect(slide).toHaveCount(0);
    await page.emulateMedia({ reducedMotion: "reduce" });
    await trigger.click();
    await expect(dock).toBeVisible();
    await expect(slide).toHaveCSS("transition-duration", "0s");
    await expect(dock).toHaveCSS("transition-duration", "0s");
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(slide).toHaveCount(0);
    await page.setViewportSize({ width: 1600, height: 960 });
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeVisible();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBeCloseTo(withDetails.last.details, 0);
    await trigger.click();
    await expect(slide).toHaveCSS("transition-duration", "0s");
    await expect(page.locator('[data-right-sidebar-panel]')).toHaveCSS("transition-duration", "0s");
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(slide).toHaveCount(0);
    await expect(trigger).toBeFocused();
  } finally {
    await api.cleanup();
    await api.authedFetch(`/api/projects/${project}`, { method: "DELETE" });
  }
});

test("conversation pins and rich links stay isolated between issues, research chats and standalone chat", async ({ page, context, baseURL }) => {
  test.setTimeout(300_000);
  page.setDefaultTimeout(25_000);
  page.setDefaultNavigationTimeout(120_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`pins-${suffix}@multica.ai`, "Reader");
  const ws = await api.ensureWorkspace("Dock links", `pins-${suffix}`);
  await api.markUserOnboarded();
  const base = `/${ws.slug}`;
  async function request(path: string, body?: object, method = "POST") {
    const result = await api.authedFetch(path, body ? { method, body: JSON.stringify(body) } : { method: "GET" });
    expect(result.ok, await result.clone().text()).toBeTruthy();
    return result.json();
  }
  const { id: project } = await request("/api/projects", { title: "Shared project", mode: "development" });
  const projectEndpoint = `/api/projects/${project}`;
  const pinLabel = "notes / A+B";
  const origin = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
  async function pin(kind: "issue" | "chat", id: string, label: string, marker: string) {
    const form = new FormData();
    form.set("file", new Blob([marker], { type: "text/plain" }), "notes.txt");
    form.set(kind === "issue" ? "issue_id" : "chat_session_id", id);
    const uploaded = await fetch(origin + "/api/upload-file", {
      method: "POST", body: form,
      headers: { Authorization: "Bearer " + api.getToken(), "X-Workspace-ID": ws.id },
    });
    expect(uploaded.ok, await uploaded.clone().text()).toBeTruthy();
    await request(`/api/conversations/${kind}/${id}/pins`, {
      label, attachment_id: (await uploaded.json()).id,
    }, "PUT");
  }
  const href = (id: string, label?: string) => `${base}/issues/${id}?pins=1` +
    (label !== undefined ? "&pin=" + encodeURIComponent(label) : "");
  const dock = page.getByRole("complementary", { name: "Pinned files" });
  const trigger = page.getByRole("button", { name: "Pinned files", exact: true });
  const sessions: string[] = [];
  const verifySharedMotion = async (button: typeof trigger) => {
    await expect.poll(() => button.evaluate(el => {
      const slide = el.closest("[data-file-dock-layout]")?.querySelector("[data-file-dock-slide]");
      return slide?.getAnimations().length ?? 0;
    })).toBe(0);
    const frames = await button.evaluate(async el => {
      const layout = el.closest<HTMLElement>("[data-file-dock-layout]")!;
      const conversation = layout.firstElementChild!;
      const measure = () => ({
        container: layout.getBoundingClientRect().width,
        conversation: conversation.getBoundingClientRect().width,
        pin: layout.querySelector("[data-file-dock-slide]")?.getBoundingClientRect().width ?? 0,
      });
      const frames = [measure()];
      (el as HTMLButtonElement).click();
      const start = performance.now();
      do {
        await new Promise<void>(resolve => requestAnimationFrame(() => setTimeout(resolve, 0)));
        frames.push(measure());
      } while (performance.now() - start < 600);
      return frames;
    });
    const first = frames[0];
    const last = frames.at(-1)!;
    expect(frames.some(frame => frame.pin > 1 && frame.pin < Math.max(first.pin, last.pin) - 1)).toBeTruthy();
    for (const frame of frames) {
      expect(Math.abs(frame.container - frame.conversation - frame.pin)).toBeLessThan(3);
      expect(frame.conversation).toBeGreaterThanOrEqual(Math.min(first.conversation, last.conversation) - 2);
      expect(frame.conversation).toBeLessThanOrEqual(Math.max(first.conversation, last.conversation) + 2);
    }
    await test.info().attach("shared-pin-layout-frames", { body: JSON.stringify(frames), contentType: "application/json" });
  };
  try {
    const a = await api.createIssue("First conversation", { project_id: project, status: "backlog" });
    const b = await api.createIssue("Second conversation", { project_id: project, status: "backlog" });
    await pin("issue", a.id, pinLabel, "Only in first conversation");
    await pin("issue", a.id, "first alternative", "First alternative");
    await pin("issue", b.id, pinLabel, "Only in second conversation");
    await request(`/api/issues/${a.id}/comments`, { content: `[Open second preview](${href(b.id, pinLabel)})` });
    const pastedLink = new URL(href(b.id, pinLabel), baseURL!).href;
    await request(`/api/issues/${b.id}/comments`, { content: pastedLink });

    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1600, height: 960 });
    await context.grantPermissions(["clipboard-read", "clipboard-write"]);
    await page.goto(href(a.id, pinLabel), { waitUntil: "domcontentloaded" });
    await expect(dock.getByText("Only in first conversation")).toBeVisible();
    await dock.getByRole("button", { name: "Copy selected file link" }).click();
    const copied = await page.evaluate(() => navigator.clipboard.readText());
    expect(new URL(copied).pathname).toBe(`${base}/issues/${a.id}`);
    expect(new URL(copied).searchParams.get("pin")).toBe(pinLabel);
    await dock.getByRole("button", { name: "Copy all pins link" }).click();
    const all = await page.evaluate(() => navigator.clipboard.readText());
    expect(new URL(all).search).toBe("?pins=1");
    await page.reload({ waitUntil: "domcontentloaded" });
    // The isolated development server can rebuild the lazy reader chunk on reload.
    await expect(dock.getByText("Only in first conversation")).toBeVisible({ timeout: 60_000 });
    await page.getByRole("link", { name: "Open second preview" }).click();
    await expect(dock.getByText("Only in second conversation")).toBeVisible();
    await expect(page.getByText("Only in first conversation")).toHaveCount(0);
    await expect(dock.getByRole("button", { name: "first alternative" })).toHaveCount(0);
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(trigger).toBeFocused();
    await page.getByRole("link", { name: pastedLink }).click();
    await expect(dock.getByText("Only in second conversation")).toBeVisible();
    await page.goto(href(b.id, "missing"), { waitUntil: "domcontentloaded" });
    await expect(dock.getByText("This pin is unavailable. Choose another file.")).toBeVisible();
    await expect(dock.getByText("Only in second conversation")).toHaveCount(0);
    await dock.getByRole("button", { name: pinLabel }).click();
    await expect(dock.getByText("Only in second conversation")).toBeVisible();

    await page.setViewportSize({ width: 420, height: 800 });
    await page.goto(`${base}/issues/${a.id}`, { waitUntil: "domcontentloaded" });
    await expect(trigger).toBeVisible();
    await expect(dock).toHaveCount(0);
    await page.goto(href(a.id, pinLabel), { waitUntil: "domcontentloaded" });
    await expect(dock.getByText("Only in first conversation")).toBeVisible();
    await expect(trigger).toBeHidden();
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(trigger).toBeFocused();

    // Project Files remains a source browser without a conversation dock.
    await page.setViewportSize({ width: 1600, height: 960 });
    await page.goto(`${base}/projects/${project}?view=files`, { waitUntil: "domcontentloaded" });
    await expect(page.getByRole("region", { name: "Project files" })).toBeVisible();
    await expect(trigger).toHaveCount(0);
    await expect(dock).toHaveCount(0);

    await request(projectEndpoint, { mode: "research" }, "PUT");
    const { node: root } = await request(`${projectEndpoint}/nodes`, { title: "Root" });
    const { node } = await request(`${projectEndpoint}/nodes/${root.id}/branches`, {
      title: "First node", issue_id: a.id, relation_type: "AND",
    });
    const manager = await api.seedProjectManager(project);
    const { manager_issue_id: managerIssue } = await request(projectEndpoint);
    await pin("issue", managerIssue, "manager preview", "Only in Main Agent");
    await page.goto(`${base}/projects/${project}?view=chat&node=${node.id}`, { waitUntil: "domcontentloaded" });
    await expect(trigger).toBeVisible();
    await expect(dock.getByRole("button", { name: pinLabel })).toBeVisible();
    await dock.getByRole("button", { name: pinLabel }).click();
    await expect(dock.getByText("Only in first conversation")).toBeVisible();
    await verifySharedMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await verifySharedMotion(trigger);
    await verifySharedMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await page.getByRole("button", { name: "Main Agent", exact: true }).click();
    await expect(trigger).toBeVisible();
    await expect(dock.getByText("Only in Main Agent")).toBeVisible();
    await expect(dock.getByRole("button", { name: pinLabel })).toHaveCount(0);
    await verifySharedMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await verifySharedMotion(trigger);

    const { id: session } = await request("/api/chat/sessions", { agent_id: manager.id, title: "Standalone chat" });
    sessions.push(session);
    await pin("chat", session, pinLabel, "Only in standalone chat");
    await page.goto(`${base}/chat?session=${session}&pins=1&pin=${encodeURIComponent(pinLabel)}`, { waitUntil: "domcontentloaded" });
    await expect(dock.getByText("Only in standalone chat")).toBeVisible();
    await expect(dock.getByText("Only in Main Agent")).toHaveCount(0);
    await verifySharedMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await verifySharedMotion(trigger);
    await dock.getByRole("button", { name: "Copy selected file link" }).click();
    const chatLink = new URL(await page.evaluate(() => navigator.clipboard.readText()));
    expect(chatLink.pathname).toBe(`${base}/chat`);
    expect(chatLink.searchParams.get("session")).toBe(session);
    expect(chatLink.searchParams.get("pin")).toBe(pinLabel);
    await page.reload({ waitUntil: "domcontentloaded" });
    await expect(dock.getByText("Only in standalone chat")).toBeVisible({ timeout: 60_000 });
    const removed = await api.authedFetch(`/api/conversations/chat/${session}/pins?label=${encodeURIComponent(pinLabel)}`, { method: "DELETE" });
    expect(removed.ok).toBeTruthy();
    await expect(dock.getByText("Only in standalone chat")).toHaveCount(0);

    const { id: projectChat } = await request("/api/chat/sessions", {
      agent_id: manager.id, project_id: project, title: "Project chat",
    });
    sessions.push(projectChat);
    await pin("chat", projectChat, pinLabel, "Only in project chat");
    await page.setViewportSize({ width: 420, height: 800 });
    await page.goto(`${base}/chat?session=${projectChat}`, { waitUntil: "domcontentloaded" });
    await expect(trigger).toBeVisible();
    await expect(dock).toHaveCount(0);
    await page.goto(`${base}/chat?session=${projectChat}&pins=1&pin=${encodeURIComponent(pinLabel)}`, { waitUntil: "domcontentloaded" });
    await expect(dock.getByText("Only in project chat")).toBeVisible();
    await expect(dock.getByRole("button", { name: "manager preview" })).toHaveCount(0);
    await dock.getByRole("button", { name: "Close pinned files" }).click();
    await expect(trigger).toBeFocused();
  } finally {
    for (const session of sessions) await api.authedFetch(`/api/chat/sessions/${session}`, { method: "DELETE" });
    await api.cleanup();
    await api.authedFetch(projectEndpoint, { method: "DELETE" });
  }
});

test("project path pins refresh in their owning conversation and the project browser stays independent", async ({ page }) => {
  const root = process.env.MULTICA_TEST_FILES_ROOT;
  test.skip(!root, "Requires an isolated published project folder");
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`path-pin-${suffix}@multica.ai`, "Reader");
  const ws = await api.ensureWorkspace("Path pin", `path-pin-${suffix}`);
  await api.markUserOnboarded();
  const result = await api.authedFetch("/api/projects", { method: "POST", body: JSON.stringify({ title: "Path project" }) });
  expect(result.ok).toBeTruthy();
  const { id: project } = await result.json();
  const folder = join(root!, ws.id, project);
  const endpoint = `/api/projects/${project}`;
  try {
    const issue = await api.createIssue("Path discussion", { project_id: project });
    await mkdir(folder, { recursive: true });
    const file = join(folder, "notes.md");
    await writeFile(file, "# Original\n\n" + "A test paragraph.\n\n".repeat(80));
    await page.setViewportSize({ width: 300, height: 200 });
    await page.setContent("<h1>Original figure</h1>");
    await page.screenshot({ path: join(folder, "figure.png") });
    await page.pdf({ path: join(folder, "draft.pdf") });
    const pinPath = async (label: string, path: string) => {
      const response = await api.authedFetch(`/api/conversations/issue/${issue.id}/pins`, {
      method: "PUT", body: JSON.stringify({ label, path }),
      });
      expect(response.ok, await response.clone().text()).toBeTruthy();
    };
    await pinPath("Figure", "figure.png");
    await pinPath("PDF", "draft.pdf");
    await pinPath("Notes", "notes.md");
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.setViewportSize({ width: 1600, height: 960 });
    await page.goto(`/${ws.slug}/issues/${issue.id}?pins=1&pin=Notes`);
    const dock = page.getByRole("complementary", { name: "Pinned files" });
    await expect(dock.getByRole("heading", { name: "Original" })).toBeVisible();
    const reader = dock.getByRole("region", { name: "Notes" });
    await reader.evaluate(el => { el.scrollTop = 300; });
    await expect(reader).toHaveJSProperty("scrollTop", 300);
    await writeFile(file, "# Revised\n\n" + "A test paragraph.\n\n".repeat(80));
    await dock.getByRole("button", { name: "Refresh files" }).click();
    await expect(dock.getByRole("heading", { name: "Revised" })).toBeVisible();
    await expect(reader).toHaveJSProperty("scrollTop", 300);
    await dock.getByRole("button", { name: "Figure" }).click();
    const figure = dock.getByRole("img", { name: "figure.png" });
    await expect(figure).toHaveJSProperty("naturalWidth", 300);
    const generator = await page.context().newPage();
    try {
      await generator.setViewportSize({ width: 400, height: 240 });
      await generator.setContent("<h1>Revised figure</h1>");
      await generator.screenshot({ path: join(folder, "figure.png") });
      await generator.pdf({ path: join(folder, "draft.pdf") });
    } finally {
      await generator.close();
    }
    await dock.getByRole("button", { name: "Refresh files" }).click();
    await expect(figure).toHaveJSProperty("naturalWidth", 400);
    await dock.getByRole("button", { name: "PDF" }).click();
    await expect(dock.locator('iframe[title="draft.pdf"]')).toBeVisible();
    await page.goto(`/${ws.slug}/projects/${project}?view=files`);
    const files = page.getByRole("region", { name: "Project files" });
    await files.getByRole("button", { name: "notes.md" }).click();
    await expect(files.getByRole("heading", { name: "Revised" })).toBeVisible();
    await expect(files.getByRole("button", { name: "Pin to sidebar" })).toHaveCount(0);
    await expect(dock).toHaveCount(0);
  } finally {
    await rm(folder, { recursive: true, force: true });
    await api.cleanup();
    await api.authedFetch(endpoint, { method: "DELETE" });
  }
});
