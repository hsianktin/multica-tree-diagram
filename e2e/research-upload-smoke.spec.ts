import { expect, test } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("real bytes link to a standard issue comment and an unlinked Research message", async () => {
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`real-upload-${suffix}@multica.ai`, "Research Upload");
  const workspace = await api.ensureWorkspace("Upload smoke", `upload-smoke-${suffix}`);
  const request = async (path: string, method = "GET", data?: object) => {
    const r = await api.authedFetch(path, { method, body: data && JSON.stringify(data) });
    expect(r.ok, await r.clone().text()).toBe(true);
    return r.json();
  };
  const { id } = await request("/api/projects", "POST", { title: "Upload smoke", mode: "development" });
  const project = `/api/projects/${id}`;
  const contents = "Verify the bytes behind the attachment";
  const apiBase = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
  const upload = async (issueId?: string) => {
    const form = new FormData();
    form.append("file", new Blob([contents], { type: "text/plain" }), "evidence.txt");
    if (issueId) form.append("issue_id", issueId);
    const r = await fetch(`${apiBase}/api/upload-file`, {
      method: "POST", body: form,
      headers: { Authorization: `Bearer ${api.getToken()}`, "X-Workspace-Slug": workspace.slug },
    });
    expect(r.ok, await r.clone().text()).toBe(true);
    return r.json();
  };
  try {
    const issue = await api.createIssue("Attachment recipient", { project_id: id, status: "backlog" });
    await request(project, "PUT", { mode: "research" });
    const { node } = await request(`${project}/nodes`, "POST", { title: "Unlinked root" });
    await request(`${project}/nodes/${node.id}/branches`, "POST", { title: "Linked node", issue_id: issue.id, relation_type: "AND" });
    const issueFile = await upload(issue.id);
    const comment = await request(`/api/issues/${issue.id}/comments`, "POST", {
      content: `[evidence.txt](${issueFile.markdown_url})`, attachment_ids: [issueFile.id],
    });
    const comments = await request(`/api/issues/${issue.id}/comments`);
    expect(comments).toMatchObject([{ id: comment.id, attachments: [{ id: issueFile.id }] }]);
    const standalone = await upload();
    const message = await request(`${project}/steer`, "POST", { node_id: node.id, attachment_ids: [standalone.id] });
    expect(await request(`${project}/messages?node_id=${node.id}&limit=60`)).toMatchObject({
      messages: [{ id: message.id, content: "", attachments: [{ id: standalone.id }] }],
    });
    for (const attachment of [issueFile, standalone]) {
      const response = await api.authedFetch(`/api/attachments/${attachment.id}/download`);
      expect(await response.text()).toBe(contents);
    }
  } finally {
    await api.cleanup();
    await api.authedFetch(project, { method: "DELETE" });
  }
});
