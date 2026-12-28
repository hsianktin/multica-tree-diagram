import type {
  CacheModelPosterior,
  CacheSessionPrediction,
} from "../api/cache-prediction-schema";

type Cell = CacheModelPosterior["cells"][number];

function logSigmoid(z: number) {
  return z > 0 ? -Math.log1p(Math.exp(-z)) : z - Math.log1p(Math.exp(z));
}

/** Memoize this on snapshot/session changes before updating elapsed-time forecasts. */
export function cacheSessionCells(
  model: CacheModelPosterior,
  session: CacheSessionPrediction,
): Cell[] {
  if (!session.local_evidence?.length) return model.cells;
  const evidence = session.local_evidence;
  const logs = model.cells.map((cell) =>
    evidence.reduce(
      (sum, row) =>
        sum +
        row.weight *
          logSigmoid((row.hit ? 1 : -1) * (cell.a - cell.b * row.log_gap)),
      cell.log_weight,
    ),
  );
  const max = logs.reduce((a, b) => Math.max(a, b), -Infinity);
  const weights = logs.map((log) => Math.exp(log - max));
  const total = weights.reduce((a, b) => a + b, 0);
  return model.cells.map((cell, index) => ({
    ...cell,
    weight: weights[index]! / total,
    log_weight: logs[index]! - max - Math.log(total),
  }));
}

/** Evaluate the frozen model or local session posterior as its elapsed gap grows. */
export function predictCacheAt(
  model: CacheModelPosterior,
  session: CacheSessionPrediction,
  now: number,
  cells = cacheSessionCells(model, session),
) {
  if (!session.prediction || !session.last_request_at || !cells.length)
    return null;
  const seconds = (now - Date.parse(session.last_request_at)) / 1000;
  if (!Number.isFinite(seconds)) return null;
  const x = Math.log(Math.max(1, seconds) / 3600);
  const half = model.step / 2;
  const centers = new Float64Array(cells.length * 2);
  const weights = new Float64Array(cells.length * 2);
  let count = 0;
  // Accumulate the CDF on a fixed logit grid, then refine only the intervals
  // crossing each quantile bin. No global endpoint sorting is necessary.
  const bins = 336,
    width = 42 / bins;
  const mass = new Float64Array(bins + 1);
  const delta = new Float64Array(bins + 1);
  let below = 0,
    q = 0;
  const shift = half / Math.sqrt(3);
  const factors = [Math.exp(-shift), Math.exp(shift)];
  const interval = model.step;
  const inverseWidth = 1 / width;
  let p = 0;
  const sigmoid = (z: number) => 1 / (1 + Math.exp(-z));
  for (const cell of cells) {
    if (cell.weight < 1e-16) continue;
    for (let side = 0; side < 2; side++) {
      const factor = factors[side]!;
      const z = cell.a - cell.b * factor * x;
      const weight = cell.weight / 2;
      const exp = Math.exp(-z);
      p +=
        (weight * (1 / (1 + exp * factors[0]!) + 1 / (1 + exp * factors[1]!))) /
        2;
      const lo = z - half,
        hi = z + half;
      const density = weight / interval;
      if (lo >= 0) q += weight;
      else if (hi > 0) q += density * hi;
      if (hi <= -21) {
        below += weight;
        continue;
      }
      if (lo >= 21) continue;
      if (lo < -21) below += density * (-21 - lo);
      centers[count] = z;
      weights[count++] = density;
      const start = Math.max(-21, lo),
        end = Math.min(21, hi);
      const first = Math.min(bins - 1, Math.floor((start + 21) * inverseWidth));
      const last = Math.min(bins - 1, Math.floor((end + 21) * inverseWidth));
      if (first === last) {
        mass[first]! += density * (end - start);
      } else {
        mass[first]! += density * (-21 + (first + 1) * width - start);
        mass[last]! += density * (end - (-21 + last * width));
        delta[first + 1]! += density * width;
        delta[last]! -= density * width;
      }
    }
  }
  function quantile(level: number) {
    if (below >= level) return -21;
    let cumulative = below,
      full = 0;
    for (let i = 0; i < bins; i++) {
      full += delta[i]!;
      const next = cumulative + mass[i]! + full;
      if (next >= level) {
        let lo = -21 + i * width,
          hi = lo + width;
        const local: number[] = [];
        for (let j = 0; j < count; j++) {
          if (centers[j]! + half > lo && centers[j]! - half < hi) local.push(j);
        }
        const left = lo;
        for (let iteration = 0; iteration < 20; iteration++) {
          const mid = (lo + hi) / 2;
          let value = cumulative;
          for (const j of local) {
            const start = centers[j]! - half,
              end = centers[j]! + half;
            value +=
              weights[j]! *
              Math.max(0, Math.min(mid, end) - Math.max(left, start));
          }
          if (value < level) lo = mid;
          else hi = mid;
        }
        return (hi + lo) / 2;
      }
      cumulative = next;
    }
    return 21;
  }
  q = Math.max(0, Math.min(1, q));
  return {
    ...session.prediction,
    p: Math.min(1, p),
    lower: sigmoid(quantile(0.05)),
    upper: sigmoid(quantile(0.95)),
    q,
    confidence: Math.max(q, 1 - q),
    status: q >= 0.5 ? "more_likely_reusable" : "more_likely_expired",
    outside_range:
      model.samples === 0 ||
      seconds < model.min_seconds ||
      seconds > model.max_seconds,
  };
}
