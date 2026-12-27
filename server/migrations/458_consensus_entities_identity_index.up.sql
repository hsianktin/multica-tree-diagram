CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS consensus_entities_identity_idx ON consensus_entities (workspace_id, project_id, id);
