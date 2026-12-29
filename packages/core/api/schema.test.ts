import { afterEach, describe, expect, it, vi } from "vitest";
import { z } from "zod";
import { ApiClient, ApiError } from "./client";
import { parseWithFallback } from "./schema";

// Helper: stub fetch with a single JSON response. Status defaults to 200.
function stubFetchJson(body: unknown, status = 200) {
  vi.stubGlobal(
    "fetch",
    vi.fn().mockResolvedValue(
      new Response(typeof body === "string" ? body : JSON.stringify(body), {
        status,
        headers: { "Content-Type": "application/json" },
      }),
    ),
  );
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("Issue progress response", () => {
  it("rejects malformed progress instead of displaying an empty feed", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({ candidates: [{ following: "true" }], updates: [] });
    await expect(client.getIssueProgress({ projectId: "project-id", issueId: "issue-id", nodeId: "node-id" }))
      .rejects.toThrow("Invalid issue progress");
  });
});

describe("Project conversation response boundaries", () => {
  const client = new ApiClient("https://api.example.test");
  const message = {
    id: "message-1",
    workspace_id: "ws-1",
    project_id: "project-1",
    created_at: "2026-01-01T00:00:00Z",
    role: "user",
    content: "Check the proof",
  };

  it("rejects malformed history and any row from another conversation", async () => {
    for (const response of [
      [{ ...message, content: false }],
      [message, { ...message, node_id: "branch-1" }],
      [{ ...message, project_id: "project-2" }],
      [{ ...message, workspace_id: "ws-2" }],
    ]) {
      stubFetchJson(response);
      await expect(client.listProjectMessages("ws-1", "project-1", null))
        .rejects.toThrow("Invalid project conversation history");
    }
  });

  it("requests a bounded page in the specified workspace and validates its boundary", async () => {
    const floor = { id: message.id, created_at: message.created_at };
    stubFetchJson({ messages: [message], next_cursor: "cursor+/1", history_floor: floor });
    await expect(client.listProjectMessagesPage("ws-1", "project-1", null, { before: "old+/0" }))
      .resolves.toMatchObject({ nextCursor: "cursor+/1", historyFloor: { id: floor.id, createdAt: floor.created_at } });
    expect(fetch).toHaveBeenCalledWith(
      "https://api.example.test/api/projects/project-1/messages?limit=60&before=old%2B%2F0",
      expect.objectContaining({ headers: expect.objectContaining({ "X-Workspace-ID": "ws-1", "X-Workspace-Slug": "" }) }),
    );
    for (const response of [
      [message],
      { messages: [message], next_cursor: "cursor" },
      { messages: [{ ...message, node_id: "sibling" }] },
      { messages: [{ ...message, workspace_id: "foreign" }] },
    ]) {
      stubFetchJson(response);
      await expect(client.listProjectMessagesPage("ws-1", "project-1", null))
        .rejects.toThrow("Invalid project conversation history page");
    }
  });

  it("rejects a malformed or differently scoped steer acknowledgement", async () => {
    for (const response of [{ id: "incomplete" }, { ...message, node_id: "branch-1", attachments: [{ id: "incomplete" }] }, { ...message, node_id: "branch-2" }, {
      ...message, node_id: "branch-1", id: "message-2",
    }]) {
      stubFetchJson(response, 201);
      await expect(client.steerProject("ws-1", "project-1", "branch-1", message.id, message.content))
        .rejects.toThrow("Invalid project conversation message");
    }
  });
});

describe("Project swimlane response boundary", () => {
  const client = new ApiClient("https://api.example.test");
  const empty = { project_id: "project-1", since: "2026-01-01T00:00:00.123456Z", spans: null };

  it("accepts the ISS-13 empty response and defaults later fields", async () => {
    stubFetchJson(empty);
    await expect(client.getProjectSwimlanes("project-1")).resolves.toEqual({
      project_id: empty.project_id, since: empty.since, spans: [], task_statuses: {}, truncated: false,
    });
  });

  it("rejects an invalid time window, incomplete span, or wrong project", async () => {
    for (const response of [
      { ...empty, since: "yesterday" },
      { ...empty, spans: [{ state_kind: "thinking" }] },
      { ...empty, project_id: "another-project" },
    ]) {
      stubFetchJson(response);
      await expect(client.getProjectSwimlanes("project-1")).rejects.toThrow("Invalid project swimlanes response");
    }
  });
});

