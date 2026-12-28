// @vitest-environment node
import { expect, it } from "vitest";
import type {
  CacheModelPosterior,
  CacheSessionPrediction,
} from "../api/cache-prediction-schema";
import { predictCacheAt } from "./predict";

it("updates a session forecast locally using its own posterior weights", () => {
  const model: CacheModelPosterior = {
    path: { provider: "p", model: "m" },
    cells: [
      { a: -1, b: 1, weight: 0.5, log_weight: Math.log(0.5) },
      { a: 1, b: 1, weight: 0.5, log_weight: Math.log(0.5) },
    ],
    curve: [],
    step: 1e-8,
    samples: 2,
    sessions: 2,
    effective_samples: 2,
    prior_only: false,
    prior_dominant: false,
    min_seconds: 0,
    max_seconds: 7200,
    measured_gap_bins: [],
    measured_ratio_bins: [],
  };
  const session: CacheSessionPrediction = {
    session: "s",
    issue: "i",
    chat: "",
    agent_id: "a",
    path: model.path,
    status: "more_likely_reusable",
    last_request_at: "2026-12-27T00:00:00Z",
    local_evidence: [{ log_gap: 0, hit: true, weight: Math.log(4) }],
    prediction: {
      p: 0,
      lower: 0,
      upper: 1,
      q: 0,
      confidence: 0.5,
      midpoint_seconds: [1, 2, 3],
      outside_range: false,
    },
  };
  const earlier = predictCacheAt(
    model,
    session,
    Date.parse("2026-12-27T01:00:00Z"),
  );
  const later = predictCacheAt(
    model,
    session,
    Date.parse("2026-12-27T04:00:00Z"),
  );
  expect(earlier?.q).toBeCloseTo(0.8);
  expect(earlier?.confidence).toBeCloseTo(0.8);
  expect(earlier?.p).toBeCloseTo(
    0.2 / (1 + Math.exp(1)) + 0.8 / (1 + Math.exp(-1)),
  );
  expect(later?.p).toBeLessThan(earlier!.p);
  expect(later?.q).toBe(0);
  expect(later?.status).toBe("more_likely_expired");
  expect(later?.outside_range).toBe(true);
});

it("matches an independent CDF reference across the complete grid", () => {
  const cells = Array.from({ length: 257 * 89 }, (_, i) => {
    const a = -16 + Math.floor(i / 89) * 0.125;
    const b = Math.exp(-6 + (i % 89) * 0.125);
    return {
      a,
      b,
      weight: Math.exp((-a * a) / 12 - Math.log(b) ** 2 / 4),
      log_weight: 0,
    };
  });
  const total = cells.reduce((sum, cell) => sum + cell.weight, 0);
  for (const cell of cells) cell.weight /= total;
  const model: CacheModelPosterior = {
    path: { provider: "p", model: "m" },
    cells,
    curve: [],
    step: 0.125,
    samples: 100,
    sessions: 10,
    effective_samples: 100,
    prior_only: false,
    prior_dominant: false,
    min_seconds: 1,
    max_seconds: 86400,
    measured_gap_bins: [],
    measured_ratio_bins: [],
  };
  const session: CacheSessionPrediction = {
    session: "s",
    issue: "i",
    chat: "",
    agent_id: "a",
    path: model.path,
    status: "more_likely_reusable",
    last_request_at: "2026-12-27T00:00:00Z",
    prediction: {
      p: 0,
      lower: 0,
      upper: 1,
      q: 0,
      confidence: 0.5,
      midpoint_seconds: [1, 2, 3],
      outside_range: false,
    },
  };
  const start = Date.parse(session.last_request_at!);
  for (const seconds of [1, 60, 540, 3600, 7200, 86400, 1e8]) {
    const actual = predictCacheAt(model, session, start + seconds * 1000)!;
    const half = model.step / 2,
      shift = half / Math.sqrt(3);
    const intervals = cells.flatMap((cell) =>
      [-shift, shift].map((offset) => ({
        z: cell.a - cell.b * Math.exp(offset) * Math.log(seconds / 3600),
        w: cell.weight / 2,
      })),
    );
    const sigmoid = (z: number) => 1 / (1 + Math.exp(-z));
    const cdf = (z: number) =>
      intervals.reduce(
        (sum, p) =>
          sum + p.w * Math.max(0, Math.min(1, (z - p.z + half) / (2 * half))),
        0,
      );
    const quantile = (level: number) => {
      let lo = -21,
        hi = 21;
      for (let i = 0; i < 40; i++) {
        const mid = (lo + hi) / 2;
        if (cdf(mid) < level) lo = mid;
        else hi = mid;
      }
      return sigmoid((lo + hi) / 2);
    };
    const p = intervals.reduce(
      (sum, point) =>
        sum +
        (point.w * (sigmoid(point.z - shift) + sigmoid(point.z + shift))) / 2,
      0,
    );
    expect(Math.abs(actual.p - p)).toBeLessThan(1e-6);
    expect(Math.abs(actual.q - (1 - cdf(0)))).toBeLessThan(1e-6);
    expect(Math.abs(actual.lower - quantile(0.05))).toBeLessThan(1e-6);
    expect(Math.abs(actual.upper - quantile(0.95))).toBeLessThan(1e-6);
  }
  const begin = performance.now();
  for (let i = 0; i < 50; i++)
    predictCacheAt(model, session, start + (1200 + i * 1000) * 1000, cells);
  console.log(
    `50 dense-grid forecasts: ${(performance.now() - begin).toFixed(1)}ms`,
  );
});

