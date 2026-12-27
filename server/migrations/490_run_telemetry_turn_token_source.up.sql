-- Adds the turn-level provenance value.
--
-- 476 established that a span's token figures must say where they came from,
-- because only one of the answers is a per-request measurement. A backend that
-- reports usage for a whole turn (Codex) is a third case: the provider measured
-- the total, but several model invocations contributed to it, so labelling the
-- rows "provider" claimed a per-request precision that does not exist, and
-- labelling them "apportioned" discarded the fact that the total is the
-- provider's own figure rather than a wall-time guess.
--
-- Values are no longer enumerated in the column default; the handler validates
-- the closed set, and this comment records what they mean.
COMMENT ON COLUMN run_telemetry_spans.token_source IS
    'provider = one request''s own provider figure; provider_turn = a provider figure for a whole turn (several invocations); apportioned = a share of a run total; empty = no tokens';
