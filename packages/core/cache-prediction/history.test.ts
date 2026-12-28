// @vitest-environment node
import { existsSync, readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { CachePredictionSchema, decompressCachePredictionGrids } from "../api/cache-prediction-schema";
import { predictCacheAt } from "./predict";

const fixture = new URL("../../../.cache-prediction-validation-response.json", import.meta.url);
it.skipIf(!existsSync(fixture))("matches the backend for all predictions in the historical response", async () => {
  const wire: unknown = JSON.parse(readFileSync(fixture, "utf8"));
  const snapshot = CachePredictionSchema.parse(await decompressCachePredictionGrids(wire));
  const now = Date.parse(snapshot.as_of);
  let max = 0;
  let n = 0;
  for (const session of snapshot.sessions) {
    if (!session.prediction) continue;
    const model = snapshot.models.find(({path}) => path.provider === session.path.provider && path.model === session.path.model);
    expect(model).toBeDefined();
    const actual = predictCacheAt(model!, session, now);
    expect(actual).not.toBeNull();
    for (const field of ["p", "q", "lower", "upper"] as const) {
      max = Math.max(max, Math.abs(actual![field] - session.prediction[field]));
    }
    n++;
  }
  for (const model of snapshot.models) {
    if (!model.cells.length) continue;
    for (const point of model.curve) {
      const session = {
        session: "", issue: "", chat: "", agent_id: "", path: model.path, status: "",
        last_request_at: new Date(now - 1000 * point.seconds).toISOString(),
        prediction: point,
      };
      const actual = predictCacheAt(model, session, now);
      for (const field of ["p", "q", "lower", "upper"] as const) {
        max = Math.max(max, Math.abs(actual![field] - point[field]));
      }
    }
  }
  console.log(`historical wire: ${snapshot.models.length} paths, ${n} session forecasts, max error ${max}`);
  expect(n).toBeGreaterThan(0);
  expect(max).toBeLessThanOrEqual(1e-6);
}, 180_000);
