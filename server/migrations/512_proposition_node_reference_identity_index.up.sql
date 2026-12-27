CREATE UNIQUE INDEX CONCURRENTLY idx_proposition_node_reference_identity
    ON proposition_node_reference (workspace_id, project_id, source_node_id, target_node_id);
