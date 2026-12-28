import { beforeEach, expect, it, vi } from "vitest";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { copyText } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { PropositionTreeSchema } from "@multica/core/api/schemas";
import { chatKeys } from "@multica/core/chat/queries";
import { issueKeys } from "@multica/core/issues/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { renderWithI18n } from "../../test/i18n";
import { IssueProjectConversation } from "./project-linked-conversation";
import { resolveTreeNode } from "./tree-node-link";
import { ProjectTreeConversation } from "./project-tree-conversation";

vi.mock("@multica/ui/lib/clipboard", () => ({ copyText: vi.fn() }));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), info: vi.fn(), error: vi.fn() } }));
const api = vi.hoisted(() => {
  const listTimeline = vi.fn();
  return {
  listTimelinePage: vi.fn(),
  listAttachments: vi.fn(), listMembers: vi.fn(), listIssueStatuses: vi.fn(),
  listTasksByIssue: vi.fn(), listTaskMessages: vi.fn(),
  getIssue: vi.fn(), listTimeline, getProjectTree: vi.fn(),
  listProjectMessages: vi.fn(), steerProject: vi.fn(), createComment: vi.fn(),
  };
});
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: (select: (state: unknown) => unknown) => select({ user: { id: "writer" } }) }));
vi.mock("../../compute/compute-activity", () => ({
  ProjectComputeActivity: ({ projectId }: { projectId: string }) => <div>Compute for {projectId}</div>,
}));
vi.mock("../../issues/components/execution-log-section", () => ({
  ExecutionLogSection: ({ issueId }: { issueId: string }) => <div>Runs for {issueId}</div>,
}));
vi.mock("../../issues/components/comment-card", () => ({
  AttachmentList: ({ attachments }: { attachments?: { filename: string }[] }) => <span>{attachments?.[0]?.filename}</span>,
}));
vi.mock("../../issues/components/reply-input", () => ({
  ReplyInput: ({ onSubmit }: { onSubmit: (text: string) => void }) => <button onClick={() => onSubmit("Answer")}>Post reply</button>,
}));
const events = vi.hoisted(() => new Map<string, (payload: unknown) => void>());
vi.mock("@multica/core/api", async (original) => ({ ...await original<typeof import("@multica/core/api")>(), api }));
vi.mock("@multica/core/realtime", () => ({
  useWSEvent: (name: string, fn: (payload: unknown) => void) => events.set(name, fn),
  useWSReconnect: vi.fn(),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: (_type: string, id: string) => id === "writer" ? "Alice" : "Bob" }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    computeJob: (id: string) => `/ws/compute?job=${id}`,
    issueDetail: (id: string) => `/ws/issues/${id}`,
    projectDetail: (id: string) => `/ws/projects/${id}`,
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ getShareableUrl: (path: string) => `https://app.example${path}` }),
  AppLink: (props: React.ComponentProps<"a">) => <a {...props} />,
}));
vi.mock("../../rich-content", () => ({ RichContent: ({ content }: { content: string }) => <p>{content}</p> }));

const project = { id: "p", workspace_id: "ws", mode: "research", manager_issue_id: "manager" } as const;
const scope = { workspace_id: "ws", project_id: "p" };
const time = "2026-12-01T12:00:00Z";
const tree = PropositionTreeSchema.parse({
  nodes: ["a", "b", "unlinked"].map((id) => ({
    ...scope, id, issue_id: id === "unlinked" ? null : "issue-" + id, title: "Node " + id,
    created_at: time, updated_at: time, status: "running", relation_type: "ROOT",
  })),
});
const message = (id: string | null) => ({
  ...scope, id: "msg-" + id, node_id: id, actor_user_id: "writer", created_at: time,
  role: "user", content: "Question for " + (id ?? "main"),
});
let client: QueryClient;
beforeEach(() => {
  vi.resetAllMocks();
  events.clear();
  client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  api.listAttachments.mockResolvedValue([]);
  api.listTasksByIssue.mockResolvedValue([]);
  api.listTaskMessages.mockResolvedValue([]);
  api.listMembers.mockResolvedValue([]);
  api.listIssueStatuses.mockResolvedValue([]);
  api.getProjectTree.mockResolvedValue(tree);
  api.getIssue.mockImplementation(async (id) => ({ ...scope, id, identifier: "R-1", title: "Plan", description: "About " + id }));
  api.listTimelinePage.mockImplementation(async (id) => ({ entries: await api.listTimeline(id), nextCursor: null }));
  api.listTimeline.mockImplementation(async (id) => [
    { type: "activity", id: "status", action: "task_completed", created_at: time, actor_id: "writer", actor_type: "agent" },
    { type: "comment", id: "first", content: "Comment on " + id, created_at: time, actor_id: "writer", actor_type: "member" },
  ]);
  api.listProjectMessages.mockImplementation(async (_ws, _project, nodeId) => [message(nodeId)]);
});

