CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS node_messages_identity_idx ON node_messages (workspace_id, project_id, id);
