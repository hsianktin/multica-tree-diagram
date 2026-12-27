// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  CreatePropositionNodeResponseSchema,
  NodeMessageSchema,
  NodeMessagesSchema,
  PropositionConsensusListSchema,
  PropositionFrontUpdatedSchema,
  PropositionNodeSchema,
  PropositionTreeSchema,
} from "./schemas";

const identity = {
  id: "row-id",
  project_id: "project-id",
  workspace_id: "workspace-id",
  created_at: "2026-12-09T00:00:00Z",
};

const node = {
  ...identity,
  updated_at: identity.created_at,
  relation_type: "ROOT",
  status: "pending",
  title: "A proposition",
};

describe("proposition tree response schemas", () => {
  it("keeps shared message attribution and tolerates a missing or malformed author", () => {
    const message = { ...identity, role: "user", content: "Question" };
    expect(NodeMessageSchema.parse({ ...message, actor_user_id: "member" }).actor_user_id).toBe("member");
    expect(NodeMessageSchema.parse({ ...message, actor_user_id: 5 }).actor_user_id).toBeUndefined();
    expect(NodeMessageSchema.parse(message).actor_user_id).toBeUndefined();
  });

  it("keeps work states and drops malformed ones independently", () => {
    const row = {
      node_id: "row-id", issue_id: "i", binding: "direct", identifier: "R-1", title: "Work", status: "blocked",
      last_activity_at: identity.created_at, comment_count: 0, run_count: 1,
    };
    const parse = (work_state: unknown, node_states: unknown) =>
      PropositionTreeSchema.parse({ nodes: [node], issue_activity: [{ ...row, work_state }], node_states });
    const good = parse("blocked", { "row-id": "blocked" });
    expect(good.node_states).toEqual({ "row-id": "blocked" });
    expect(good.issue_activity?.[0]?.work_state).toBe("blocked");
    for (const bad of [undefined, 3, ["blocked"]]) {
      const parsed = parse(bad, bad);
      expect(parsed.nodes).toHaveLength(1);
      expect(parsed.issue_activity).toHaveLength(1);
      expect(parsed.issue_activity?.[0]?.work_state).toBeUndefined();
      expect(parsed.node_states).toBeUndefined();
    }
  });

  it("keeps older trees and drops malformed issue activity independently", () => {
    for (const issue_activity of [undefined, [{ issue_id: 42 }]]) {
      const parsed = PropositionTreeSchema.parse({ nodes: [node], issue_activity });
      expect(parsed.nodes).toHaveLength(1);
      expect(parsed.issue_activity).toBeUndefined();
    }
  });

  it("keeps the tree when a backend omits proof reviews or sends a malformed review", () => {
    expect(PropositionTreeSchema.parse({ nodes: [node] }).proofs).toBeUndefined();
    const proof = { status: "checked", input: { kind: "claim", arguments: [], is_assumed: false,
      refutation: "", delivery: "" }, arguments: [], revision: 1 };
    expect(PropositionTreeSchema.parse({ nodes: [node], proofs: { [node.id]: proof } }).proofs?.[node.id]).toEqual(proof);
    for (const malformed of [{ ...proof, status: 2 }, { ...proof, arguments: [{ is_valid: true, missing: [], conditions: [] }] }]) {
      const parsed = PropositionTreeSchema.parse({ nodes: [node], proofs: { [node.id]: malformed } });
      expect(parsed.nodes).toHaveLength(1);
      expect(parsed.proofs).toBeUndefined();
    }
  });

  it("keeps node issue activity when assignment fields are missing or malformed", () => {
    const activity = {
      node_id: "n", issue_id: "i", binding: "direct", identifier: "R-1", title: "Estimate",
      status: "done", last_activity_at: identity.created_at, comment_count: 0, run_count: 1,
    };
    const tree = PropositionTreeSchema.parse({ issue_activity: [
      { ...activity, assignee_type: "agent", assignee_id: "a" },
      { ...activity, assignee_type: {}, assignee_id: 42 },
      activity,
    ] });
    expect(tree.issue_activity?.map((row) => row.assignee_id)).toEqual(["a", undefined, undefined]);
    expect(tree.issue_activity?.[1]?.assignee_type).toBeUndefined();
  });

  it("preserves stall data and tolerates malformed fields from the server", () => {
    const activity = {
      node_id: "n", issue_id: "i", binding: "direct", identifier: "R-1", title: "Estimate",
      status: "todo", last_activity_at: identity.created_at, comment_count: 0, run_count: 0,
    };
    const tree = PropositionTreeSchema.parse({ issue_activity: [
      { ...activity, stalled: true, stalled_reason: "never_started" },
      { ...activity, stalled: "true", stalled_reason: 42 },
      activity,
    ] });
    expect(tree.issue_activity?.[0]).toMatchObject({ stalled: true, stalled_reason: "never_started" });
    for (const row of tree.issue_activity?.slice(1) ?? []) {
      expect(row.stalled).toBeUndefined();
      expect(row.stalled_reason).toBeUndefined();
    }
  });

  it("defaults optional fields and accepts future statuses", () => {
    expect(PropositionTreeSchema.parse({}).nodes).toEqual([]);
    expect(CreatePropositionNodeResponseSchema.parse({ node }).gate).toBeNull();
    expect(PropositionNodeSchema.parse({ ...node, status: "future" })).toMatchObject({
      status: "future",
      parent_node_id: null,
      progress_done: 0,
      is_active_front: false,
    });
    expect(NodeMessageSchema.parse({ ...identity, role: "user", content: "Steer" })).toMatchObject({
      node_id: null,
      source_node_id: null,
    });
    expect(NodeMessageSchema.parse({
      ...identity,
      role: "user",
      content: "Steer",
      source_node_id: node.id,
      synced_to_main: true,
    })).toMatchObject({ node_id: null, source_node_id: node.id });
  });

  it("rejects malformed tree, node and message responses", () => {
    expect(PropositionTreeSchema.safeParse({ gates: "no" }).success).toBe(false);
    expect(CreatePropositionNodeResponseSchema.safeParse({ node: { ...node, gate_id: true } }).success).toBe(false);
    expect(PropositionNodeSchema.safeParse({ ...node, id: null }).success).toBe(false);
    expect(NodeMessagesSchema.safeParse([{ ...identity, role: "user", content: 42 }]).success).toBe(false);
    expect(NodeMessageSchema.safeParse({ ...identity, role: "user", content: "Steer", source_node_id: 42 }).success).toBe(false);
    expect(PropositionConsensusListSchema.safeParse({
      entities: [{ ...identity, entity_type: "LEMMA", title: "A lemma", status: "valid", cited_node_ids: [42] }],
    }).success).toBe(false);
  });
});