function chat(nodeId: string | null, snapshot = tree) {
  const node = resolveTreeNode(snapshot, "ws", "p", nodeId);
  return (
    <QueryClientProvider client={client}>
      <ProjectTreeConversation wsId="ws" projectId="p" managerIssueId="manager" tree={snapshot}
        node={node} nodeUnavailable={nodeId !== null && !node}
        onBack={vi.fn()} onBranch={vi.fn()} onOpenConsensus={vi.fn()} />
    </QueryClientProvider>
  );
}

function issuePage(id: string, mode: "development" | "research" = "research") {
  return (
    <QueryClientProvider client={client}>
      <IssueProjectConversation wsId="ws" project={{ ...project, mode }} issue={{ ...scope, id, identifier: "R-1" }}
        timeline={[{ type: "comment", id: "preview", actor_type: "agent", actor_id: "reviewer", created_at: time, content: "Preview response" }]} />
    </QueryClientProvider>
  );
}

it("opens and shares the live survivor’s conversation after chained merges", async () => {
  const snapshot = PropositionTreeSchema.parse({
    ...tree,
    redirects: [
      { node_id: "oldest", target_id: "middle", resolved_id: "unlinked" },
      { node_id: "middle", target_id: "unlinked", resolved_id: "unlinked" },
    ],
  });
  renderWithI18n(chat("oldest", snapshot));
  expect(await screen.findByText("Question for unlinked")).toBeVisible();
  expect(api.listProjectMessages).toHaveBeenCalledExactlyOnceWith("ws", "p", "unlinked", expect.any(AbortSignal));
  expect(screen.getByRole("link", { name: "Node unlinked" })).toHaveAttribute("href", "/ws/projects/p?view=tree&node=unlinked");
});

it("keeps stale links out of Main Agent and preserves drafts on return", async () => {
  const { rerender } = renderWithI18n(chat("unlinked"));
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "Draft" } });
  rerender(chat("missing"));
  expect(screen.getByRole("alert")).toHaveTextContent("This node is unavailable");
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(api.listProjectMessages).not.toHaveBeenCalledWith("ws", "p", null, expect.anything());
  rerender(chat("unlinked"));
  expect(screen.getByRole("textbox")).toHaveValue("Draft");
});

it("copies the selected node’s public URL and loads its own conversation without an issue", async () => {
  vi.mocked(copyText).mockResolvedValueOnce(true).mockResolvedValueOnce(false);
  const { rerender } = renderWithI18n(chat("a"));
  const copy = () => screen.getByRole("button", { name: "Copy node link" });
  await userEvent.click(copy());
  expect(copyText).toHaveBeenCalledWith("https://app.example/ws/projects/p?view=tree&node=a");
  expect(toast.success).toHaveBeenCalledWith("Link copied");

  await userEvent.click(screen.getByRole("tab", { name: "Logs" }));
  rerender(chat("unlinked"));
  expect(await screen.findByText("Question for unlinked")).toBeVisible();
  expect(screen.getByRole("tab", { name: "Node conversation" })).toHaveAttribute("aria-selected", "true");
  expect(api.listProjectMessages).toHaveBeenLastCalledWith("ws", "p", "unlinked", expect.any(AbortSignal));
  await userEvent.click(copy());
  expect(copyText).toHaveBeenLastCalledWith("https://app.example/ws/projects/p?view=tree&node=unlinked");
  expect(toast.error).toHaveBeenCalledWith("Could not copy node link");
  expect(toast.success).toHaveBeenCalledTimes(1);
  rerender(chat(null));
  expect(screen.queryByRole("button", { name: "Copy node link" })).toBeNull();
});