it("agrees with the Go Posterior.Predict implementation", () => {
  const model: CacheModelPosterior = {
    path: { provider: "p", model: "m" },
    step: 0.125,
    curve: [],
    cells: [
      { a: -1, b: 1, weight: 0.2, log_weight: Math.log(0.2) },
      { a: 1, b: 1, weight: 0.8, log_weight: Math.log(0.8) },
    ],
    samples: 2,
    sessions: 2,
    effective_samples: 2,
    prior_only: false,
    prior_dominant: false,
    min_seconds: 1,
    max_seconds: 86400,
    measured_gap_bins: [],
    measured_ratio_bins: [],
  };
  const last = "2026-12-27T00:00:00Z";
  const session: CacheSessionPrediction = {
    session: "s",
    issue: "i",
    chat: "",
    agent_id: "a",
    path: model.path,
    status: "more_likely_reusable",
    last_request_at: last,
    prediction: {
      p: 0,
      q: 0,
      lower: 0,
      upper: 1,
      confidence: 0.5,
      midpoint_seconds: [1, 2, 3],
      outside_range: false,
    },
  };
  // Generated from cacheprediction.Posterior{Step:.125, Cells: ...}.Predict.
  const reference = [
    [1, 0.9997582711522361, 1, 0.9989916921025591, 0.999927832160412],
    [60, 0.9863486957186677, 1, 0.9502273881871002, 0.99499180753022],
    [540, 0.9001762379066252, 1, 0.6963303900942588, 0.9531892906457122],
    [3600, 0.6385996611047, 0.8, 0.26284183737131667, 0.7416740114308128],
    [7200, 0.49185479045169933, 0.8, 0.1512477001706705, 0.5934615044429625],
    [86400, 0.08469426646175052, 0, 0.01345542514124119, 0.11726951732909086],
    [
      100000000, 0.000085988888089192, 0, 0.000009093431543408012,
      0.00014736016857744446,
    ],
  ] as const;
  for (const [seconds, p, q, lower, upper] of reference) {
    const result = predictCacheAt(
      model,
      session,
      Date.parse(last) + seconds * 1000,
    )!;
    for (const [actual, expected] of [
      [result.p, p],
      [result.q, q],
      [result.lower, lower],
      [result.upper, upper],
    ]) {
      expect(Math.abs(actual! - expected!)).toBeLessThan(1e-6);
    }
  }
});
