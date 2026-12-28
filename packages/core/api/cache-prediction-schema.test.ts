// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const client = new ApiClient("https://api.example.test");
afterEach(() => vi.unstubAllGlobals());

it("accepts an empty prediction snapshot", async () => {
  const body = { as_of: "2026-12-27T12:00:00Z", gap_basis: "last_request", measured_gap_bounds_seconds: [60], models: [], sessions: [] };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(body)));
  await expect(client.getCachePredictions()).resolves.toEqual(body);
});

it("degrades an invalid prediction response safely", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({ models: [{ samples: "bad" }] })));
  await expect(client.getCachePredictions()).resolves.toMatchObject({ models: [], sessions: [] });
});

it("decodes compact grids, model references and personalized session tuples", async () => {
  const { gzipSync } = await import("node:zlib");
  const { predictCacheAt } = await import("../cache-prediction/predict");
  const numbers: number[] = [];
  function varint(value: number) {
    while (value >= 128) {
      numbers.push((value % 128) + 128);
      value = Math.floor(value / 128);
    }
    numbers.push(value);
  }
  const log = Math.round(Math.log(.5) * 1e7);
  const zigzag = -2 * log - 1;
  varint(10728); varint(zigzag);
  varint(1424); varint(zigzag);
  const model = {
    path: { provider: "p", model: "m" },
    grid_weights: gzipSync(Buffer.from(numbers)).toString("base64"),
    step: .125, curve: [], samples: 2, sessions: 2, effective_samples: 2,
    prior_only: false, prior_dominant: false, min_seconds: 0, max_seconds: 7200,
    measured_gap_bins: [], measured_ratio_bins: [],
  };
  const body = {
    as_of: "2026-12-27T01:00:00Z", gap_basis: "last_request", measured_gap_bounds_seconds: [],
    models: [model, {...model, path: {provider: "p", model: "other"}, grid_weights: "", grid_ref: 0}],
    agent_ids: ["agent"], statuses: ["more_likely_reusable"],
    sessions: [["s", "i", "", 0, 1, 0, Date.parse("2026-12-27T00:00:00Z"),
      [.5, .1, .9, .5, [1,2,3], false], [[0, true, Math.log(4)]]]],
  };
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json(body)));
  const snapshot = await client.getCachePredictions();
  const session = snapshot.sessions[0]!;
  const route = snapshot.models[1]!;
  expect(session.agent_id).toBe("agent");
  expect(session.path.model).toBe("other");
  expect(route.cells).toHaveLength(2);
  const prediction = predictCacheAt(route, session, Date.parse(snapshot.as_of));
  expect(prediction?.q).toBeCloseTo(.8, 6);
  expect(prediction?.confidence).toBeCloseTo(.8, 6);
});

it("does not present invalid timestamps as a successful empty snapshot", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(Response.json({
    as_of: "invalid", gap_basis: "last_request", measured_gap_bounds_seconds: [], models: [], sessions: [],
  })));
  await expect(client.getCachePredictions()).resolves.toMatchObject({as_of:"", models:[], sessions:[]});
});
