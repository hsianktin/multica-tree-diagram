CREATE INDEX CONCURRENTLY IF NOT EXISTS node_messages_scope_idx ON node_messages (workspace_id, project_id, node_id, created_at, id);