it("mirrors the linked issue and its live thread in the selected chat only", async () => {
  const { rerender } = renderWithI18n(chat("a"));
  expect(await screen.findByText("Question for a")).toBeVisible();
  expect(screen.getByRole("link", { name: "Open linked issue" })).toHaveAttribute("href", "/ws/issues/issue-a");
  const log = within(screen.getByRole("log"));
  expect(await log.findByText("Comment on issue-a")).toBeVisible();
  expect(log.getByText("Runs for issue-a")).not.toBeVisible();
  await userEvent.click(log.getByText("R-1 · Plan"));
  expect(log.getByText("Runs for issue-a")).toBeVisible();
  expect(log.queryByText("Compute for p")).toBeNull();
  expect(log.queryByText(/completed/i)).toBeNull();
  expect(screen.getByText("About issue-a")).toBeVisible();
  expect(log.getByRole("link", { name: /R-1/ })).toHaveAttribute("href", "/ws/issues/issue-a#comment-first");
  const reply = { author_type: "member", author_id: "writer", created_at: time, parent_id: "first" };
  act(() => {
    events.get("comment:created")!({ comment: { ...reply, issue_id: "issue-b", id: "other", content: "Sibling reply" } });
    events.get("comment:created")!({ comment: { ...reply, issue_id: "issue-a", id: "reply", content: "Live reply" } });
  });
  expect(await screen.findByText("Live reply")).toBeVisible();
  expect(screen.queryByText("Sibling reply")).toBeNull();
  expect(log.getAllByText("Live reply")).toHaveLength(1);
  act(() => events.get("comment:updated")!({ comment: { ...reply, issue_id: "issue-a", id: "reply", content: "Corrected" } }));
  expect(await log.findByText("Corrected")).toBeVisible();
  expect(log.queryByText("Live reply")).toBeNull();
  act(() => events.get("comment:deleted")!({ issue_id: "issue-a", comment_id: "first" }));
  await waitFor(() => expect(log.queryByText("Corrected")).toBeNull());
  rerender(chat("unlinked"));
  expect(screen.queryByText("Live reply")).toBeNull();
  expect(screen.queryByRole("link", { name: "Open linked issue" })).toBeNull();
  expect(screen.getByRole("link", { name: "Node unlinked" })).toHaveAttribute("href", "/ws/projects/p?view=tree&node=unlinked");
  rerender(chat(null));
  expect(await within(screen.getByRole("log")).findByText("Comment on manager")).toBeVisible();
  await userEvent.click(screen.getByText("R-1 · Plan"));
  expect(screen.getByText("Compute for p")).toBeVisible();
  expect(screen.getByRole("link", { name: "Open manager log" })).toHaveAttribute("href", "/ws/issues/manager");
  expect(api.steerProject).not.toHaveBeenCalled();
});

it.each([
  ["issue-a", "Node conversation", "a", "&node=a"],
  ["manager", "Main Agent", null, ""],
] as const)("opens the shared chat from %s without a second composer", async (issue, label, node, query) => {
  renderWithI18n(issuePage(issue));
  const toggle = await screen.findByRole("button", { name: label });
  expect(screen.getByRole("link", { name: node ? "Go to node conversation · Node a" : "Go to Main Agent conversation" })).toHaveAttribute("href", "/ws/projects/p?view=chat" + query);
  if (!node) expect(screen.queryByRole("link", { name: /in Tree/ })).toBeNull();
  expect(api.listProjectMessages).not.toHaveBeenCalled();
  await userEvent.click(toggle);
  expect(await screen.findByText(message(node).content)).toBeVisible();
  expect(screen.getByText("Alice")).toBeVisible();
  expect(screen.getByText("Preview response").closest("li")).toHaveAttribute("data-message-role", "agent");
  expect(screen.queryByRole("textbox")).toBeNull();
  expect(api.listProjectMessages).toHaveBeenCalledWith("ws", "p", node, expect.any(AbortSignal));
  act(() => client.setQueryData(projectKeys.messages("ws", "p", node), [
    message(node), { ...message(node), id: "answer", role: "agent", content: "New response" },
  ]));
  expect(await screen.findByText("New response")).toBeVisible();
  expect(api.steerProject).not.toHaveBeenCalled();
});

