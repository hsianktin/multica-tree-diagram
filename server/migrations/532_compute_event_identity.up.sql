CREATE UNIQUE INDEX CONCURRENTLY compute_event_identity_idx ON compute_event (workspace_id, job_id);
