CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS proposition_nodes_identity_idx ON proposition_nodes (workspace_id, project_id, id);
