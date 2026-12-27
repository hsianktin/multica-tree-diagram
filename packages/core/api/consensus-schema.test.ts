// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { ConsensusEntitySchema, ConsensusRefutationSchema, ConsensusSearchResultsSchema, ProjectConsensusSchema } from "./schemas";

const identity = {
  id: "entity-id",
  workspace_id: "workspace-id",
  project_id: "project-id",
  created_at: "2026-12-09T00:00:00Z",
};
const entity = {
  ...identity,
  entity_type: "LEMMA",
  status: "valid",
  title: "Reusable result",
  updated_at: identity.created_at,
};

describe("Consensus summary updates", () => {
  const client = new ApiClient("https://api.example.test");
  const record = { ...entity, source_node_id: "source", cited_node_ids: ["one", "two"], summary: "before" };
  const requiredFields = ["source_node_id", "cited_node_ids", "summary"] as const;
  const summary = "  [[id:target]]\n";
  const save = () => client.updateConsensusSummary(record.workspace_id, record.project_id, record.id, summary, record.updated_at);
  afterEach(() => vi.unstubAllGlobals());

  it("replaces only the summary and preserves the title, type and Tree provenance", async () => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(record))
      .mockResolvedValueOnce(Response.json({ ...record, summary }));
    vi.stubGlobal("fetch", fetch);
    await expect(save()).resolves.toEqual({ ...record, summary });
    expect(fetch).toHaveBeenLastCalledWith("https://api.example.test/api/projects/project-id/consensus/entity-id", expect.objectContaining({
      method: "PUT",
      body: JSON.stringify({ entity_type: "LEMMA", title: record.title, summary, source_node_id: "source", cited_node_ids: ["one", "two"] }),
    }));
  });

  it.each(requiredFields)("stops before PUT when GET omits %s", async (missing) => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json({ ...record, [missing]: undefined }));
    vi.stubGlobal("fetch", fetch);
    await expect(save()).rejects.toThrow("Invalid consensus entity");
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each(requiredFields)("rejects a PUT acknowledgement missing %s", async (missing) => {
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(record))
      .mockResolvedValueOnce(Response.json({ ...record, summary, [missing]: undefined }));
    vi.stubGlobal("fetch", fetch);
    await expect(save()).rejects.toThrow("Invalid consensus entity");
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("preserves an explicit null source and empty citation list", async () => {
    const current = { ...record, source_node_id: null, cited_node_ids: [], summary: "" };
    const fetch = vi.fn().mockResolvedValueOnce(Response.json(current))
      .mockResolvedValueOnce(Response.json({ ...current, summary }));
    vi.stubGlobal("fetch", fetch);
    await expect(save()).resolves.toEqual({ ...current, summary });
    expect(fetch).toHaveBeenCalledTimes(2);
    expect(fetch).toHaveBeenLastCalledWith(expect.any(String), expect.objectContaining({
      method: "PUT",
      body: JSON.stringify({ entity_type: current.entity_type, title: current.title, summary, source_node_id: null, cited_node_ids: [] }),
    }));
  });

  it("does not write stale, malformed or differently scoped records", async () => {
    for (const response of [{}, { ...record, project_id: "other" }, { ...record, workspace_id: "other" },
      { ...record, id: "other" }, { ...record, updated_at: "changed" }]) {
      const fetch = vi.fn().mockResolvedValueOnce(Response.json(response));
      vi.stubGlobal("fetch", fetch);
      await expect(save()).rejects.toThrow();
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  });

  it("rejects mismatched save acknowledgements", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValueOnce(Response.json(record))
      .mockResolvedValueOnce(Response.json({ ...record, id: "other" })));
    await expect(save()).rejects.toThrow("Invalid consensus entity");
  });
});

describe("project consensus response schemas", () => {
  it("defaults provenance arrays and survives new types or statuses", () => {
    expect(ProjectConsensusSchema.parse({})).toEqual({ entities: [], edges: [] });
    expect(ConsensusEntitySchema.parse({ ...entity, entity_type: "future", status: "future" })).toMatchObject({
      summary: "",
      source_node_id: null,
      cited_node_ids: [],
      entity_type: "future",
      status: "future",
    });
  });

  it("validates refutation results and rejects malformed cascades", () => {
    expect(ConsensusRefutationSchema.parse({ root_assumption_id: "entity-id" })).toEqual({
      root_assumption_id: "entity-id", stale_entity_ids: [], stale_node_ids: [],
    });
    expect(ConsensusRefutationSchema.safeParse({ root_assumption_id: 1 }).success).toBe(false);
    expect(ConsensusRefutationSchema.safeParse({ root_assumption_id: "entity-id", stale_node_ids: [null] }).success).toBe(false);
  });

  it("rejects malformed links, edge endpoints, and similarities", () => {
    expect(ConsensusEntitySchema.safeParse({ ...entity, source_node_id: 1 }).success).toBe(false);
    expect(ConsensusEntitySchema.safeParse({ ...entity, cited_node_ids: [null] }).success).toBe(false);
    expect(ProjectConsensusSchema.safeParse({
      edges: [{ ...identity, edge_type: "DEPENDS_ON", from_entity_id: "from" }],
    }).success).toBe(false);
    expect(ConsensusSearchResultsSchema.safeParse([{ ...entity, similarity: "0.7" }]).success).toBe(false);
  });
});
