CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS proposition_node_redirects_identity_idx ON proposition_node_redirects (workspace_id, project_id, node_id);
