-- Backfill where the spans written before token_source existed got their token
-- figures.
--
-- This is deliberately its own migration rather than a second statement in 476.
-- In the daemon revision that first wrote spans there was no column at all, so
-- every row then written came from apportioning a run total — including a
-- non-model interval that happens to carry zero. 476 adds the column with an
-- empty default, which is exactly what "written before the column existed" looks
-- like, and this migration labels all of it. Recording 'provider' for a row that
-- predates per-request figures would make an estimate look like a measurement,
-- which is the one thing the column exists to prevent.
UPDATE run_telemetry_spans
SET token_source = 'apportioned'
WHERE token_source = '';
