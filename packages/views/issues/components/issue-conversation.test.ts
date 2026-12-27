// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ResearchHistoryRow } from "@multica/core/projects/research-history";
import type { TimelineEntry } from "@multica/core/types";
import { buildIssueConversation } from "./issue-conversation";

const at = (minute: number) => new Date(Date.UTC(2026, 0, 1, 0, minute)).toISOString();
const comment = (id: string, minute: number, fields: Partial<TimelineEntry> = {}): TimelineEntry => ({
  type: "comment", id, actor_type: "member", actor_id: "u", content: id, parent_id: null, created_at: at(minute), ...fields,
});
const activity = (id: string, minute: number, action = "status_changed"): TimelineEntry => ({
  type: "activity", id, actor_type: "agent", actor_id: "a", action, created_at: at(minute),
});
const build = (timeline: TimelineEntry[], expanded: string[] = [], firstCommentId?: string) =>
  buildIssueConversation(timeline, { expanded: new Set(expanded), firstCommentId });
const rows = (conversation: ReturnType<typeof build>) => conversation.items.map((item) => `${item.kind}:${item.id}`);

describe("buildIssueConversation", () => {
  it("places a late reply at the end, quoting the exact message it answers", () => {
    const { items, threads } = build([
      comment("a", 0),
      comment("a1", 1, { parent_id: "a" }),
      comment("b", 2),
      comment("a2", 3, { parent_id: "a1" }),
    ]);
    expect(items.map((item) => item.id)).toEqual(["a", "a1", "b", "a2"]);
    expect(items.at(-1)).toMatchObject({ parent: { id: "a1" }, hasReplies: false });
    expect(items[1]).toMatchObject({ hasReplies: true });
    expect(threads.map((thread) => [thread.itemId, thread.replies.length])).toEqual([["a", 2], ["b", 0]]);
  });

  it("shows a reply whose parent is gone as its own thread", () => {
    const { items, threads } = build([comment("orphan", 0, { parent_id: "deleted" })]);
    expect(items).toMatchObject([{ kind: "message", id: "orphan", parent: undefined }]);
    expect(threads).toHaveLength(1);
  });

  it("folds a resolved thread to one row where it starts, and opens it in place", () => {
    const timeline = [
      comment("a", 0, { resolved_at: at(9) }),
      comment("b", 1),
      comment("a1", 2, { parent_id: "a" }),
    ];
    const folded = build(timeline);
    expect(rows(folded)).toEqual(["resolved-thread:a", "message:b"]);
    expect(folded.foldedIn.get("a1")).toBe("a");
    expect(folded.threads[0]).toMatchObject({ itemId: "a", resolved: true });

    const open = build(timeline, ["a"]);
    expect(rows(open)).toEqual(["message:a", "message:b", "message:a1"]);
    expect(open.items[0]).toMatchObject({ collapseRootId: "a" });
    expect(open.items[2]).toMatchObject({ collapseRootId: undefined });
  });

  it("keeps the question and the resolving reply, folding the replies between", () => {
    const timeline = [
      comment("a", 0),
      comment("a1", 1, { parent_id: "a" }),
      comment("a2", 2, { parent_id: "a" }),
      comment("fix", 3, { parent_id: "a", resolved_at: at(9) }),
    ];
    const folded = build(timeline);
    expect(rows(folded)).toEqual(["message:a", "folded-replies:folded-a", "message:fix"]);
    expect(folded.items[1]).toMatchObject({ replies: [{ id: "a1" }, { id: "a2" }] });
    expect(folded.items[2]).toMatchObject({ isResolution: true });
    expect([...folded.foldedIn.keys()]).toEqual(["a1", "a2"]);
    expect(rows(build(timeline, ["a"]))).toEqual(["message:a", "message:a1", "message:a2", "message:fix"]);
  });

  it("leaves out older thread context, but still quotes it", () => {
    const timeline = [comment("old", 0), activity("s", 1), comment("first", 5), comment("r", 6, { parent_id: "old" })];
    const conversation = build(timeline, [], "first");
    expect(rows(conversation)).toEqual(["message:first", "message:r"]);
    expect(conversation.items[1]).toMatchObject({ parent: { id: "old" } });
    expect(conversation.threads.map((thread) => thread.itemId)).toEqual(["first", "r"]);
    // A page start that was deleted since must not hide the conversation.
    expect(rows(build(timeline, [], "deleted"))).toHaveLength(4);
  });

  it("folds a resolved thread whose root is not loaded yet", () => {
    const timeline = [comment("old", 0, { resolved_at: at(9) }), comment("first", 5), comment("r", 6, { parent_id: "old" })];
    expect(rows(build(timeline, [], "first"))).toEqual(["message:first", "resolved-thread:old"]);
  });

  it("renders the merged Research window without exposing buffered issue rows", () => {
    const parent = comment("outside-window", 0);
    const opening = activity("opening", 1);
    const closing = activity("closing", 3);
    const reply = comment("reply", 4, { parent_id: parent.id });
    const research: ResearchHistoryRow = {
      source: "research", key: "research:opening", position: { createdAt: at(2), id: "opening" },
      message: {
        id: "opening", workspace_id: "ws", project_id: "p", node_id: null, source_node_id: null,
        content: "instruction", role: "user", created_at: at(2), tag: "", synced_to_main: false,
      },
    };
    const issueRow = (entry: TimelineEntry): ResearchHistoryRow => ({
      source: "issue", key: `issue:${entry.type}:${entry.id}`,
      position: { createdAt: entry.created_at, id: entry.id }, entry,
    });
    const conversation = buildIssueConversation([parent, opening, closing, reply], {
      expanded: new Set(),
      researchRows: [issueRow(opening), research, issueRow(closing), issueRow(reply)],
    });
    expect(rows(conversation)).toEqual(["activity-group:opening", "research:research:opening", "activity-group:closing", "message:reply"]);
    expect(conversation.items.at(-1)).toMatchObject({ parent });
  });

  it("keeps the linked activity visible when later changes would absorb it", () => {
    const { items } = buildIssueConversation([
      activity("linked", 0), activity("later", 1), activity("latest", 2),
    ], { expanded: new Set(), activityTargetId: "linked" });

    expect(items).toMatchObject([
      { kind: "activity-group", entries: [{ id: "linked" }, { id: "latest", coalesced_count: 2 }] },
    ]);
  });

  it("groups activity between messages and coalesces repeats", () => {
    const { items } = build([
      activity("s1", 0), activity("s2", 1), activity("s3", 10),
      comment("a", 11),
      activity("f1", 12, "task_failed"), activity("f2", 90, "task_failed"),
      activity("q1", 91, "squad_leader_evaluated"), activity("q2", 91, "squad_leader_evaluated"),
    ]);
    const groups = items.flatMap((item) => (item.kind === "activity-group" ? [item.entries] : []));
    expect(groups.map((entries) => entries.map((entry) => [entry.id, entry.coalesced_count ?? 1]))).toEqual([
      [["s2", 2], ["s3", 1]],
      [["f2", 2], ["q1", 1], ["q2", 1]],
    ]);
  });
});