describe("proposition Front schemas", () => {
  it("reads the Front snapshot of GET /tree and tolerates Go's null slices", () => {
    const tree = PropositionTreeSchema.parse({
      nodes: [node],
      front: null,
      front_node_ids: null,
      critical_node_ids: ["critical"],
      stats: { total: 1, live: 1, total_done: 2, total_steps: 5 },
    });
    expect(tree.front).toEqual([]);
    expect(tree.front_node_ids).toEqual([]);
    expect(tree.critical_node_ids).toEqual(["critical"]);
    expect(tree.stats).toMatchObject({ total: 1, live: 1, proved: 0, total_done: 2, total_steps: 5 });
  });

  it("parses a tree.front.updated payload and rejects one without a project", () => {
    const payload = PropositionFrontUpdatedSchema.parse({
      project_id: "project-id",
      front: [{ node_id: "leaf", task_id: "task", run_status: "running", last_active_at: "2026-12-10T00:00:00Z", expires_at: "2026-12-10T00:15:00Z" }],
      front_node_ids: ["leaf"],
      critical_node_ids: [],
      total_done: 1,
      total_steps: 4,
      stats: { total: 3, live: 1 },
    });
    expect(payload.front[0]).toMatchObject({ node_id: "leaf", expires_at: "2026-12-10T00:15:00Z" });
    expect(PropositionFrontUpdatedSchema.safeParse({ front_node_ids: [] }).success).toBe(false);
  });

  it("keeps nodes and run status when agent data is missing or malformed", () => {
    const tree = PropositionTreeSchema.parse({ nodes: [node], live_runs: [{ node_id: node.id, agent_id: 42, run_status: "running" }] });
    expect(tree.live_runs?.[0]?.agent_id).toBeUndefined();
    expect(tree.live_runs?.[0]?.run_status).toBe("running");
    expect(PropositionTreeSchema.parse({ nodes: [node], live_runs: "bad" }).live_runs).toEqual([]);
    expect(PropositionTreeSchema.parse({ nodes: [node] }).nodes).toHaveLength(1);
  });

  it("degrades a malformed Front to empty instead of dropping the tree", () => {
    const tree = PropositionTreeSchema.parse({ nodes: [node], front: "bad", front_node_ids: [42], stats: "bad" });
    expect(tree.nodes).toHaveLength(1);
    expect(tree.front).toEqual([]);
    expect(tree.front_node_ids).toEqual([]);
    expect(tree.stats.total).toBe(0);
  });
});
