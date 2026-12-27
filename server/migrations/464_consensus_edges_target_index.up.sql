CREATE INDEX CONCURRENTLY IF NOT EXISTS consensus_edges_target_idx ON consensus_edges (workspace_id, project_id, to_entity_id);
