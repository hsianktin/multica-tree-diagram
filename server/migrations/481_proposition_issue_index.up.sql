CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_proposition_nodes_issue
    ON proposition_nodes (workspace_id, issue_id) WHERE issue_id IS NOT NULL;