it("does not expose project chat on Development or unlinked issues", async () => {
  const { rerender } = renderWithI18n(issuePage("manager", "development"));
  expect(api.getProjectTree).not.toHaveBeenCalled();
  expect(screen.queryByRole("link")).toBeNull();
  rerender(issuePage("unlinked"));
  await waitFor(() => expect(client.getQueryData(projectKeys.tree("ws", "p"))).toEqual(tree));
  expect(screen.queryByRole("link")).toBeNull();
  expect(api.listProjectMessages).not.toHaveBeenCalled();
});

it.each([
  ["queued", "Node agent queued to reply", "success"],
  ["steered", "Message sent to the active node agent", "success"],
  ["unassigned", "Message saved. No agent received it.", "info"],
] as const)("reports node delivery as %s without referring to the project manager", async (delivery, text, kind) => {
  api.steerProject.mockImplementation(async (_ws, _project, _node, id) =>
    ({ ...message("a"), id, manager_delivery: delivery }));
  renderWithI18n(chat("a"));
  await screen.findByText("Question for a");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "What supports this verdict?" } });
  await userEvent.click(screen.getByRole("button", { name: "Send instruction" }));
  await waitFor(() => expect(toast[kind]).toHaveBeenCalledWith(text));
});

it("sends a Main Agent question once with no issue or sibling write", async () => {
  const question = "What is the current result?";
  api.steerProject.mockImplementation(async (_ws, _project, _node, id) => ({ ...message(null), id, content: question }));
  renderWithI18n(chat(null));
  await screen.findByText("Question for main");
  await screen.findByText("Comment on manager");
  fireEvent.change(screen.getByRole("textbox"), { target: { value: question } });
  await userEvent.click(screen.getByRole("button", { name: "Send instruction" }));
  await waitFor(() => expect(api.steerProject).toHaveBeenCalledTimes(1));
  expect(api.steerProject).toHaveBeenCalledWith("ws", "p", null, expect.any(String), question);
  expect(api.createComment).not.toHaveBeenCalled();
});

it("does not disclose a moved issue or read its timeline", async () => {
  api.getIssue.mockResolvedValue({ ...scope, id: "issue-a", project_id: "moved", title: "Outside project" });
  renderWithI18n(chat("a"));
  expect(await screen.findByRole("alert")).toBeVisible();
  expect(screen.queryByText(/Outside project/)).toBeNull();
  expect(api.listTimeline).not.toHaveBeenCalled();
});

it("keeps failed sends and drafts scoped, reusing the message ID on retry without commenting", async () => {
  let fail!: () => void;
  api.steerProject.mockImplementationOnce(() => new Promise((_, reject) => { fail = () => reject(new Error()); }));
  const { rerender } = renderWithI18n(chat("a"));
  await screen.findByText("Question for a");
  const draft = (value: string) => fireEvent.change(screen.getByRole("textbox"), { target: { value } });
  draft("How does this work?");
  await userEvent.click(screen.getByRole("button", { name: "Send instruction" }));
  expect(await screen.findByText("Sending…")).toBeVisible();
  draft("Follow-up");
  rerender(chat("b"));
  expect(screen.queryByText("How does this work?")).toBeNull();
  expect(screen.getByRole("textbox")).toHaveValue("");
  draft("Sibling draft");
  fail();
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(screen.queryByRole("alert")).toBeNull();
  rerender(chat("a"));
  expect(screen.getByRole("textbox")).toHaveValue("Follow-up");
  expect(api.steerProject).toHaveBeenCalledTimes(1);
  const args = api.steerProject.mock.calls[0]!;
  expect(args).toEqual(["ws", "p", "a", expect.any(String), "How does this work?"]);
  const saved = { ...message("a"), id: args[3], content: args[4] };
  api.steerProject.mockResolvedValueOnce(saved);
  api.listProjectMessages.mockResolvedValueOnce([message("a"), saved]);
  await userEvent.click(within(await screen.findByRole("alert")).getByRole("button", { name: /retry|try again/i }));
  await waitFor(() => expect(client.isMutating()).toBe(0));
  expect(api.steerProject.mock.calls).toEqual([args, args]);
  expect(screen.getAllByText("How does this work?")).toHaveLength(1);
  rerender(chat("b"));
  expect(screen.getByRole("textbox")).toHaveValue("Sibling draft");
  expect(api.createComment).not.toHaveBeenCalled();
});

