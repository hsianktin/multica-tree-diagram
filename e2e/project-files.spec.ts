import { mkdir, readFile, writeFile, unlink, rmdir } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("Files lists project attachments and browses a published folder", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const run = Date.now().toString(36);
  await api.login(`files-${run}@multica.ai`, "Files");
  const ws = await api.ensureWorkspace("Files", `files-${run}`);
  await api.markUserOnboarded();
  const project = await (
    await api.authedFetch("/api/projects", {
      method: "POST",
      body: JSON.stringify({ title: "Files fixture", mode: "development" }),
    })
  ).json();
  const issue = await api.createIssue("Observation", { project_id: project.id });
  const root = process.env.MULTICA_TEST_FILES_ROOT;
  const folder = root && join(root, ws.id, project.id, "notes");
  try {
    if (folder) {
      await mkdir(folder, { recursive: true });
      await writeFile(join(folder, "estimate.md"), "## Bound\n\nThe estimate is **uniform**.");
    }
    const form = new FormData();
    form.append("file", new Blob(["# A sample"], { type: "text/plain" }), "sample.txt");
    form.append("issue_id", issue.id);
    const base = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
    const uploaded = await fetch(base + "/api/upload-file", {
      method: "POST",
      headers: {
        Authorization: "Bearer " + api.getToken(),
        "X-Workspace-Slug": ws.slug,
      },
      body: form,
    });
    expect(uploaded.status).toBe(200);
    await page.addInitScript((token) => {
      if (token) localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${ws.slug}/projects/${project.id}`);
    await page.getByRole("tab", { name: "Files", exact: true }).click({ timeout: 60000 });
    const files = page.getByRole("region", { name: "Project files" });
    const row = files.getByRole("button", { name: /sample.txt/ });
    await expect(row).toBeVisible();
    await row.click();
    await expect(files.getByText("sample.txt", { exact: true })).toHaveCount(2);
    await files.getByRole("searchbox").fill("different");
    await expect(row).toHaveCount(0);
    await files.getByRole("searchbox").clear();
    if (folder) {
      await files.getByRole("button", { name: "notes", exact: true }).click();
      await files.getByRole("button", { name: "estimate.md" }).click();
      await expect(files.locator("strong")).toHaveText("uniform");
      if (process.env.PROJECT_TREE_CAPTURE) await page.screenshot({ path: testInfo.outputPath("files.png") });
      if (process.env.MULTICA_PROJECT_FILES_EDIT === "true") {
        const original = join(folder, "estimate.md");
        const edit = files.getByRole("button", { name: "Edit", exact: true });
        const editor = files.getByRole("textbox", { name: "File content" });
        const save = files.getByRole("button", { name: "Save", exact: true });
        await files.getByRole("button", { name: "Attach to issue" }).click();
        await files.getByRole("textbox", { name: "Issue ID" }).fill(issue.id);
        await files.getByRole("button", { name: "Link original" }).click();
        await expect(files.getByText(/Linked. The attachment/)).toBeVisible();
        await edit.click();
        await editor.fill("**Revised**");
        await save.click();
        await expect(files.locator("strong")).toHaveText("Revised");
        expect(await readFile(original, "utf8")).toBe("**Revised**");
        const listing = await (await api.authedFetch(`/api/projects/${project.id}/files`)).json();
        const linked = listing.attachments.find((a: { filename: string }) => a.filename === "estimate.md");
        expect(await (await api.authedFetch(linked.download_url)).text()).toBe("**Revised**");
        await edit.click();
        await editor.fill("My draft");
        await writeFile(original, "**External edit**");
        await save.click();
        await expect(files.getByRole("alert")).toContainText("changed on disk");
        await expect(editor).toHaveValue("My draft");
        expect(await readFile(original, "utf8")).toBe("**External edit**");
        await files.getByRole("button", { name: "Cancel", exact: true }).click();
      }
      const pending = page.waitForEvent("download");
      await files.getByRole("button", { name: "Download", exact: true }).click();
      const download = await pending;
      expect(download.suggestedFilename()).toBe("estimate.md");
      expect(await download.failure()).toBeNull();
      await files.getByRole("button", { name: "Parent folder" }).click();
      await expect(row).toBeVisible();
    }
  } finally {
    await api.deleteIssue(issue.id);
    await api.authedFetch("/api/projects/" + project.id, { method: "DELETE" });
    if (folder) {
      await unlink(join(folder, "estimate.md"));
      await rmdir(folder);
    }
  }
});
