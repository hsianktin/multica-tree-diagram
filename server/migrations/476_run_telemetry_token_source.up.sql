-- Records where a span's token figures came from, because only one of the two
-- answers is a measurement.
--
-- 'provider' means the backend reported this model request's own usage, so the
-- interval's tokens are exact. 'apportioned' means the backend reported only a
-- run total and this interval's share was derived from wall time — a
-- distribution that preserves the total but cannot say which request spent what.
--
-- The distinction has to travel with the row rather than be inferred later: a
-- cache hit rate or a cost figure computed over apportioned tokens is an
-- estimate, and a reader has no other way to tell which rows to discount.
ALTER TABLE run_telemetry_spans
    ADD COLUMN IF NOT EXISTS token_source text NOT NULL DEFAULT '';
