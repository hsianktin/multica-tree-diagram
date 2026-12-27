CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_run_telemetry_project_started ON run_telemetry_spans (project_id, started_at DESC);
