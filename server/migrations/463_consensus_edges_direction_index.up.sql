CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS consensus_edges_direction_idx ON consensus_edges (workspace_id, project_id, from_entity_id, to_entity_id, edge_type);
