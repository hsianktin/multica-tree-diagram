CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_run_telemetry_node_started ON run_telemetry_spans (node_id, started_at DESC);
