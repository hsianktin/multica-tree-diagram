CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS proposition_proof_identity_idx
ON proposition_proof (workspace_id, project_id, node_id);
