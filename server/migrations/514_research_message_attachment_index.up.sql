CREATE INDEX CONCURRENTLY IF NOT EXISTS attachment_node_message_idx ON attachment (workspace_id, node_message_project_id, node_message_id) WHERE node_message_id IS NOT NULL;
