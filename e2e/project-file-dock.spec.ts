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
    // The Linux desktop client draws its window buttons over the top right corner
    // and publishes their widths on the root.
    const closePins = dock.getByRole("button", { name: "Close pinned files" });
    const clearance = () => closePins.evaluate(el => window.innerWidth - el.getBoundingClientRect().right);
    await page.evaluate(() => {
      document.documentElement.style.setProperty("--mc-controls", "113px");
      document.documentElement.style.setProperty("--mc-button", "40px");
    });
    await expect.poll(clearance).toBeGreaterThanOrEqual(153);
    await closePins.click();
    await expect(slide).toHaveCount(0);
    await trigger.click();
    await expect.poll(clearance).toBeGreaterThanOrEqual(153);
    expect(await clearance()).toBeLessThan(170);
    await page.evaluate(() => {
      document.documentElement.style.removeProperty("--mc-controls");
      document.documentElement.style.removeProperty("--mc-button");
    });
    await expect(markdown).toBeVisible();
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
      const panel = document.querySelector<HTMLElement>("[data-file-dock-slide] > aside")!;
      return panel.getAnimations().some(animation => animation instanceof CSSTransition && animation.transitionProperty === "transform");
    });
    expect(animation).toBe(true);
    await expect.poll(async () => Math.abs((await row.boundingBox())!.y - top)).toBeLessThan(2);
    await expect.poll(() => dock.evaluate(el => el.getAnimations().length)).toBe(0);
    await expect.poll(async () => Math.abs((await row.boundingBox())!.y - top)).toBeLessThan(2);
    // Sample actual layout on every animation frame, including the frame after
    // the exiting preview is removed. The conversation may change width once;
    // a width that moves with the preview would wrap its text on every frame.
    const sampleMotion = (button: typeof trigger) => button.evaluate(async el => {
      const log = document.querySelector<HTMLElement>('[role="log"]')!;
      const panel = document.querySelector<HTMLElement>('[data-right-sidebar-panel]')!;
      const row = log.querySelectorAll<HTMLElement>('[data-conversation-row]')[6];
      const layout = log.closest<HTMLElement>("[data-file-dock-layout]")!;
      const measure = () => {
        const aside = layout.querySelector<HTMLElement>("[data-file-dock-slide] > aside");
        return {
          time: performance.now(),
          column: log.firstElementChild!.getBoundingClientRect().width,
          details: panel.getBoundingClientRect().width,
          // Visible part of the preview, from 0 (gone) to 1 (fully open).
          shown: aside ? (layout.getBoundingClientRect().right - aside.getBoundingClientRect().left) / aside.offsetWidth : 0,
          visible: getComputedStyle(log).visibility === "visible",
          anchor: row.getBoundingClientRect().top - log.getBoundingClientRect().top,
          bottom: log.scrollHeight - log.scrollTop - log.clientHeight,
        };
      };
      let slid = false;
      const onTransition = (event: TransitionEvent) => {
        if (event.target instanceof Element && event.target.matches("[data-file-dock-slide] > aside") && event.propertyName === "transform") slid = true;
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
      return { frames, slid };
    });
    const distinctWidths = (widths: number[]) => widths.filter((width, i) => i === 0 || Math.abs(width - widths[i - 1]) > 1).length;
    const verifyMotion = async (button: typeof trigger, { following = false, togglesDetails = false } = {}) => {
      const { frames, slid } = await sampleMotion(button);
      const first = frames[0];
      const last = frames.at(-1)!;
      const detail = JSON.stringify(frames);
      await test.info().attach("pin-layout-frames", { body: detail, contentType: "application/json" });
      expect(slid).toBe(true);
      expect(distinctWidths(frames.map(frame => frame.column)), detail).toBeLessThanOrEqual(2);
      if (!togglesDetails) expect(distinctWidths(frames.map(frame => frame.details)), detail).toBe(1);
      for (const frame of frames) {
        expect(following ? Math.abs(frame.bottom) : Math.abs(frame.anchor - first.anchor), detail).toBeLessThan(3);
        expect(frame.visible).toBe(true);
      }
      return { first, last };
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
    await verifyMotion(trigger);
    const withoutDetails = await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }));
    expect(withoutDetails.last.details).toBe(0);
    await expect(page.getByRole("button", { name: "Show issue details" })).toBeVisible();
    await page.getByRole("log").evaluate(el => { el.scrollTop = el.scrollHeight; });
    await verifyMotion(trigger, { following: true });
    await verifyMotion(dock.getByRole("button", { name: "Close pinned files" }), { following: true });
    await verifyMotion(trigger, { following: true });
    await verifyMotion(page.getByRole("button", { name: "Show issue details" }), { following: true, togglesDetails: true });
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeFocused();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBeCloseTo(withDetails.last.details, 0);
    await expect(page.locator('[data-right-sidebar-motion="enabled"]')).toHaveCount(0);
    // Dispatch reversals during the transition itself. A regular Playwright
    // click on the moving close button would wait until its position is stable.
    // Hold each slide at its midpoint, reverse it, and read where the replacement
    // starts. Wall-clock sampling would measure how fast this build commits.
    const reversals = await trigger.evaluate(async (button: HTMLButtonElement) => {
      const nextSlide = async (previous?: Animation) => {
        const start = performance.now();
        while (performance.now() - start < 2000) {
          const slide = document.querySelector("[data-file-dock-slide] > aside")?.getAnimations()[0];
          if (slide && slide !== previous) return slide;
          await new Promise(requestAnimationFrame);
        }
        throw new Error("The preview did not start sliding");
      };
      const aside = () => document.querySelector<HTMLElement>("[data-file-dock-slide] > aside")!;
      const offsetAt = (animation: Animation, time: number) => {
        animation.pause();
        animation.currentTime = time;
        return new DOMMatrix(getComputedStyle(aside()).transform).m41;
      };
      const result: { width: number; held: number; resumed: number }[] = [];
      button.click();
      let slide = await nextSlide();
      for (let i = 0; i < 2; i++) {
        const held = offsetAt(slide, 60);
        button.click();
        slide = await nextSlide(slide);
        result.push({ width: aside().offsetWidth, held, resumed: offsetAt(slide, 0) });
      }
      slide.play();
      return result;
    });
    for (const { width, held, resumed } of reversals) {
      expect(held).toBeGreaterThan(0);
      expect(held).toBeLessThan(width);
      expect(Math.abs(resumed - held), JSON.stringify(reversals)).toBeLessThan(2);
    }
    await expect(dock).toBeVisible();
    await expect.poll(() => dock.evaluate(el => el.getAnimations().length)).toBe(0);
    await dock.press("Escape");
    await expect(trigger).toBeFocused();
    await expect(slide).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Hide issue details" })).toBeVisible();
    await expect.poll(() => page.locator('[data-right-sidebar-panel]').evaluate(el => el.getBoundingClientRect().width)).toBeCloseTo(withDetails.last.details, 0);
    // The medium layout covers the conversation and Details. Neither may move or
    // disappear before the preview is over them.
    await page.setViewportSize({ width: 1000, height: 960 });
    const pane = page.locator("[data-file-dock-layout]");
    await expect.poll(() => pane.evaluate(el => el.clientWidth)).toBeGreaterThanOrEqual(900);
    expect(await pane.evaluate(el => el.clientWidth)).toBeLessThan(1080);
    const { frames: covering } = await sampleMotion(trigger);
    await expect(trigger).toBeHidden();
    await expect(page.locator("[data-right-sidebar-panel]")).toHaveAttribute("inert", "");
    const { frames: uncovering } = await sampleMotion(dock.getByRole("button", { name: "Close pinned files" }));
    await test.info().attach("medium-pin-layout-frames", { body: JSON.stringify({ covering, uncovering }), contentType: "application/json" });
    for (const frames of [covering, uncovering]) {
      expect(distinctWidths(frames.map(frame => frame.column))).toBe(1);
      expect(distinctWidths(frames.map(frame => frame.details))).toBe(1);
      for (const frame of frames) if (frame.shown < 0.95) expect(frame.visible, JSON.stringify(frame)).toBe(true);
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

test("pin panel opens and closes at once with reduced motion, and switching issues opens the latest message", async ({ page }) => {
  test.setTimeout(90_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`dock-still-${suffix}@multica.ai`, "Reader");
  const ws = await api.ensureWorkspace("Dock still", `dock-still-${suffix}`);
  await api.markUserOnboarded();
  try {
    const issues = [];
    for (const name of ["First", "Second"]) {
      const issue = await api.createIssue(name, { status: "backlog" });
      for (let i = 0; i < 14; i++) {
        const comment = await api.authedFetch(`/api/issues/${issue.id}/comments`, {
          method: "POST", body: JSON.stringify({ content: `${name} ${i}. ` + "A longer conversation. ".repeat(25) }),
        });
        expect(comment.ok).toBeTruthy();
      }
      issues.push(issue);
    }
    await page.addInitScript(token => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.setViewportSize({ width: 1600, height: 900 });
    await page.goto(`/${ws.slug}/issues/${issues[0]!.identifier}`, { waitUntil: "domcontentloaded" });
    const trigger = page.locator("[data-file-dock-layout]").getByRole("button", { name: "Pinned files", exact: true });
    const slide = page.locator("[data-file-dock-slide]");
    await trigger.click();
    await expect(slide).toHaveCount(1);
    expect(await slide.locator("> aside").evaluate(el => [el.getAnimations().length, Math.round(el.closest("[data-file-dock-layout]")!.getBoundingClientRect().right - el.getBoundingClientRect().right)])).toEqual([0, 0]);
    await page.getByRole("button", { name: "Close pinned files" }).click();
    await expect(slide).toHaveCount(0);

    const log = page.getByRole("log");
    const gap = () => log.evaluate(el => el.scrollHeight - el.scrollTop - el.clientHeight);
    await log.hover();
    await page.mouse.wheel(0, -900);
    await expect.poll(gap).toBeGreaterThan(400);
    await page.goto(`/${ws.slug}/issues/${issues[1]!.identifier}`, { waitUntil: "domcontentloaded" });
    await expect(log).toContainText("Second 13.");
    await expect.poll(gap).toBeLessThan(10);
  } finally {
    await api.cleanup();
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
      const preview = el.closest("[data-file-dock-layout]")?.querySelector("[data-file-dock-slide] > aside");
      return preview?.getAnimations().length ?? 0;
    })).toBe(0);
    const { widths, slid } = await button.evaluate(async el => {
      const layout = el.closest<HTMLElement>("[data-file-dock-layout]")!;
      const conversation = layout.querySelector<HTMLElement>("[data-file-dock-conversation]")!;
      const measure = () => conversation.clientWidth - parseFloat(getComputedStyle(conversation).paddingRight);
      let slid = false;
      layout.addEventListener("transitionrun", event => { if (event.propertyName === "transform") slid = true; });
      const widths = [measure()];
      (el as HTMLButtonElement).click();
      const start = performance.now();
      do {
        await new Promise<void>(resolve => requestAnimationFrame(() => setTimeout(resolve, 0)));
        widths.push(measure());
      } while (performance.now() - start < 600);
      return { widths, slid };
    });
    expect(slid).toBe(true);
    // One layout change, never a width that follows the preview.
    expect(widths.filter((width, i) => i > 0 && Math.abs(width - widths[i - 1]) > 1), JSON.stringify(widths)).toHaveLength(1);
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
    await request(`${projectEndpoint}/nodes`, { title: "Root" });
    const node = await api.mappedNode(project, a.id, "First node");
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
