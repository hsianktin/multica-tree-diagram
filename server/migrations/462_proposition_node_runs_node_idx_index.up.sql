CREATE INDEX CONCURRENTLY IF NOT EXISTS proposition_node_runs_node_idx ON proposition_node_runs (workspace_id, project_id, node_id, created_at);