function inheritedTree() {
  const row = {
    issue_id: "child", node_id: "a", binding: "inherited", identifier: "R-8", title: "Benchmark",
    status: "in_progress", last_activity_at: time, comment_count: 2, run_count: 3,
    last_task_id: "task", last_task_status: "completed", active_task_ids: [],
    active_jobs: [{ id: "job-1234", status: "running", workload: "simulation", progress: { done: 5, total: 10, message: "Fitting" } }],
  };
  const snapshot = PropositionTreeSchema.parse({
    ...tree, issue_activity: [row, { ...row, node_id: "b", issue_id: "other", title: "Other node" }],
  });
  return snapshot;
}

it("names the destination of an inherited conversation in the issue sidebar", async () => {
  api.getProjectTree.mockResolvedValue(inheritedTree());
  renderWithI18n(issuePage("child"));
  const link = await screen.findByRole("link", { name: "Go to node conversation · Node a" });
  expect(link).toHaveAttribute("href", "/ws/projects/p?view=chat&node=a");
  expect(screen.queryByRole("link", { name: "Open chat" })).toBeNull();
});

it("shows work inherited from an issue parent and links back to the same node", async () => {
  const snapshot = inheritedTree();
  api.getProjectTree.mockResolvedValue(snapshot);
  const { rerender } = renderWithI18n(chat("a", snapshot));
  expect(screen.getByText("Benchmark")).toBeVisible();
  expect(screen.getByText(/Runs 3 · completed/)).toBeVisible();
  expect(screen.getByRole("link", { name: /Compute · simulation · running.*50% · Fitting/ })).toHaveAttribute("href", "/ws/compute?job=job-1234");
  expect(screen.queryByText("Other node")).toBeNull();
  expect(screen.getAllByRole("link", { name: "Open linked issue" }).map((link) => link.getAttribute("href"))).toContain("/ws/issues/child");
  await userEvent.click(screen.getByRole("button", { name: "Issue context" }));
  expect(await screen.findByText("Comment on child")).toBeVisible();
  rerender(issuePage("child"));
  expect(await screen.findByRole("link", { name: "Show Node a in Tree" })).toHaveAttribute("href", "/ws/projects/p?view=tree&node=a");
  expect(await screen.findByRole("link", { name: "Go to node conversation · Node a" })).toHaveAttribute("href", "/ws/projects/p?view=chat&node=a");
  expect(api.steerProject).not.toHaveBeenCalled();
});

it.each([["a", "issue-a"], [null, "manager"]] as const)("interleaves the full %s issue history and sends explicit replies only to that issue", async (node, issue) => {
  api.listTimeline.mockResolvedValue(Array.from({ length: 8 }, (_, i) => ({
    id: String(i), type: "comment", actor_type: "agent", actor_id: "writer", content: "Update " + i,
    created_at: new Date(Date.parse(time) + (i - 3.5) * 1000).toISOString(),
  })));
  api.createComment.mockResolvedValue({ id: "posted", content: "Answer", parent_id: "7", created_at: time });
  renderWithI18n(chat(node));
  const log = within(screen.getByRole("log"));
  await log.findByText("Update 7");
  const rows = log.getAllByRole("listitem").map((row) => row.textContent);
  expect(rows).toHaveLength(9);
  expect(rows[0]).toContain("Update 0");
  expect(rows[4]).toContain("Question for " + (node ?? "main"));
  expect(rows[8]).toContain("Update 7");
  expect(api.createComment).not.toHaveBeenCalled();
  await userEvent.click(log.getAllByRole("button", { name: "Reply on issue" }).at(-1)!);
  await userEvent.click(log.getByText("Post reply"));
  expect(await log.findByText("Answer")).toBeVisible();
  expect(api.createComment).toHaveBeenCalledExactlyOnceWith(issue, "Answer", "comment", "7", undefined, undefined);
  expect(api.steerProject).not.toHaveBeenCalled();
});

