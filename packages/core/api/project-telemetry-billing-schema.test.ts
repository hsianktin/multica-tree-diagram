// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const tokens = { input_tokens: 0, output_tokens: 0, cached_input_tokens: 0, inference_tokens: 0 };
const usage = { tokens, wall_ms: 0, queue_key_ms: 0, effective_ms: 0 };
const billing = {
  workspace_id: "ws",
  project_id: "project",
  since: "2026-12-10T00:00:00Z",
  until: "2026-12-11T00:00:00Z",
  health: { occupied_slots: 0, tokens_24h: 0, queue_key_share: null, prefix_cache_hit_rate: null },
  branches: [],
  total: usage,
  unlinked: usage,
};

const client = new ApiClient("https://api.example.test");
const load = () => client.getProjectTelemetryBilling("ws", "project", new AbortController().signal);

afterEach(() => vi.unstubAllGlobals());

describe("project telemetry billing API", () => {
  it("keeps unavailable rates and defaults absent provenance on an empty bill", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(billing)));
    await expect(load()).resolves.toMatchObject({
      health: billing.health,
      total: { tokens, by_source: {} },
    });
  });

  it.each([
    { ...billing, branches: [{ node_id: "incomplete" }] },
    { ...billing, total: { ...usage, tokens: { ...tokens, cached_input_tokens: "42" } } },
    { ...billing, workspace_id: "another-workspace" },
    { ...billing, project_id: "another-project" },
  ])("rejects invalid or mismatched usage", async (body) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(body)));
    await expect(load()).rejects.toThrow("Invalid project telemetry billing");
  });
});
