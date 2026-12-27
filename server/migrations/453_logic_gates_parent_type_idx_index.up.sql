CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS logic_gates_parent_type_idx ON logic_gates (workspace_id, project_id, parent_node_id, gate_type);