it("keeps the older thread accessible as new comments arrive, then resets the window on selection", async () => {
  api.listTimeline.mockImplementation(async (id) => Array.from({ length: 70 }, (_, index) => ({
    id: id + "-" + index, type: "comment", actor_type: "agent", actor_id: "writer",
    content: id + " update " + index, created_at: new Date(Date.parse(time) + index * 1000).toISOString(),
  })));
  const { rerender } = renderWithI18n(chat(null));
  const log = within(screen.getByRole("log"));
  expect(await log.findByText("manager update 69")).toBeVisible();
  expect(log.queryByText("manager update 0")).toBeNull();
  await userEvent.click(log.getByRole("button", { name: "Show earlier activity" }));
  expect(log.getByText("manager update 0")).toBeVisible();
  const comment = { id: "new", issue_id: "manager", content: "Live result", author_type: "agent",
    author_id: "writer", created_at: "2026-12-01T12:02:00Z" };
  act(() => {
    events.get("comment:created")!({ comment });
    events.get("comment:created")!({ comment });
  });
  expect(await log.findAllByText("Live result")).toHaveLength(1);
  expect(log.getByText("manager update 0")).toBeVisible();
  rerender(chat("a"));
  expect(await screen.findByText("issue-a update 69")).toBeVisible();
  expect(screen.queryByText("issue-a update 0")).toBeNull();
  expect(screen.queryByText("Live result")).toBeNull();
});

it("keeps chat available during a timeline failure and retries without writing", async () => {
  api.listTimeline.mockRejectedValueOnce(new Error("Offline"));
  renderWithI18n(chat(null));
  const log = within(screen.getByRole("log"));
  const alert = await log.findByRole("alert");
  expect(log.getByText("Question for main")).toBeVisible();
  await userEvent.click(within(alert).getByRole("button", { name: "Retry" }));
  expect(await log.findByText("Comment on manager")).toBeVisible();
  expect(api.createComment).not.toHaveBeenCalled();
  expect(api.steerProject).not.toHaveBeenCalled();
});

it.each([["a", "issue-a"], [null, "manager"]] as const)("renders issue replies as live %s chat messages without a second send", async (node, issue) => {
  const { rerender } = renderWithI18n(chat(node));
  const log = within(screen.getByRole("log"));
  const question = await log.findByText("Comment on " + issue);
  expect(question.closest("li")).toHaveAttribute("data-message-role", "user");
  const comment = {
    id: "answer", issue_id: issue, author_type: "agent", author_id: "reviewer", parent_id: "first",
    created_at: "2026-12-01T12:02:00Z", content: "Reviewed the evidence", attachments: [{ filename: "evidence.pdf" }],
  };
  act(() => {
    events.get("comment:created")!({ comment });
    events.get("comment:created")!({ comment });
  });
  const reply = (await log.findByText(comment.content)).closest("li")!;
  expect(reply).toHaveAttribute("data-message-role", "agent");
  expect(within(reply).getByText("Bob")).toBeVisible();
  expect(within(reply).getByText("evidence.pdf")).toBeVisible();
  expect(within(reply).getByRole("link", { name: "R-1" })).toHaveAttribute("href", "/ws/issues/" + issue + "#comment-answer");
  expect(within(reply).getByRole("button", { name: /copy/i })).toBeVisible();
  expect(log.getAllByText(comment.content)).toHaveLength(1);
  act(() => events.get("comment:updated")!({ comment: { ...comment, content: "Revised finding" } }));
  expect(await log.findByText("Revised finding")).toBeVisible();
  expect(log.queryByText(comment.content)).toBeNull();
  rerender(chat("b"));
  await screen.findByText("Comment on issue-b");
  expect(screen.queryByText("Revised finding")).toBeNull();
  rerender(chat(node));
  expect(await screen.findByText("Revised finding")).toBeVisible();
  act(() => events.get("comment:deleted")!({ issue_id: issue, comment_id: comment.id }));
  await waitFor(() => expect(screen.queryByText("Revised finding")).toBeNull());
  expect(api.steerProject).not.toHaveBeenCalled();
  expect(api.createComment).not.toHaveBeenCalled();
});

