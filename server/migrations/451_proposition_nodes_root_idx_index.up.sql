CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS proposition_nodes_root_idx ON proposition_nodes (workspace_id, project_id) WHERE parent_node_id IS NULL;
