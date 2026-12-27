CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_run_telemetry_workspace_started ON run_telemetry_spans (workspace_id, started_at DESC);