it("shows issue-only agent updates immediately and keeps distinct posts with the same text", async () => {
  api.listProjectMessages.mockResolvedValue([]);
  const post = { id: "one", type: "comment", actor_type: "agent", actor_id: "reviewer",
    created_at: time, content: "Still running" };
  api.listTimeline.mockResolvedValue([post, { ...post, id: "two" }]);
  renderWithI18n(chat(null));
  const log = within(screen.getByRole("log"));
  expect(await log.findAllByText("Still running")).toHaveLength(2);
  expect(log.getAllByRole("link", { name: "R-1" }).map((link) => link.getAttribute("href")))
    .toEqual(["/ws/issues/manager#comment-one", "/ws/issues/manager#comment-two"]);
  expect(api.createComment).not.toHaveBeenCalled();
  expect(api.steerProject).not.toHaveBeenCalled();
});

it.each([["a", "issue-a"], [null, "manager"]] as const)("streams native steps only for active runs in %s", async (node, issue) => {
  const id = "02b00000-0000-7000-8000-000000000007";
  const task = { id, issue_id: issue, status: "queued", agent_id: "analyst", created_at: time };
  const { rerender } = renderWithI18n(chat(node));
  await screen.findByText("Comment on " + issue);
  expect(api.listTaskMessages).not.toHaveBeenCalled();
  act(() => client.setQueryData(issueKeys.tasks(issue), [
    task,
    { ...task, id: "02b00000-0000-7000-8000-000000000008", issue_id: "wrong" },
    { ...task, id: "02b00000-0000-7000-8000-000000000009", status: "completed" },
  ]));
  const log = within(screen.getByRole("log"));
  expect(await log.findByText("Queued")).toBeVisible();
  expect(api.listTaskMessages).toHaveBeenCalledExactlyOnceWith(id);
  const command = { task_id: id, seq: 1, type: "tool_use", tool: "bash", input: { command: "ls notes" } };
  act(() => client.setQueryData(chatKeys.taskMessages(id), [command]));
  expect(await log.findByText("Running a command")).toBeVisible();
  expect(log.getByText("ls notes")).toBeVisible();
  act(() => client.setQueryData(chatKeys.taskMessages(id), [
    command, { task_id: id, seq: 2, type: "tool_result", tool: "bash", output: "report.md" },
    { task_id: id, seq: 3, type: "text", content: "Answer in progress" },
  ]));
  const steps = await log.findByRole("button", { name: "1 step" });
  expect(steps).toHaveAttribute("aria-expanded", "true");
  expect(log.getByText(/report.md/)).toBeVisible();
  expect(log.queryByText("Answer in progress")).toBeNull();
  await userEvent.click(steps);
  expect(steps).toHaveAttribute("aria-expanded", "false");
  rerender(chat("b"));
  await screen.findByText("Comment on issue-b");
  expect(screen.queryByText("1 step")).toBeNull();
  rerender(chat(node));
  expect(await screen.findByText("1 step")).toBeVisible();
  act(() => client.setQueryData(issueKeys.tasks(issue), [{ ...task, status: "completed" }]));
  await waitFor(() => expect(screen.queryByText("1 step")).toBeNull());
  expect(screen.queryByText("Typing")).toBeNull();
  expect(api.steerProject).not.toHaveBeenCalled();
});