// These tests cover the five failure modes that white-screened the desktop
// app in past incidents. The contract is: a malformed response degrades to
// an empty/safe shape, never throws into React.
describe("ApiClient schema fallback", () => {
  it("rejects missing pin sources and mismatched mutation labels", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson([{ label: "draft", path: "", attachment_id: null, filename: "", size: 0 }]);
    await expect(client.listConversationFilePins({ kind: "issue", id: "p" })).rejects.toThrow("Invalid conversation file pins");
    stubFetchJson({ label: "other" });
    await expect(client.changeConversationFilePin({ kind: "chat", id: "p" }, { label: "draft", remove: true })).rejects.toThrow("Invalid conversation file pin change");
  });

  it("rejects incomplete project file mutations", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({ saved: false });
    await expect(client.saveProjectFile("project", "a.md", "old", "new")).rejects.toThrow("Invalid project file save");
    stubFetchJson({ id: "missing file" });
    await expect(client.attachProjectFile("project", "a.md", "issue")).rejects.toThrow("Invalid project file attachment");
  });

  it("rejects incomplete project file listings", async () => {
    stubFetchJson({ entries: [{ name: "missing type" }], attachments: [], mounted: true });
    const client = new ApiClient("https://api.example.test");
    await expect(client.listProjectFiles("project", "")).rejects.toThrow("Invalid project files");
  });

  it("rejects malformed report timelines and snapshots", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({ reports: [], schedule: false });
    await expect(client.projectReports("p")).rejects.toThrow("Invalid report timeline");
    stubFetchJson({ reports: [], schedule: false });
    await expect(client.projectReports("p", { hours: 24 })).rejects.toThrow("Invalid report timeline");
    stubFetchJson({ reports: [], schedule: false });
    await expect(client.projectReports("p", { kind: "status", base_version: 0 })).rejects.toThrow("Invalid report timeline");
    stubFetchJson({ nodes: [{ title: "incomplete" }], consensus: [] });
    await expect(client.getProjectReport("p", "status", 1)).rejects.toThrow("Invalid report snapshot");
  });

  it("reads resolved and unresolved retired node IDs without retaining snapshots", async () => {
    const client = new ApiClient("https://api.example.test");
    stubFetchJson({ redirects: [
      { node_id: "old", target_id: "intermediate", resolved_id: "live", title: "Retired" },
      { node_id: "gone", resolved_id: null },
    ] });
    expect((await client.getProjectTree("project-1")).redirects).toEqual([
      { node_id: "old", resolved_id: "live", title: "Retired" },
      { node_id: "gone", resolved_id: null },
    ]);
  });

  it("falls back to an empty tree when a project tree response is malformed", async () => {
    stubFetchJson({ nodes: [{ id: "incomplete-node" }] });
    const client = new ApiClient("https://api.example.test");
    await expect(client.getProjectTree("project-1")).resolves.toMatchObject({
      nodes: [],
      gates: [],
      stats: { total: 0 },
    });
  });

  it("sends each tree reorganization and accepts the server's response shape", async () => {
    const client = new ApiClient("https://api.example.test");
    const sent = () => JSON.parse(String(vi.mocked(fetch).mock.calls[0]![1]?.body));

    stubFetchJson({ action: "move", node_id: "src", target_id: "dst", issue_id: null });
    await expect(client.reorganizeProjectTree("p", { action: "move", nodeId: "src", targetId: "dst" }))
      .resolves.toEqual({ action: "move", node_id: "src", target_id: "dst", issue_id: null });
    expect(String(vi.mocked(fetch).mock.calls[0]![0])).toBe("https://api.example.test/api/projects/p/tree/reorganize");
    expect(sent()).toEqual({ action: "move", node_id: "src", target_id: "dst", relation_type: "SUBSET" });

    // Merging a linked node returns the retained source issue (DEMO1-2869,
    // TestPropositionReorganizeMergePreservesHistory); an unlinked one returns null.
    stubFetchJson({ action: "merge", node_id: "src", target_id: "dst", issue_id: "issue-1" });
    await expect(client.reorganizeProjectTree("p", { action: "merge", nodeId: "src", targetId: "dst" }))
      .resolves.toEqual({ action: "merge", node_id: "src", target_id: "dst", issue_id: "issue-1" });
    expect(sent()).toEqual({ action: "merge", node_id: "src", target_id: "dst" });
    stubFetchJson({ action: "merge", node_id: "src", target_id: "dst", issue_id: null });
    await expect(client.reorganizeProjectTree("p", { action: "merge", nodeId: "src", targetId: "dst" }))
      .resolves.toMatchObject({ issue_id: null });

    stubFetchJson({ action: "demote", node_id: "src", target_id: "dst", issue_id: "issue-2", extra: true });
    await expect(client.reorganizeProjectTree("p", { action: "demote", nodeId: "src", targetId: "dst" }))
      .resolves.toEqual({ action: "demote", node_id: "src", target_id: "dst", issue_id: "issue-2" });
    expect(sent()).toEqual({ action: "demote", node_id: "src", target_id: "dst" });
  });

  it.each([
    ["merge", {}],
    ["merge", { action: "move", node_id: "src", target_id: "dst", issue_id: null }],
    ["merge", { action: "merge", node_id: "other", target_id: "dst", issue_id: null }],
    ["merge", { action: "merge", node_id: "src", target_id: "elsewhere", issue_id: null }],
    ["merge", { action: "explode", node_id: "src", target_id: "dst" }],
    ["merge", { action: "merge", node_id: 7, target_id: "dst" }],
    ["merge", { action: "merge", node_id: "src", target_id: "dst", issue_id: "" }],
    ["move", { action: "move", node_id: "src", target_id: "dst", issue_id: "unexpected" }],
    ["demote", { action: "demote", node_id: "src", target_id: "dst", issue_id: null }],
    ["demote", { action: "demote", node_id: "src", target_id: "dst" }],
  ] as const)("rejects a drifted %s response %o", async (action, body) => {
    stubFetchJson(body);
    const client = new ApiClient("https://api.example.test");
    await expect(client.reorganizeProjectTree("p", { action, nodeId: "src", targetId: "dst" }))
      .rejects.toThrow("Invalid tree reorganization");
  });

  it.each([{}, { summary: false }, { summary: "", id: "other" }])("rejects invalid node summary saves %o", async (fields) => {
    stubFetchJson({ workspace_id: "ws", project_id: "p", id: "node", updated_at: "2026-12-01", ...fields });
    const client = new ApiClient("https://api.example.test");
    await expect(client.updatePropositionSummary("ws", "p", "node", "", "old")).rejects.toThrow("Invalid saved node summary");
  });

  it("keeps proposition nodes readable when their issue binding is omitted or malformed", async () => {
    const node = {
      workspace_id: "ws-1",
      project_id: "project-1",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      status: "running",
      relation_type: "AND",
      title: "Check the proof",
    };
    const issueId = "ace67875-fa4e-4ad7-a9ef-d0a7efd21c38";
    stubFetchJson({ redirects: [{ node_id: "legacy", resolved_id: false }], nodes: [
      { ...node, id: "legacy" },
      { ...node, id: "malformed", issue_id: false },
      { ...node, id: "linked", issue_id: issueId },
    ] });
    const client = new ApiClient("https://api.example.test");
    const { nodes, redirects } = await client.getProjectTree("project-1");
    expect(redirects).toBeUndefined();
    expect(nodes.map(({ id, issue_id }) => [id, issue_id])).toEqual([
      ["legacy", undefined],
      ["malformed", undefined],
      ["linked", issueId],
    ]);
  });

  describe("GitHub repository import", () => {
    it("falls back safely when installation or repository responses are malformed", async () => {
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listGitHubInstallations("ws-1")).resolves.toEqual({
        installations: [],
        configured: false,
        repository_browse_configured: false,
        can_manage: false,
      });

      stubFetchJson({ repositories: [{ id: "wrong-type" }] });
      await expect(
        client.listGitHubInstallationRepositories("ws-1", "installation-1"),
      ).resolves.toEqual({
        repositories: [],
        total_count: 0,
        next_page: null,
      });
    });

    it("adds the allowlisted repository return target to the connect request", async () => {
      stubFetchJson({
        configured: true,
        url: "https://github.com/apps/multica/installations/new",
      });
      const client = new ApiClient("https://api.example.test");

      await client.getGitHubConnectURL("ws-1", "repositories");

      const fetchMock = vi.mocked(fetch);
      expect(fetchMock).toHaveBeenCalledWith(
        "https://api.example.test/api/workspaces/ws-1/github/connect?return_to=repositories",
        expect.any(Object),
      );
    });
  });

  describe("listTimelinePage", () => {
    it("falls back to an empty array when the body is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const { entries } = await client.listTimelinePage("issue-1");
      expect(entries).toEqual([]);
    });

    it("falls back when the body is not an array", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const { entries } = await client.listTimelinePage("issue-1");
      expect(entries).toEqual([]);
    });

    it("accepts a new entry type rather than crashing on enum drift", async () => {
      stubFetchJson([
        {
          type: "future_kind", // not in TS union
          id: "e-1",
          actor_type: "member",
          actor_id: "u-1",
          created_at: "2026-01-01T00:00:00Z",
        },
      ]);
      const client = new ApiClient("https://api.example.test");
      const { entries } = await client.listTimelinePage("issue-1");
      expect(entries).toHaveLength(1);
      expect(entries[0]?.type).toBe("future_kind");
    });

    // Forward-compat: when the server adds a new field to an existing
    // shape, `.loose()` lets it pass through unchanged. Without `.loose()`
    // zod 4 strips it, which would silently break a future TS type that
    // adopts the field — see schemas.ts header comment.
    it("preserves unknown fields the schema didn't list", async () => {
      stubFetchJson([
        {
          type: "comment",
          id: "e-1",
          actor_type: "member",
          actor_id: "u-1",
          created_at: "2026-01-01T00:00:00Z",
          // New server-side field not present in TimelineEntrySchema:
          future_field: { nested: "value" },
        },
      ]);
      const client = new ApiClient("https://api.example.test");
      const { entries } = await client.listTimelinePage("issue-1");
      const entry = entries[0] as unknown as Record<string, unknown>;
      expect(entry.future_field).toEqual({ nested: "value" });
    });

    const entry = {
      type: "comment",
      id: "e-1",
      actor_type: "member",
      actor_id: "u-1",
      created_at: "2026-01-01T00:00:00Z",
    };

    it("always bounds the request and passes the cursor through encoded", async () => {
      const fetchMock = vi.fn(async (_url: string) => Response.json({ entries: [] }));
      vi.stubGlobal("fetch", fetchMock);
      const client = new ApiClient("https://api.example.test");
      await client.listTimelinePage("issue-1");
      await client.listTimelinePage("issue-1", { before: "a+b/c" });
      await client.listTimelinePage("issue-1", { limit: 2000, from: "cur" });
      expect(fetchMock.mock.calls.map(([url]) => url.split("/timeline")[1])).toEqual([
        "?limit=60",
        "?limit=60&before=a%2Bb%2Fc",
        "?limit=2000&from=cur",
      ]);
    });

    it.each([
      ["a cursor with more history", { next_cursor: "c", has_more_before: true }, "c"],
      ["has_more_before=false", { next_cursor: "c", has_more_before: false }, null],
      ["no cursor", { next_cursor: null, has_more_before: true }, null],
      ["neither field", {}, null],
    ])("resolves nextCursor from %s", async (_name, fields, expected) => {
      stubFetchJson({ entries: [entry], ...fields });
      const client = new ApiClient("https://api.example.test");
      const page = await client.listTimelinePage("issue-1");
      expect(page.entries).toHaveLength(1);
      expect(page.nextCursor).toBe(expected);
    });

    it.each([
      ["the reported comment", { first_comment_id: "e-1" }, "e-1"],
      ["null", { first_comment_id: null }, null],
      ["a server without the field", {}, null],
      ["a malformed value", { first_comment_id: 7 }, null],
    ])("resolves firstCommentId from %s", async (_name, fields, expected) => {
      stubFetchJson({ entries: [entry], ...fields });
      const page = await new ApiClient("https://api.example.test").listTimelinePage("issue-1");
      expect(page.entries).toHaveLength(1);
      expect(page.firstCommentId).toBe(expected);
    });

    // An empty continuation would read as "history ends here".
    it("rejects a malformed continuation page instead of ending history", async () => {
      stubFetchJson({ entries: "nope" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listTimelinePage("issue-1", { before: "c" })).rejects.toThrow();
      await expect(client.listTimelinePage("issue-1", { from: "c" })).rejects.toThrow();
    });
  });

  describe("listIssues", () => {
    it("falls back to an empty list when the response is malformed", async () => {
      // `issues` having the wrong type triggers the fallback. An object
      // with only unexpected keys would *succeed* parsing now (every
      // declared field has a default) and just pass the extras through
      // via `.loose()`, so we use a wrong-type payload here instead.
      stubFetchJson({ issues: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listIssues();
      expect(res).toEqual({ issues: [], total: 0 });
    });
  });

  describe("getIssue", () => {
    // Unlike a list, a single issue has no safe-empty shape, and the bare
    // identifier autolink caches this result for 5 minutes. A malformed 2xx
    // must therefore fail the call instead of becoming a truthy issue with an
    // `undefined` id — and it must fail with something OTHER than an
    // ApiError 404, which `issueIdentifierOptions` maps to "no such issue".
    const validIssue = {
      id: "issue-1",
      workspace_id: "ws-1",
      number: 1,
      identifier: "MUL-1",
      title: "Existing",
      description: null,
      status: "todo",
      priority: "none",
      assignee_type: null,
      assignee_id: null,
      creator_type: "member",
      creator_id: "user-1",
      parent_issue_id: null,
      project_id: null,
      position: 0,
      start_date: null,
      due_date: null,
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };

    it("resolves a well-formed issue, defaulting the fields older servers omit", async () => {
      stubFetchJson({ ...validIssue, unknown_field: "kept" });
      const client = new ApiClient("https://api.example.test");
      const issue = await client.getIssue("MUL-1");
      expect(issue.id).toBe("issue-1");
      expect(issue.stage).toBeNull();
      expect(issue.metadata).toEqual({});
      expect(issue.properties).toEqual({});
    });

    it("rejects a 200 body that is not a usable issue (no truthy issue with an undefined id)", async () => {
      stubFetchJson({ not: "an issue" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.toThrow();
    });

    it("rejects a 200 body whose required field drifted type", async () => {
      stubFetchJson({ ...validIssue, number: "1" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.toThrow();
    });

    it("does not disguise a malformed body as a 404", async () => {
      stubFetchJson({ id: "issue-1" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("MUL-1")).rejects.not.toBeInstanceOf(
        ApiError,
      );
    });

    it("still surfaces a real 404 as an ApiError so autolink can resolve to null", async () => {
      stubFetchJson({ error: "issue not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      await expect(client.getIssue("TES-1")).rejects.toMatchObject({
        status: 404,
      });
    });
  });

  describe("createIssue", () => {
    // The create modal decides whether to run its label-attach fallback by
    // reading `labels` off the parsed response, and treats a rejection as a
    // failed create (keep the draft, failure toast). So: a valid issue with
    // any labels shape resolves (labels absent → undefined, valid → Label[],
    // malformed → undefined), but a body that isn't a usable issue rejects
    // rather than fabricating a blank "success".
    const validIssue = {
      id: "issue-1",
      workspace_id: "ws-1",
      number: 1,
      identifier: "MUL-1",
      title: "Created",
      description: null,
      status: "todo",
      priority: "none",
      assignee_type: null,
      assignee_id: null,
      creator_type: "member",
      creator_id: "user-1",
      parent_issue_id: null,
      project_id: null,
      position: 0,
      stage: null,
      start_date: null,
      due_date: null,
      metadata: {},
      properties: {},
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };
    const label = {
      id: "label-1",
      workspace_id: "ws-1",
      name: "bug",
      color: "#ef4444",
      created_at: "2025-01-01T00:00:00Z",
      updated_at: "2025-01-01T00:00:00Z",
    };

    it("keeps labels undefined when the backend omits the field (older backend)", async () => {
      stubFetchJson(validIssue, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it("validates a well-formed labels array", async () => {
      stubFetchJson({ ...validIssue, labels: [label] }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.labels?.map((l) => l.id)).toEqual(["label-1"]);
    });

    it("degrades a null labels field to undefined so the client falls back", async () => {
      stubFetchJson({ ...validIssue, labels: null }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      // The issue itself still parses; only the malformed labels degrade.
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it("degrades a labels array of the wrong element shape to undefined", async () => {
      stubFetchJson({ ...validIssue, labels: [{ nope: true }] }, 201);
      const client = new ApiClient("https://api.example.test");
      const issue = await client.createIssue({ title: "Created" });
      expect(issue.id).toBe("issue-1");
      expect(issue.labels).toBeUndefined();
    });

    it("rejects when the whole response body is not a usable issue (no fake success)", async () => {
      stubFetchJson({ not: "an issue" }, 201);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createIssue({ title: "Created" })).rejects.toThrow();
    });

    it("rejects when the created issue has an empty id", async () => {
      stubFetchJson({ ...validIssue, id: "" }, 201);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createIssue({ title: "Created" })).rejects.toThrow();
    });
  });

  describe("comment source-context sub-issues", () => {
    it("uses the dedicated endpoint for agent creation", async () => {
      stubFetchJson({ task_id: "task-1" }, 202);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createCommentSubIssue("comment-1", {
        mode: "agent",
        capture_token: "sha256:digest:issue",
        quick_create: { agent_id: "agent-1", prompt: "new work" },
      })).resolves.toEqual({ task_id: "task-1" });
      expect(fetch).toHaveBeenCalledWith(
        "https://api.example.test/api/comments/comment-1/sub-issues",
        expect.objectContaining({ method: "POST" }),
      );
    });

    it.each([404, 405])("maps server status %s to source_context_server_unsupported", async (status) => {
      stubFetchJson({ error: "not found" }, status);
      const client = new ApiClient("https://api.example.test");
      await expect(client.createCommentSubIssue("comment-1", {
        mode: "agent",
        capture_token: "token",
        quick_create: { agent_id: "agent-1", prompt: "new work" },
      })).rejects.toMatchObject({ body: { code: "source_context_server_unsupported" } });
    });

    it("rejects a malformed source-context retry response", async () => {
      stubFetchJson({ id: 42 }, 202);
      const client = new ApiClient("https://api.example.test");
      await expect(client.retrySourceContextQuickCreate("task-1")).rejects.toThrow(
        "Invalid source-context retry response",
      );
    });
  });

  describe("searchIssues", () => {
    it("falls back to an empty result when the response is malformed", async () => {
      stubFetchJson({ issues: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchIssues({ q: "bug" });
      expect(res).toEqual({ issues: [], total: 0 });
    });
  });

  describe("searchProjects", () => {
    it("falls back to an empty result when the response is malformed", async () => {
      stubFetchJson({ projects: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.searchProjects({ q: "roadmap" });
      expect(res).toEqual({ projects: [], total: 0 });
    });
  });

  describe("listAutopilots", () => {
    const baseAutopilot = {
      id: "ap-1",
      workspace_id: "ws-1",
      title: "Daily triage",
      description: null,
      assignee_id: "agent-1",
      status: "active",
      execution_mode: "run_only",
      issue_title_template: null,
      created_by_type: "member",
      created_by_id: "user-1",
      last_run_at: null,
      created_at: "2026-06-01T00:00:00Z",
      updated_at: "2026-06-01T00:00:00Z",
    };

    it("falls back to an empty list when the response is malformed", async () => {
      stubFetchJson({ autopilots: "not-an-array", total: 1 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res).toEqual({ autopilots: [], total: 0 });
    });

    it("accepts an old-server row without assignee_type or derived fields", async () => {
      // Pre-MUL-2429 servers omit assignee_type; servers older than the
      // list-derived-fields change omit trigger_kinds/next_run_at/
      // last_run_status. Both must parse, not fall back.
      stubFetchJson({ autopilots: [baseAutopilot], total: 1 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res.autopilots).toHaveLength(1);
      expect(res.autopilots[0]?.assignee_type).toBe("agent");
      expect(res.autopilots[0]?.trigger_kinds).toBeUndefined();
      expect(res.autopilots[0]?.last_run_status).toBeUndefined();
    });

    it("passes derived fields through and tolerates enum drift", async () => {
      stubFetchJson({
        autopilots: [
          {
            ...baseAutopilot,
            assignee_type: "squad",
            trigger_kinds: ["schedule", "some_future_kind"],
            next_run_at: "2026-06-13T09:00:00Z",
            last_run_status: "some_future_status",
          },
        ],
        total: 1,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilots();
      expect(res.autopilots[0]?.trigger_kinds).toEqual([
        "schedule",
        "some_future_kind",
      ]);
      expect(res.autopilots[0]?.next_run_at).toBe("2026-06-13T09:00:00Z");
      expect(res.autopilots[0]?.last_run_status).toBe("some_future_status");
    });
  });

  describe("listDingTalkInstallations", () => {
    it("falls back to a safe empty shape when the response is malformed", async () => {
      // `installations` with the wrong type triggers the fallback; the panel
      // must not white-screen on `configured`/`install_supported`.
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res).toEqual({ installations: [], configured: false });
    });

    it("tolerates an old-server row and a missing install_supported flag", async () => {
      stubFetchJson({
        installations: [{ id: "dt-1", status: "active" }],
        configured: true,
        // install_supported omitted (predates the flag) -> undefined, not a crash
        future_field: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations).toHaveLength(1);
      expect(res.configured).toBe(true);
      expect(res.install_supported).toBeUndefined();
      expect(res.installations[0]?.agent_available).toBeUndefined();
    });

    it("preserves the orphaned-Agent marker from a new server", async () => {
      stubFetchJson({
        installations: [
          { id: "dt-orphan", status: "active", agent_available: false },
        ],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.agent_available).toBe(false);
    });

    it("parses linked DingTalk identities from a new-server row", async () => {
      stubFetchJson({
        installations: [
          {
            id: "dt-1",
            status: "active",
            bound_dingtalk_user_ids: ["staff-1001"],
          },
        ],
        configured: true,
        install_supported: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.bound_dingtalk_user_ids).toEqual(["staff-1001"]);
    });

    it("defaults missing or malformed linked identities to an empty list", async () => {
      stubFetchJson({
        installations: [
          { id: "dt-old", status: "active" },
          {
            id: "dt-broken",
            status: "active",
            bound_dingtalk_user_ids: "staff-1001",
          },
        ],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkInstallations("ws-1");
      expect(res.installations[0]?.bound_dingtalk_user_ids).toEqual([]);
      expect(res.installations[1]?.bound_dingtalk_user_ids).toEqual([]);
    });
  });

  describe("Telegram integration", () => {
    it("falls back to a safe empty installation list when the response is malformed", async () => {
      stubFetchJson({ installations: "not-an-array", configured: true });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listTelegramInstallations("ws-1")).resolves.toEqual({
        installations: [],
        configured: false,
      });
    });

    it("defaults fields omitted by an older server", async () => {
      stubFetchJson({
        installations: [{ id: "tg-1", status: "active" }],
        configured: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listTelegramInstallations("ws-1");
      expect(res.installations[0]).toMatchObject({
        id: "tg-1",
        workspace_id: "",
        agent_id: "",
        bot_id: "",
        bot_username: "",
      });
      expect(res.install_supported).toBeUndefined();
    });

    it("falls back safely when register and redeem responses are malformed", async () => {
      stubFetchJson({ id: 123 });
      const client = new ApiClient("https://api.example.test");
      await expect(
        client.registerTelegramBot("ws-1", "agent-1", { bot_token: "token" }),
      ).resolves.toMatchObject({ id: "", status: "revoked" });

      stubFetchJson({ workspace_id: 123 });
      await expect(client.redeemTelegramBindingToken("bind-token")).resolves.toEqual({
        workspace_id: "",
        installation_id: "",
        telegram_user_id: "",
      });
    });
  });

  describe("listDingTalkGroups", () => {
    it("preserves bot activity metadata for each group relationship", async () => {
      stubFetchJson({
        groups: [
          {
            conversation_id: "cid-platform",
            conversation_title: "Platform",
            bots: [
              {
                installation_id: "inst-1",
                agent_id: "agent-1",
                bot_name: "Release Bot",
                bot_identity_issue: "",
                last_active_at: "2026-08-19T08:00:00Z",
                mention_count: 18,
              },
            ],
          },
        ],
        group_discovery_supported: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkGroups("ws-1");
      expect(res.groups[0]?.bots[0]).toMatchObject({
        last_active_at: "2026-08-19T08:00:00Z",
        mention_count: 18,
      });
    });

    it("uses an agent-scoped endpoint for Agent detail group visibility", async () => {
      stubFetchJson({ groups: [], group_discovery_supported: true });
      const client = new ApiClient("https://api.example.test");
      await client.listAgentDingTalkGroups("agent-1");
      expect(vi.mocked(fetch)).toHaveBeenCalledWith(
        "https://api.example.test/api/agents/agent-1/dingtalk/groups",
        expect.any(Object),
      );
    });

    it("requests one inactive installation page and can forget an observation", async () => {
      stubFetchJson({ groups: [], group_discovery_supported: true });
      const client = new ApiClient("https://api.example.test");
      await client.listDingTalkGroups("ws-1", {
        activity: "inactive",
        installationId: "inst-1",
        offset: 20,
        limit: 10,
      });
      expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
        "https://api.example.test/api/workspaces/ws-1/dingtalk/groups?activity=inactive&installation_id=inst-1&offset=20&limit=10",
        expect.any(Object),
      );

      vi.mocked(fetch).mockResolvedValueOnce(new Response(null, { status: 204 }));
      await client.forgetDingTalkGroup("ws-1", "inst-1", "cid/encoded");
      expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
        "https://api.example.test/api/workspaces/ws-1/dingtalk/installations/inst-1/groups/cid%2Fencoded",
        expect.objectContaining({ method: "DELETE" }),
      );
    });

    it("treats an older backend's missing endpoint as an empty group list", async () => {
      stubFetchJson({ error: "not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("treats an older backend's admin-only group inventory as unsupported for members", async () => {
      stubFetchJson({ error: "forbidden" }, 403);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("does not hide a real group-list server failure", async () => {
      stubFetchJson({ error: "unavailable" }, 503);
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).rejects.toMatchObject({
        status: 503,
      });
    });

    it("falls back to an empty group list when the response is malformed", async () => {
      stubFetchJson({ groups: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      await expect(client.listDingTalkGroups("ws-1")).resolves.toEqual({
        groups: [],
        group_discovery_supported: false,
      });
    });

    it("defaults additive bot identity fields and isolates a malformed bot list", async () => {
      stubFetchJson({
        groups: [
          {
            conversation_id: "cid-platform",
            conversation_title: "Platform",
            bots: [{ installation_id: "inst-1", agent_id: "agent-1" }],
          },
          {
            conversation_id: "cid-old-server",
            bots: "not-an-array",
          },
        ],
        group_discovery_supported: true,
        future_field: true,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listDingTalkGroups("ws-1");
      expect(res.group_discovery_supported).toBe(true);
      expect(res.groups).toEqual([
        {
          conversation_id: "cid-platform",
          conversation_title: "Platform",
          bots: [
            {
              installation_id: "inst-1",
              agent_id: "agent-1",
              bot_name: "",
              bot_identity_issue: "",
            },
          ],
        },
        {
          conversation_id: "cid-old-server",
          conversation_title: "",
          bots: [],
        },
      ]);
    });
  });

  describe("getConfig", () => {
    it("drops malformed daemon setup URLs instead of throwing", async () => {
      stubFetchJson({
        cdn_domain: "cdn.example.com",
        allow_signup: true,
        daemon_server_url: { wrong: "shape" },
        daemon_app_url: 123,
        workspace_creation_disabled: false,
        feature_flags: { composio_mcp_apps: true },
      });
      const client = new ApiClient("https://api.example.test");
      const config = await client.getConfig();
      expect(config.cdn_domain).toBe("cdn.example.com");
      expect(config.allow_signup).toBe(true);
      expect(config.daemon_server_url).toBeUndefined();
      expect(config.daemon_app_url).toBeUndefined();
      expect(config.feature_flags?.composio_mcp_apps).toBe(true);
    });
  });

  describe("listGroupedIssues", () => {
    it("falls back to empty groups when the response is malformed", async () => {
      stubFetchJson({ groups: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listGroupedIssues({ group_by: "assignee" });
      expect(res).toEqual({ groups: [] });
    });
  });

  describe("listComments", () => {
    it("returns [] when the response is not an array", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const comments = await client.listComments("issue-1");
      expect(comments).toEqual([]);
    });
  });

  describe("previewCommentTriggers", () => {
    it("marks a malformed response unavailable instead of reporting no agents", async () => {
      stubFetchJson({ agents: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const preview = await client.previewCommentTriggers("issue-1", "hello");
      expect(preview).toEqual({ agents: [], unavailable: true });
    });
  });

  describe("listIssueSubscribers", () => {
    it("returns [] when the response is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const subs = await client.listIssueSubscribers("issue-1");
      expect(subs).toEqual([]);
    });
  });

  describe("listChildIssues", () => {
    it("returns { issues: [] } when the issues field is missing", async () => {
      stubFetchJson({});
      const client = new ApiClient("https://api.example.test");
      const res = await client.listChildIssues("issue-1");
      expect(res).toEqual({ issues: [] });
    });
  });

  describe("getChildIssueProgress", () => {
    it("validates the response before query selectors iterate it", async () => {
      stubFetchJson({ progress: "invalid" });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getChildIssueProgress()).resolves.toEqual({
        progress: [],
      });
    });
  });

  describe("listAutopilotDeliveries", () => {
    it("falls back to an empty list when the body is null", async () => {
      stubFetchJson(null);
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res).toEqual({ deliveries: [], total: 0 });
    });

    it("falls back to an empty list when `deliveries` is not an array", async () => {
      stubFetchJson({ deliveries: "not-an-array", total: 0 });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res).toEqual({ deliveries: [], total: 0 });
    });

    it("accepts an unknown future status value rather than dropping the row", async () => {
      // Server-side enum drift (e.g. new `quarantined` state). The list
      // must still surface the row; downstream UI code's `default` arm
      // handles unknown values with a generic visual.
      stubFetchJson({
        deliveries: [
          {
            id: "d-1",
            workspace_id: "ws-1",
            autopilot_id: "ap-1",
            trigger_id: "t-1",
            provider: "github",
            event: "pull_request.opened",
            dedupe_key: "abc",
            dedupe_source: "x-github-delivery",
            signature_status: "valid",
            status: "quarantined",
            attempt_count: 1,
            content_type: "application/json",
            response_status: 200,
            autopilot_run_id: null,
            replayed_from_delivery_id: null,
            error: null,
            received_at: "2026-01-01T00:00:00Z",
            last_attempt_at: "2026-01-01T00:00:00Z",
            created_at: "2026-01-01T00:00:00Z",
          },
        ],
        total: 1,
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.listAutopilotDeliveries("ap-1");
      expect(res.deliveries).toHaveLength(1);
      expect(res.deliveries[0]?.status).toBe("quarantined");
      expect(res.deliveries[0]?.dispatch_attempts).toBe(0);
      expect(res.deliveries[0]?.available_at).toBe("");
    });
  });

  describe("getAutopilotDelivery", () => {
    it("falls back to a placeholder carrying the requested id", async () => {
      stubFetchJson({ wrong: "shape" });
      const client = new ApiClient("https://api.example.test");
      const detail = await client.getAutopilotDelivery("ap-1", "d-1");
      expect(detail.id).toBe("d-1");
      expect(detail.autopilot_id).toBe("ap-1");
    });
  });

  describe("listAgentBuilderSessions", () => {
    it("falls back to no drafts when the response is malformed", async () => {
      stubFetchJson({ unexpected: "shape" });
      const client = new ApiClient("https://api.example.test");
      expect(await client.listAgentBuilderSessions()).toEqual([]);
    });

    // Losing the whole row would lose the conversation. A draft missing its
    // runtime degrades to "let the user pick one" instead.
    it("keeps a draft whose runtime the server omitted", async () => {
      stubFetchJson({
        sessions: [{ session_id: "s-1", title: "Create an agent" }],
      });
      const client = new ApiClient("https://api.example.test");
      const sessions = await client.listAgentBuilderSessions();
      expect(sessions).toHaveLength(1);
      expect(sessions[0]?.session_id).toBe("s-1");
      expect(sessions[0]?.runtime_id).toBe("");
    });

    // An installed desktop build can outrun a self-hosted backend. Without this
    // the Agents page would error instead of simply offering no drafts.
    it("treats a 404 from an older backend as no drafts", async () => {
      stubFetchJson({ error: "not found" }, 404);
      const client = new ApiClient("https://api.example.test");
      expect(await client.listAgentBuilderSessions()).toEqual([]);
    });
  });

  describe("cronPreview", () => {
    it("returns the parsed next runs", async () => {
      stubFetchJson({
        next_runs: ["2026-07-14T01:00:00Z", "2026-07-14T03:00:00Z"],
      });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({
        expr: "0 9-21/2 * * *",
        tz: "Asia/Shanghai",
      });
      expect(res).toEqual({
        next_runs: ["2026-07-14T01:00:00Z", "2026-07-14T03:00:00Z"],
      });
    });

    it("URL-encodes the expression and timezone", async () => {
      stubFetchJson({ next_runs: [] });
      const client = new ApiClient("https://api.example.test");
      await client.cronPreview({ expr: "0 9-21/2 * * 2-4", tz: "Asia/Shanghai" });
      const url = String(vi.mocked(fetch).mock.calls[0]?.[0]);
      expect(url).toContain("/api/autopilots/cron-preview?");
      expect(url).toContain("expr=0+9-21%2F2+*+*+2-4");
      expect(url).toContain("tz=Asia%2FShanghai");
    });

    it("returns an empty list verbatim when the expression never fires", async () => {
      stubFetchJson({ next_runs: [] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 0 30 2 *", tz: "UTC" });
      expect(res).toEqual({ next_runs: [] });
    });

    it("falls back to null when the response is malformed", async () => {
      // null, not [] — the caller must be able to tell "unreadable response"
      // apart from "this expression never fires".
      stubFetchJson({ next_runs: "not-an-array" });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 9 * * *", tz: "UTC" });
      expect(res).toEqual({ next_runs: null });
    });

    it("falls back to null when the field is missing entirely", async () => {
      stubFetchJson({ runs: ["2026-07-14T01:00:00Z"] });
      const client = new ApiClient("https://api.example.test");
      const res = await client.cronPreview({ expr: "0 9 * * *", tz: "UTC" });
      expect(res).toEqual({ next_runs: null });
    });
  });

  describe("cloud billing", () => {
    it("falls back to an empty balance when the response is malformed", async () => {
      stubFetchJson({ balance_micro: "not-a-number" });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getCloudBillingBalance()).resolves.toEqual({
        owner_id: "",
        balance_micro: 0,
        balance_credit: 0,
        updated_at: "",
      });
    });

    it("falls back to an empty transactions page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingTransactions()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to an empty batches page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingBatches()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to an empty top-ups page when items are malformed", async () => {
      stubFetchJson({ items: "not-an-array", total: 1, page: 1, page_size: 20 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingTopups()).resolves.toEqual({
        items: [],
        total: 0,
        page: 1,
        page_size: 20,
      });
    });

    it("falls back to no price tiers when the response is not an array", async () => {
      stubFetchJson({ tiers: [] });
      const client = new ApiClient("https://api.example.test");

      await expect(client.listCloudBillingPriceTiers()).resolves.toEqual([]);
    });

    it("falls back to an empty checkout session when the response is malformed", async () => {
      stubFetchJson({ order_id: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createCloudBillingCheckoutSession({ tier_id: "starter" }),
      ).resolves.toEqual({
        order_id: "",
        session_id: "",
        url: "",
      });
    });

    it("falls back to a pending checkout status when the response is malformed", async () => {
      stubFetchJson({ status: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.getCloudBillingCheckoutSession("cs_test")).resolves.toEqual({
        order_id: "",
        status: "pending",
        amount_cents: 0,
        credits: 0,
        bonus_credits: 0,
        currency: "usd",
        tier_id: "",
      });
    });

    it("falls back to an empty portal URL when the response is malformed", async () => {
      stubFetchJson({ url: 123 });
      const client = new ApiClient("https://api.example.test");

      await expect(client.createCloudBillingPortalSession()).resolves.toEqual({
        url: "",
      });
    });

    it("sends the Checkout idempotency key in the header and body", async () => {
      stubFetchJson(
        {
          request_id: "request-1",
          session_id: "cs_test_1",
          url: "https://checkout.stripe.com/test-session",
        },
        201,
      );
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createWorkspaceSubscriptionCheckout({
          interval: "year",
          idempotencyKey: "checkout-intent-1",
        }),
      ).resolves.toEqual({
        requestId: "request-1",
        sessionId: "cs_test_1",
        url: "https://checkout.stripe.com/test-session",
      });

      const fetchMock = vi.mocked(fetch);
      const init = fetchMock.mock.calls[0]?.[1] as RequestInit & {
        headers: Record<string, string>;
      };
      expect(init.headers["Idempotency-Key"]).toBe("checkout-intent-1");
      expect(JSON.parse(String(init.body))).toEqual({
        interval: "year",
        idempotency_key: "checkout-intent-1",
      });
    });

    it("rejects unreadable or non-HTTPS Stripe URLs at the schema boundary", async () => {
      stubFetchJson(
        {
          request_id: "request-1",
          session_id: "cs_test_1",
          url: "javascript:alert(1)",
        },
        201,
      );
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.createWorkspaceSubscriptionCheckout({
          interval: "month",
          idempotencyKey: "checkout-intent-1",
        }),
      ).resolves.toBeNull();

      stubFetchJson({ url: 123 });
      await expect(
        client.createWorkspaceSubscriptionPortal("portal-intent-1"),
      ).resolves.toBeNull();
    });

    it("parses seat reconciliation into camelCase", async () => {
      stubFetchJson({
        workspace_id: "workspace-1",
        action: "restored_high_water",
        version: 8,
      });
      const client = new ApiClient("https://api.example.test");

      await expect(
        client.reconcileWorkspaceSubscriptionSeats(),
      ).resolves.toEqual({
        workspaceId: "workspace-1",
        action: "restored_high_water",
        version: 8,
      });
    });
  });
});

// Direct tests for the helper, decoupled from any specific endpoint —
// guards against an endpoint refactor masking a regression in the helper.
describe("parseWithFallback", () => {
  const opts = { endpoint: "TEST /unit" };

  it("returns parsed data on success", () => {
    const schema = z.object({ id: z.string() });
    const out = parseWithFallback({ id: "x" }, schema, { id: "fallback" }, opts);
    expect(out).toEqual({ id: "x" });
  });

  it("returns the fallback when validation fails", () => {
    const schema = z.object({ id: z.string() });
    const fallback = { id: "fallback" };
    const out = parseWithFallback({ id: 123 }, schema, fallback, opts);
    expect(out).toBe(fallback);
  });

  it("returns the fallback when data is null", () => {
    const schema = z.object({ id: z.string() });
    const fallback = { id: "fallback" };
    const out = parseWithFallback(null, schema, fallback, opts);
    expect(out).toBe(fallback);
  });
});

// Workspace subscription reads carry a specific hazard the wallet schemas do
// not: the fallback for a paid workspace must never be a shape that reads as
// Free. An older cloud, a 503, or a renamed field has to surface as "unknown"
// so the UI shows "unavailable" instead of quietly downgrading a paying team.
describe("workspace subscription contract", () => {
  const entitlement = {
    workspace_id: "11111111-1111-1111-1111-111111111111",
    plan: "pro",
    status: "active",
    seats: 3,
    limits: {
      issue_count: { mode: "unlimited" },
      autopilot_runs: { mode: "unlimited" },
    },
    current_period_end: "2026-09-01T00:00:00Z",
    snapshot_expires_at: null,
    version: 7,
  };

  it("maps limited issue usage and accepts a no-content unlimited response", async () => {
    stubFetchJson({
      used: 11,
      limit: 17,
    });
    const client = new ApiClient("https://api.example.test");

    await expect(client.getIssueLimitUsage()).resolves.toEqual({
      used: 11,
      limit: 17,
    });

    stubFetchJson({ used: 11 });
    await expect(client.getIssueLimitUsage()).resolves.toBeNull();

    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response(null, { status: 204 })),
    );
    await expect(client.getIssueLimitUsage()).resolves.toBeNull();
  });

  it("maps a full summary to camelCase without inventing values", async () => {
    stubFetchJson({
      entitlement,
      billing_interval: "year",
      human_members: 3,
      seat_capacity: {
        purchased: 5,
        used: 3,
        reserved: 2,
        available: 0,
        overcommitted: false,
        version: 11,
        pending_quantity: 3,
        active_purchase: {
          request_id: "22222222-2222-2222-2222-222222222222",
          target_seats: 7,
          status: "processing",
        },
      },
      cancel_at_period_end: true,
      grace_until: "2026-09-08T00:00:00Z",
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary).not.toBeNull();
    expect(summary?.entitlement.plan).toBe("pro");
    expect(summary?.entitlement.version).toBe(7);
    expect(summary?.billingInterval).toBe("year");
    expect(summary?.humanMembers).toBe(3);
    expect(summary?.seatCapacity?.purchased).toBe(5);
    expect(summary?.seatCapacity?.pendingQuantity).toBe(3);
    expect(summary?.seatCapacity?.used).toBe(3);
    expect(summary?.seatCapacity?.reserved).toBe(2);
    expect(summary?.seatCapacity?.available).toBe(0);
    expect(summary?.seatCapacity?.version).toBe(11);
    expect(summary?.seatCapacity?.activePurchase).toEqual({
      requestId: "22222222-2222-2222-2222-222222222222",
      targetSeats: 7,
      status: "processing",
      expiresAt: null,
    });
    expect(summary?.cancelAtPeriodEnd).toBe(true);
    expect(summary?.graceUntil).toBe("2026-09-08T00:00:00Z");
    expect(summary?.hasStripeCustomer).toBe(true);
    expect(summary?.availableActions).toEqual({
      checkout: false,
      portal: true,
      purchaseSeats: false,
    });
  });

  it("represents canceled subscriptions without current seat capacity", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, plan: "free", status: "canceled" },
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: true,
        portal: true,
        purchase_seats: false,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.entitlement.plan).toBe("free");
    expect(summary?.entitlement.status).toBe("canceled");
    expect(summary?.humanMembers).toBe(3);
    expect(summary?.seatCapacity).toBeNull();
    expect(summary?.hasStripeCustomer).toBe(true);
  });

  it("preserves unknown plans and statuses instead of coercing them", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, plan: "business", status: "paused" },
      billing_interval: null,
      human_members: 9,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: false,
      available_actions: {
        checkout: false,
        portal: false,
        purchase_seats: false,
      },
    });
    const client = new ApiClient("https://api.example.test");
    const summary = await client.getWorkspaceSubscriptionSummary();

    expect(summary?.entitlement.plan).toBe("business");
    expect(summary?.entitlement.status).toBe("paused");
  });

  it("returns null — never a Free-looking shape — for a malformed summary", async () => {
    stubFetchJson({ entitlement: { plan: "pro" }, human_members: "many" });
    const client = new ApiClient("https://api.example.test");
    expect(await client.getWorkspaceSubscriptionSummary()).toBeNull();
  });

  it("throws ApiError for a non-2xx summary so the caller reports unavailable", async () => {
    // An older cloud without the route, a 403, or a 503 never reaches schema
    // parsing: fetch rejects first and a React Query caller sees isError. What
    // matters for both paths is the same — no snapshot is produced, so nothing
    // can be mistaken for a Free workspace.
    for (const status of [404, 503]) {
      stubFetchJson({ error: "unavailable" }, status);
      const client = new ApiClient("https://api.example.test");
      await expect(client.getWorkspaceSubscriptionSummary()).rejects.toThrow();
    }
  });

  it("returns null for a 2xx body that does not match the contract", async () => {
    // The other half of the contract: a response that arrives successfully but
    // does not conform degrades to null rather than throwing into React.
    stubFetchJson({ unexpected: "shape" });
    const client = new ApiClient("https://api.example.test");
    expect(await client.getWorkspaceSubscriptionSummary()).toBeNull();
  });

  it("accepts additive cloud fields on summary and prices", async () => {
    stubFetchJson({
      entitlement: { ...entitlement, trial_ends_at: "2026-10-01T00:00:00Z" },
      billing_interval: "month",
      human_members: 3,
      seat_capacity: null,
      cancel_at_period_end: false,
      grace_until: null,
      has_stripe_customer: true,
      available_actions: {
        checkout: false,
        portal: true,
        purchase_seats: false,
      },
      future_field: { nested: true },
    });
    const client = new ApiClient("https://api.example.test");
    expect(
      (await client.getWorkspaceSubscriptionSummary())?.entitlement.plan,
    ).toBe("pro");
  });

  it("maps validated prices and rejects a non-positive amount", async () => {
    stubFetchJson({
      month: { currency: "usd", unit_amount: 2000, interval: "month", interval_count: 1 },
      year: { currency: "usd", unit_amount: 20000, interval: "year", interval_count: 1 },
    });
    const client = new ApiClient("https://api.example.test");
    const prices = await client.getWorkspaceSubscriptionPrices();
    expect(prices?.month.unitAmount).toBe(2000);
    expect(prices?.year.interval).toBe("year");

    // A zero or missing amount must not be rendered next to a purchase button.
    stubFetchJson({
      month: { currency: "usd", unit_amount: 0, interval: "month", interval_count: 1 },
      year: { currency: "usd", unit_amount: 20000, interval: "year", interval_count: 1 },
    });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("rejects a prices response whose interval does not match its slot", async () => {
    const client = new ApiClient("https://api.example.test");

    // An interval outside the contract.
    stubFetchJson({
      month: { currency: "usd", unit_amount: 2000, interval: "month", interval_count: 1 },
      year: { currency: "usd", unit_amount: 20000, interval: "week", interval_count: 1 },
    });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();

    // Valid intervals in the wrong slots. Accepting this would let the UI quote
    // a yearly amount as the monthly price.
    stubFetchJson({
      month: { currency: "usd", unit_amount: 20000, interval: "year", interval_count: 1 },
      year: { currency: "usd", unit_amount: 2000, interval: "month", interval_count: 1 },
    });
    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("rejects a prices response whose interval count is not one", async () => {
    stubFetchJson({
      month: { currency: "usd", unit_amount: 2000, interval: "month", interval_count: 3 },
      year: { currency: "usd", unit_amount: 20000, interval: "year", interval_count: 1 },
    });
    const client = new ApiClient("https://api.example.test");

    expect(await client.getWorkspaceSubscriptionPrices()).toBeNull();
  });

  it("maps seat purchase previews and confirmations without trusting client totals", async () => {
    stubFetchJson({
      current_seats: 5,
      additional_seats: 2,
      resulting_seats: 7,
      purchase_version: 9,
      currency: "usd",
      proration_amount: 425,
      next_invoice_amount: 14000,
      quoted_at: "2026-08-21T06:00:00Z",
    });
    const client = new ApiClient("https://api.example.test");
    await expect(
      client.previewWorkspaceSeatPurchase({ additionalSeats: 2 }),
    ).resolves.toEqual({
      currentSeats: 5,
      additionalSeats: 2,
      resultingSeats: 7,
      purchaseVersion: 9,
      currency: "usd",
      prorationAmount: 425,
      nextInvoiceAmount: 14000,
      quotedAt: "2026-08-21T06:00:00Z",
    });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/seats/purchase-preview",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ additional_seats: 2 }),
      }),
    );

    stubFetchJson({
      request_id: "33333333-3333-3333-3333-333333333333",
      current_seats: 5,
      additional_seats: 2,
      resulting_seats: 7,
      currency: "usd",
      proration_amount: 425,
      next_invoice_amount: 14000,
      status: "submitted",
    }, 202);
    await expect(
      client.purchaseWorkspaceSeats({
        additionalSeats: 2,
        expectedCurrentSeats: 5,
        expectedPurchaseVersion: 9,
        acceptedProrationAmount: 425,
        currency: "usd",
        idempotencyKey: "seat-request-1",
      }),
    ).resolves.toMatchObject({ resultingSeats: 7, status: "submitted" });
    expect(vi.mocked(fetch)).toHaveBeenLastCalledWith(
      "https://api.example.test/api/cloud-subscriptions/seats/purchases",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          additional_seats: 2,
          expected_current_seats: 5,
          expected_purchase_version: 9,
          accepted_proration_amount: 425,
          currency: "usd",
          idempotency_key: "seat-request-1",
        }),
        headers: expect.objectContaining({ "Idempotency-Key": "seat-request-1" }),
      }),
    );
  });
});
