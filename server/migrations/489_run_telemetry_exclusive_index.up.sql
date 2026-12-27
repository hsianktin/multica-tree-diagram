-- The sum-to-wall-clock read filters by task and excludes parallel rows; this
-- index covers it without re-reading the table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_run_telemetry_task_exclusive
    ON run_telemetry_spans (task_id)
    WHERE parallelism = false;
