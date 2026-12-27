// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { Issue } from "@multica/core/types";
import { buildIssueGraphModel } from "./issue-graph-model";

function issue(
  identifier: string,
  overrides: Partial<Issue> = {},
): Issue {
  const id = overrides.id ?? `00000000-0000-4000-8000-${identifier.slice(-1).padStart(12, "0")}`;
  return {
    id,
    workspace_id: "workspace",
    number: Number(identifier.split("-").at(-1)),
    identifier,
    title: identifier,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "creator",
    parent_issue_id: null,
    project_id: "project",
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("buildIssueGraphModel", () => {
  it("resolves explicit dependencies by identifier and UUID", () => {
    const prerequisite = issue("MUL-1");
    const second = issue("MUL-2");
    const dependent = issue("MUL-3", {
      metadata: {
        depends_on: `${prerequisite.identifier}, ${second.id}, UNKNOWN-99`,
      },
    });

    const model = buildIssueGraphModel([dependent, second, prerequisite]);

    expect(model.edges).toEqual(
      expect.arrayContaining([
        { source: prerequisite.id, target: dependent.id, kind: "explicit" },
        { source: second.id, target: dependent.id, kind: "explicit" },
      ]),
    );
    expect(model.edges).toHaveLength(2);
  });

  it("connects every issue across consecutive sibling stages", () => {
    const parent = issue("MUL-1");
    const stageOneA = issue("MUL-2", { parent_issue_id: parent.id, stage: 1 });
    const stageOneB = issue("MUL-3", { parent_issue_id: parent.id, stage: 1 });
    const stageThree = issue("MUL-4", { parent_issue_id: parent.id, stage: 3 });

    const model = buildIssueGraphModel([
      parent,
      stageOneA,
      stageOneB,
      stageThree,
    ]);
    const stageEdges = model.edges.filter((edge) => edge.kind === "stage");

    expect(stageEdges).toEqual([
      { source: stageOneA.id, target: stageThree.id, kind: "stage" },
      { source: stageOneB.id, target: stageThree.id, kind: "stage" },
    ]);
    expect(model.edges.filter((edge) => edge.kind === "parent")).toHaveLength(3);
  });

  it("keeps hierarchy distinct and gives an explicit edge precedence", () => {
    const parent = issue("MUL-1");
    const child = issue("MUL-2", {
      parent_issue_id: parent.id,
      metadata: { "td.depends_on": parent.identifier },
    });

    const model = buildIssueGraphModel([parent, child]);

    expect(model.edges).toEqual([
      { source: parent.id, target: child.id, kind: "explicit" },
    ]);
  });

  it("isolates cyclic nodes while keeping a downstream issue out of the warning", () => {
    const first = issue("MUL-1");
    const second = issue("MUL-2", {
      metadata: { depends_on: first.identifier },
    });
    first.metadata.depends_on = second.identifier;
    const downstream = issue("MUL-3", {
      metadata: { depends_on: second.identifier },
    });

    const model = buildIssueGraphModel([downstream, second, first]);

    expect(model.cyclicNodeIds).toEqual(new Set([first.id, second.id]));
    expect(model.nodes).toHaveLength(3);
    expect(model.width).toBeGreaterThan(0);
    expect(model.height).toBeGreaterThan(0);
  });

  it("settles deterministically and sizes highly connected issues more prominently", () => {
    const hub = issue("MUL-1");
    const leaves = [2, 3, 4, 5].map((number) =>
      issue(`MUL-${number}`, {
        metadata: { depends_on: hub.identifier },
      }),
    );
    const issues = [leaves[2]!, hub, leaves[0]!, leaves[3]!, leaves[1]!];

    const first = buildIssueGraphModel(issues);
    const second = buildIssueGraphModel(issues);
    const hubNode = first.nodes.find((node) => node.issue.id === hub.id)!;
    const leafNode = first.nodes.find((node) => node.issue.id === leaves[0]!.id)!;

    expect(first.nodes.map(({ issue: nodeIssue, x, y, radius }) => ({
      id: nodeIssue.id,
      x,
      y,
      radius,
    }))).toEqual(second.nodes.map(({ issue: nodeIssue, x, y, radius }) => ({
      id: nodeIssue.id,
      x,
      y,
      radius,
    })));
    expect(hubNode.radius).toBeGreaterThan(leafNode.radius);
    for (const node of first.nodes) {
      expect(node.x).toBeGreaterThanOrEqual(0);
      expect(node.y).toBeGreaterThanOrEqual(0);
      expect(node.x + node.width).toBeLessThanOrEqual(first.width);
      expect(node.y + node.height).toBeLessThanOrEqual(first.height);
    }
  });
});

describe("chronological issue graph", () => {
  it("keeps creation order when a later prerequisite points back to an older dependent", () => {
    const parent = issue("MUL-4", { created_at: "2026-01-01T08:00:00+08:00" });
    const dependent = issue("MUL-2", {
      created_at: "2026-01-02T00:00:00Z",
      parent_issue_id: parent.id,
      stage: 2,
    });
    const prerequisite = issue("MUL-1", {
      created_at: "2026-01-03T00:00:00Z",
      parent_issue_id: parent.id,
      stage: 1,
      metadata: { depends_on: dependent.identifier },
    });
    dependent.metadata.depends_on = prerequisite.identifier;
    const orphan = issue("MUL-3", { created_at: prerequisite.created_at });

    const model = buildIssueGraphModel([orphan, prerequisite, dependent, parent], "chronological");
    const centers = model.nodes.map((node) => node.x + node.radius);
    expect(model.nodes.map((node) => node.issue.id)).toEqual([
      parent.id, dependent.id, prerequisite.id, orphan.id,
    ]);
    expect(centers).toEqual([...new Set(centers)].sort((a, b) => a - b));
    expect(model.edges).toEqual(expect.arrayContaining([
      { source: parent.id, target: dependent.id, kind: "parent" },
      { source: prerequisite.id, target: dependent.id, kind: "explicit" },
      { source: dependent.id, target: prerequisite.id, kind: "explicit" },
    ]));
    expect(model.cyclicNodeIds).toEqual(new Set([prerequisite.id, dependent.id]));
  });

  it("places a child on its parent's row when it is free in the next column", () => {
    const parent = issue("MUL-1");
    const siblings = [2, 3, 4, 5].map((number) =>
      issue(`MUL-${number}`, { parent_issue_id: parent.id, stage: number }),
    );
    const model = buildIssueGraphModel([...siblings, parent], "chronological");
    const [first, , third] = model.nodes;
    expect(first!.y + first!.radius).toBe(third!.y + third!.radius);
    expect(model.edges).toContainEqual({
      source: siblings[0]!.id, target: siblings[1]!.id, kind: "stage",
    });
    expect(buildIssueGraphModel([parent, ...siblings.reverse()], "chronological")).toEqual(model);
  });
});
