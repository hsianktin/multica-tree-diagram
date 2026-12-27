CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS consensus_edges_identity_idx ON consensus_edges (workspace_id, project_id, id);
