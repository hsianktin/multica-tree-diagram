CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_run_telemetry_task_started ON run_telemetry_spans (task_id, started_at);
