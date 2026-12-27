CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS logic_gates_identity_idx ON logic_gates (workspace_id, project_id, id);
